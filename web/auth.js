// Read only non-secret launch intent. Discard old links before any API call.
const intent = new URLSearchParams(location.search);
const mode = intent.get('mode');
export const initialLaunchMode = ['solo', 'dual', 'trio', 'quad'].includes(mode) ? mode : '';
export const isExplicitNewTab = intent.get('new') === '1';
const draftKey = 'tongtou.tab_drafts';
const fallbackDraft = history.state?.[draftKey];
history.replaceState(fallbackDraft ? { [draftKey]: fallbackDraft } : null, '', location.pathname);
try { sessionStorage.removeItem('tongtou.capability'); } catch {}

let grant;
let expiry;
let deadline = 0;
let channel;
let collectDrafts;
/** @type {Promise<void> | undefined} */
let pairing;
const lifetime = new AbortController();
const tabs = new Set();
const byID = id => document.getElementById(id);
/** @type {RequestInit} */
const options = {
  credentials: 'same-origin', mode: 'same-origin', redirect: 'error', cache: 'no-store'
};

// Keep only the tab's unsent text. Neither grants nor credential fields are
// serialised. If session storage is full, reuse the current history entry.
export function resumeDrafts(collect) {
  if (!grant) return;
  collectDrafts = collect;
  let saved = fallbackDraft;
  try { saved ??= JSON.parse(sessionStorage.getItem(draftKey)); } catch {}
  if (!isExplicitNewTab) return saved;
}

// Loading the thread can itself encounter expiry. Consume the backup only
// after the fields have been restored on a still-paired page.
export function draftsRestored() {
  if (!grant) return;
  try { sessionStorage.removeItem(draftKey); } catch {}
  if (fallbackDraft) history.replaceState(null, '', location.pathname);
}

function saveDrafts() {
  const drafts = collectDrafts?.();
  if (!drafts) return;
  try {
    sessionStorage.setItem(draftKey, JSON.stringify(drafts));
  } catch {
    history.replaceState({ [draftKey]: drafts }, '', location.pathname);
  }
}

function announce(data) {
  channel?.postMessage(data);
  for (const port of tabs) port.postMessage(data);
}

function lock() {
  if (lifetime.signal.aborted) return;
  try { saveDrafts(); } catch {}
  grant = null;
  clearTimeout(expiry);
  lifetime.abort();
  announce('logout');
  channel?.close();
  document.body.replaceChildren();
  location.reload();
}

window.addEventListener('pagehide', () => {
  if (grant) {
    try { saveDrafts(); } catch {}
  }
  grant = null;
  clearTimeout(expiry);
  channel?.close();
  lifetime.abort();
  byID('shell')?.setAttribute('hidden', '');
  for (const port of tabs) {
    port.postMessage('closed');
    port.close();
  }
  tabs.clear();
});
window.addEventListener('pageshow', event => {
  if (event.persisted) location.replace('/');
});

// Accept only a later server deadline. A delayed response must never roll
// back a newer grant or revive a page whose lifetime was already cancelled.
function scheduleExpiry(next) {
  if (!grant || !Number.isFinite(next) || next <= deadline || next > Date.parse(grant.created_at) + 12 * 3600000) return;
  deadline = next;
  clearTimeout(expiry);
  expiry = setTimeout(lock, Math.max(0, deadline - Date.now()));
  announce({ expires: deadline });
}

function syncSession(data) {
  if (data === 'logout') lock();
  else if (data?.expires) scheduleExpiry(data.expires);
}

function connectTab(port) {
  tabs.add(port);
  port.onmessage = ({ data }) => {
    syncSession(data);
    if (data === 'closed') {
      tabs.delete(port);
      port.close();
    }
  };
}

function nonce() {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return btoa(String.fromCharCode(...bytes)).replaceAll('+', '-').replaceAll('/', '_').slice(0, 22);
}

export async function authFetch(path, init = {}) {
  if (!grant || !path.startsWith('/api/v1/')) throw new DOMException('Locked', 'AbortError');
  const headers = new Headers(init.headers);
  headers.set('X-Tongtou-CSRF', grant.csrf_token);
  headers.set('X-Tongtou-Instance', grant.instance_id);
  headers.set('X-Tongtou-Request', nonce());
  const signal = init.signal ? AbortSignal.any([lifetime.signal, init.signal]) : lifetime.signal;
  const response = await fetch(path, { ...init, ...options, signal, headers });
  if (response.status === 401) lock();
  // Both JSON and streaming actions pass here once, before consuming the
  // body. Neither reads nor SSE frames can restart the idle clock.
  if (response.ok && (init.method === 'POST' || init.method === 'DELETE')) {
    const expires = response.headers.get('X-Tongtou-Session-Expires');
    if (expires) scheduleExpiry(Date.parse(expires));
  }
  return response;
}

function post(path) {
  return authFetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
}

async function logout() {
  const button = /** @type {HTMLButtonElement} */ (byID('logout'));
  button.disabled = true;
  try {
    const reply = await post('/api/v1/auth/logout');
    if (!reply.ok) throw Error();
    lock();
  } catch {
    button.disabled = false;
    if (grant) window.alert('未确认注销，请重试。 / Logout unconfirmed. Please retry.');
  }
}

async function exchange(path, body, instance) {
  const headers = { 'Content-Type': 'application/json' };
  if (instance) headers['X-Tongtou-Instance'] = instance;
  const response = await fetch(path, {
    ...options, method: 'POST', signal: lifetime.signal, headers, body: JSON.stringify(body)
  });
  if (!response.ok) throw Error();
  const data = await response.json();
  const created = Date.parse(data.created_at);
  const expires = Date.parse(data.expires_at);
  if (!data.csrf_token || !data.instance_id || !(expires > Date.now() && expires <= created + 12 * 3600000)) throw Error();
  // Sibling tabs still share logout and renewal when their opener closes.
  // Only public timing data crosses the channel, never a page credential.
  if (typeof BroadcastChannel !== 'undefined') {
    channel = new BroadcastChannel('tongtou.session.' + data.created_at);
    channel.onmessage = ({ data }) => syncSession(data);
  }
  grant = data;
  scheduleExpiry(expires);
}

export function ensurePaired() {
  pairing ??= new Promise(resolve => {
    const input = /** @type {HTMLInputElement} */ (byID('pair-code'));
    const form = byID('pair-form');
    const error = byID('pair-error');
    let busy = false;
    let waiting = isExplicitNewTab;
    const stopWaiting = () => {
      waiting = false;
      window.removeEventListener('message', receive);
    };
    async function enter(path, payload, instance, port) {
      if (busy || grant) return;
      busy = true;
      stopWaiting();
      error.hidden = true;
      input.value = '';
      /** @type {HTMLButtonElement} */ (byID('pair-submit')).disabled = true;
      try {
        await exchange(path, payload, instance);
        if (port) connectTab(port);
        byID('logout').onclick = logout;
        form.onsubmit = null;
        byID('pair-gate').hidden = true;
        byID('shell').hidden = false;
        resolve();
      } catch {
        port?.close();
        error.hidden = false;
        /** @type {HTMLButtonElement} */ (byID('pair-submit')).disabled = false;
        busy = false;
        input.focus();
      }
    }
    function receive(event) {
      if (!waiting || event.origin !== location.origin || event.data !== 'tongtou:hello' ||
          !event.source || event.source === window || event.ports.length !== 1) return;
      const [port] = event.ports;
      stopWaiting();
      port.onmessage = ({ data }) => {
        if (!data?.ticket || !data?.instance || busy || grant) return;
        port.onmessage = null;
        enter('/api/auth/tab', { ticket: data.ticket }, data.instance, port);
      };
      port.postMessage('ready');
    }
    if (waiting) {
      window.addEventListener('message', receive);
      setTimeout(stopWaiting, 15000);
    }
    form.onsubmit = event => {
      event.preventDefault();
      enter('/api/auth/pair', { code: input.value.trim() });
    };
    input.focus();
  });
  return pairing;
}

// Only the new window receives this port. Retry the non-secret handshake
// while the module loads. Never send the parent's page grant to a child.
export async function openPairedTab(mode, pathID) {
  const tab = window.open('about:blank', '_blank');
  if (!tab) throw Error('请允许打开新标签页。 / Allow pop-ups for this workbench.');
  try {
    tab.opener = null;
    const selected = ['solo', 'dual', 'quad'].includes(mode) ? mode : 'trio';
    const storage = tab.sessionStorage;
    storage.removeItem(draftKey);
    storage.setItem('tongtou.tab_thread', '');
    storage.removeItem('tongtou.tab_title');
    if (pathID) storage.setItem('tongtou.tab_worktree_id', pathID);
    tab.location.replace('/?mode=' + selected + '&new=1');
    const reply = await post('/api/v1/auth/tab-ticket');
    if (!reply.ok) throw Error();
    const { ticket } = await reply.json();
    const deadline = performance.now() + 15000;
    const ports = new Set();
    const finish = () => {
      clearInterval(timer);
      for (const port of ports) port.close();
      ports.clear();
    };
    function probe() {
      if (!grant || tab.closed || performance.now() >= deadline) return finish();
      const { port1, port2 } = new MessageChannel();
      ports.add(port1);
      port1.onmessage = ({ data }) => {
        if (data !== 'ready' || !grant || !ports.has(port1) || performance.now() >= deadline) return;
        ports.delete(port1);
        finish();
        connectTab(port1);
        port1.postMessage({ ticket, instance: grant.instance_id });
      };
      tab.postMessage('tongtou:hello', location.origin, [port2]);
    }
    const timer = setInterval(probe, 150);
    probe();
  } catch {
    throw Error('请在新标签页配对。 / Pair again in the new tab.');
  }
}
