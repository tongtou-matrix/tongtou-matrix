// Read only non-secret launch intent. Discard old links before any API call.
const intent = new URLSearchParams(location.search);
const mode = intent.get('mode');
export const initialLaunchMode = ['solo', 'dual', 'trio', 'quad'].includes(mode) ? mode : '';
export const isExplicitNewTab = intent.get('new') === '1';
history.replaceState(null, '', location.pathname);
try { sessionStorage.removeItem('tongtou.capability'); } catch {}

let grant;
let expiry;
/** @type {Promise<void> | undefined} */
let pairing;
const lifetime = new AbortController();
const tabs = new Set();
const byID = id => document.getElementById(id);
/** @type {RequestInit} */
const options = {
  credentials: 'same-origin', mode: 'same-origin', redirect: 'error', cache: 'no-store'
};

function lock() {
  if (lifetime.signal.aborted) return;
  grant = null;
  clearTimeout(expiry);
  lifetime.abort();
  for (const port of tabs) port.postMessage('logout');
  document.body.replaceChildren();
  location.replace('/');
}

window.addEventListener('pagehide', () => {
  grant = null;
  clearTimeout(expiry);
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

function connectTab(port) {
  tabs.add(port);
  port.onmessage = ({ data }) => {
    if (data === 'logout') lock();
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
  if (!data.csrf_token || !data.instance_id || !Number.isFinite(Date.parse(data.expires_at))) throw Error();
  grant = data;
  expiry = setTimeout(lock, Math.max(0, Date.parse(data.expires_at) - Date.now()));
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
