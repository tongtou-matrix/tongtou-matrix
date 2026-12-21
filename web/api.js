// A capability belongs to one loopback service. Only reuse it on a tab reload.
const initialHashParams = new URLSearchParams(location.hash.slice(1));
export const initialLaunchMode = (() => {
  const m = (initialHashParams.get('mode') || '').toLowerCase();
  return (m === 'solo' || m === 'trio' || m === 'quad') ? m : '';
})();
export const isExplicitNewTab = initialHashParams.get('new') === '1';

function readCapability() {
  const supplied = initialHashParams.get('token');
  if (location.hash) history.replaceState(null, '', location.pathname);
  const key = 'tongtou.capability';
  try {
    if (supplied === null) {
      const saved = sessionStorage.getItem(key);
      if (/^[a-f0-9]{64}$/.test(saved || '')) return saved;
    }
    sessionStorage.removeItem(key);
    if (/^[a-f0-9]{64}$/.test(supplied || '')) sessionStorage.setItem(key, supplied);
  } catch {
    // Private storage may be disabled. The original link still works.
  }
  return supplied;
}
const token = readCapability();

export function buildNewTabHref(mode = 'trio') {
  const cleanMode = (mode === 'solo' || mode === 'quad') ? mode : 'trio';
  if (/^[a-f0-9]{64}$/.test(token || '')) {
    return `${location.pathname}#token=${token}&mode=${cleanMode}&new=1`;
  }
  return `${location.pathname}#mode=${cleanMode}&new=1`;
}

const fallbackErrors = {
  400: ['请核对输入内容或参数格式。', 'Check your input and parameters.'],
  401: ['请重新打开 tongtou web 打印的完整链接。', 'Reopen the full link printed by tongtou web.'],
  403: ['请求被本地安全策略拦截。', 'Request blocked by local security policy.'],
  404: ['未找到对应资源。', 'Resource not found.'],
  409: ['状态已变更，请刷新后重试。', 'State changed. Refresh and try again.'],
  413: ['输入内容超过单次大小限制。', 'Request exceeds size limit.'],
  422: ['脱敏校验未通过。', 'Redaction verification failed.'],
  500: ['本地服务内部错误，请查看状态。', 'Local server error.']
};

const maxErrorDetailChars = 2048;

function formatErrorDetail(detail) {
  const clean = String(detail || '').trim();
  return clean.length > maxErrorDetailChars
    ? `${clean.slice(0, maxErrorDetailChars)} [TRUNCATED]`
    : clean;
}

function makeError(status, detail) {
  const pair = fallbackErrors[status] || ['操作失败', 'Operation failed'];
  const clean = (detail || '').trim();
  const zh = clean ? `${status} · ${clean}` : `${status} · ${pair[0]}`;
  const en = clean ? `${status} · ${clean}` : `${status} · ${pair[1]}`;
  return Object.assign(Error(t(zh, en)), { status, translations: [zh, en] });
}

export async function api(path, body, opts = {}) {
  if (!/^[a-f0-9]{64}$/.test(token || '')) throw makeError(401, '');
  const method = opts.method || (body !== undefined ? 'POST' : 'GET');
  const headers = { 'X-Tongtou-Token': token };
  let payload = body;
  if (payload !== undefined && !(payload instanceof FormData)) {
    headers['Content-Type'] = 'application/json';
    payload = JSON.stringify(payload);
  }
  let reply;
  try {
    reply = await fetch('/api/v1' + path, {
      method,
      headers,
      body: payload,
      credentials: 'same-origin',
      cache: 'no-store',
      mode: 'same-origin',
      redirect: 'error',
      signal: opts.signal
    });
  } catch (err) {
    if (err?.name === 'AbortError') throw err;
    throw Error(t('与本地服务连接中断，请确认 tongtou web 正在运行。', 'Lost connection to local server. Ensure tongtou web is running.'));
  }
  if (reply.ok) return reply.json();
  if (path === '/history' && reply.status === 409 && reply.headers.get('content-type')?.includes('application/json')) {
    const data = await reply.json();
    if (data.audit?.valid === false) return data;
  }
  const detail = await reply.text().catch(() => '');
  throw makeError(reply.status, formatErrorDetail(detail));
}

export async function apiStream(path, body, handlers, signal) {
  if (!/^[a-f0-9]{64}$/.test(token || '')) throw makeError(401, '');
  let reply;
  try {
    reply = await fetch('/api/v1' + path, {
      method: 'POST',
      headers: { 'X-Tongtou-Token': token, 'Content-Type': 'application/json', Accept: 'text/event-stream' },
      body: JSON.stringify(body),
      credentials: 'same-origin',
      cache: 'no-store',
      mode: 'same-origin',
      redirect: 'error',
      signal
    });
  } catch (err) {
    if (err?.name === 'AbortError') return;
    throw Error(t('流式连接中断，请检查本地服务。', 'Streaming connection interrupted.'));
  }
  if (!reply.ok) {
    const detail = await reply.text().catch(() => '');
    throw makeError(reply.status, detail.slice(0, 220));
  }
  if (!reply.body) throw Error(t('浏览器不支持流式响应。', 'Browser does not support streaming body.'));
  const reader = reply.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  let eventName = 'message';
  let dataLines = [];

  const flushFrame = () => {
    if (!dataLines.length) return;
    const raw = dataLines.join('\n');
    dataLines = [];
    const name = eventName || 'message';
    eventName = 'message';
    try {
      const parsed = JSON.parse(raw);
      handlers[name]?.(parsed);
    } catch {
      handlers[name]?.(raw);
    }
  };

  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    let idx;
    while ((idx = buffer.indexOf('\n')) >= 0) {
      const line = buffer.slice(0, idx).replace(/\r$/, '');
      buffer = buffer.slice(idx + 1);
      if (line === '') {
        flushFrame();
      } else if (line.startsWith('event:')) {
        eventName = line.slice(6).trim();
      } else if (line.startsWith('data:')) {
        dataLines.push(line.slice(5).trimStart());
      }
    }
  }
  flushFrame();
}

const labels = new WeakMap();
export const t = (zh, en) => document.documentElement.lang === 'zh-CN' ? zh : en;

export function localize(node, attr, pair) {
  if (!labels.has(node)) labels.set(node, new Map());
  labels.get(node).set(attr, pair);
  if (attr) node.setAttribute(attr, t(...pair));
  else node.textContent = t(...pair);
  return node;
}

export function setLanguage(lang) {
  document.documentElement.lang = lang;
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
  while (walker.nextNode()) {
    const node = walker.currentNode;
    labels.get(node)?.forEach((pair, attr) => localize(node, attr, pair));
  }
}

export function el(tag, className = '', ...children) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  for (const item of children) {
    if (item == null || item === false) continue;
    if (item instanceof Node) node.append(item);
    else if (Array.isArray(item)) node.append(localize(document.createTextNode(''), '', item));
    else node.append(document.createTextNode(String(item)));
  }
  return node;
}

export const field = (name, control) => el('label', 'field', el('span', 'field-label', name), control);
export const check = (name, control) => el('label', 'check', control, name);

let timer;
export function notify(message, failure = false) {
  const toast = document.querySelector('#toast');
  if (!toast) return;
  clearTimeout(timer);
  toast.replaceChildren(el('span', '', message));
  toast.classList.toggle('danger', failure);
  toast.hidden = false;
  timer = setTimeout(() => { toast.hidden = true; }, failure ? 5500 : 2400);
}

export function action(name, run, style = '', glyph = '') {
  const button = el('button', style, glyph ? icon(glyph) : null, name);
  button.type = 'button';
  button.onclick = async () => {
    button.disabled = true;
    button.setAttribute('aria-busy', 'true');
    try {
      await run();
    } catch (error) {
      if (error?.name !== 'AbortError') notify(error.translations || error.message, true);
    } finally {
      button.removeAttribute('aria-busy');
      button.disabled = false;
    }
  };
  return button;
}

export function copy(text, label = ['复制', 'Copy']) {
  return action(label, async () => {
    try {
      await navigator.clipboard.writeText(text);
      notify(['已复制到剪贴板', 'Copied to clipboard']);
    } catch {
      notify(['剪贴板不可用，请手动复制。', 'Clipboard unavailable.'], true);
    }
  }, 'btn-ghost btn-sm', 'copy');
}

export function receipt(pack) {
  const digest = pack.anchor_sha256;
  return el('section', 'seal-receipt',
    el('div', 'row good', icon('shield'), el('strong', '', ['已加盖本机 Ed25519 防篡改封条', 'Sealed locally with Ed25519'])),
    el('div', 'receipt-row', el('span', 'muted', ['封条编号', 'Seal ID']), el('code', '', pack.pack_id)),
    el('details', 'tech-details',
      el('summary', '', ['展开验真命令与 SHA-256 指纹', 'Show verify command & SHA-256']),
      el('div', 'receipt-row', el('span', 'muted', ['锚点指纹', 'Anchor SHA-256']), copy(digest, ['复制指纹', 'Copy'])),
      el('code', 'digest', digest),
      el('pre', 'code-mini', pack.verify_command),
      el('div', 'row spread', el('span', 'muted', ['离线自验状态：本机通过', 'Local verification: PASS']),
        copy(pack.verify_command, ['复制验真命令', 'Copy verify cmd']))));
}

const paths = {
  plus: 'M12 5v14M5 12h14',
  panelLeft: 'M3 4h18v16H3ZM9 4v16',
  folder: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z',
  git: 'M6 3v12M18 9a3 3 0 1 0 0-6 3 3 0 0 0 0 6ZM6 21a3 3 0 1 0 0-6 3 3 0 0 0 0 6ZM18 9a9 9 0 0 1-9 9',
  sliders: 'M4 21v-7m0-4V3m8 18v-9m0-4V3m8 18v-5m0-4V3M2 14h4m4-6h4m4 8h4',
  shield: 'M12 2 3 6v6q0 6 9 10 9-4 9-10V6ZM8 12l3 3 5-6',
  plug: 'M8 3v5m8-5v5M5 8h14v4a7 7 0 0 1-14 0ZM12 19v3',
  sun: 'M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0ZM12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5',
  moon: 'M21 13a9 9 0 1 1-10-10A8 8 0 0 0 21 13Z',
  send: 'M22 2 11 13M22 2l-7 20-4-9-9-4Z',
  stop: 'M6 6h12v12H6Z',
  copy: 'M9 9h12v12H9ZM15 5V3H3v12h2',
  check: 'M20 6 9 17l-5-5',
  sparkles: 'M10 3q1 8 8 9-7 1-8 9-1-8-8-9 7-1 8-9M19 2v6m-3-3h6',
  columns: 'M3 4h18v16H3ZM12 4v16M12 12h9',
  solo: 'M3 4h18v16H3Z',
  layers: 'M12 2 2 7l10 5 10-5ZM2 12l10 5 10-5M2 17l10 5 10-5',
  trash: 'M3 6h18M6 6l1 15h10l1-15M9 6V3h6v3',
  x: 'M18 6 6 18M6 6l12 12',
  key: 'M21 2l-2 2m-7.6 7.6a5.5 5.5 0 1 1-7.8 7.8 5.5 5.5 0 0 1 7.8-7.8ZM15.5 7.5 19 11',
  refresh: 'M20 4v6h-6M4 20v-6h6M20 10a8 8 0 0 0-15-2M4 14a8 8 0 0 0 15 2',
  external: 'M14 3h7v7M21 3 10 14M10 5H4v15h15v-6',
  upload: 'M4 15v5h16v-5M12 3v12M6 9l6-6 6 6',
  download: 'M4 15v5h16v-5M12 3v12M6 9l6 6 6-6',
  play: 'M6 4v16l14-8Z',
  zap: 'M13 2 3 14h9l-1 8 10-12h-9Z',
  lock: 'M5 11h14v10H5ZM7 11V7a5 5 0 0 1 10 0v4',
  chevronRight: 'M9 18l6-6-6-6',
  box: 'M12 2 2 7v10l10 5 10-5V7ZM2 7l10 5 10-5M12 12v10',
  maximize: 'M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7',
  minimize: 'M4 14h6v6M20 10h-6V4M14 10l7-7M3 21l7-7',
  search: 'M11 19a8 8 0 1 0 0-16 8 8 0 0 0 0 16ZM21 21l-4.3-4.3',
  help: 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20ZM9.1 9a3 3 0 0 1 5.8 1c0 2-3 3-3 3M12 17h.01',
  palette: 'M12 2a10 10 0 0 0 0 20 2 2 0 0 0 2-2v-.5a1.5 1.5 0 0 1 1.5-1.5H17a5 5 0 0 0 5-5c0-5.5-4.5-11-10-11Z',
  file: 'M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8ZM14 2v6h6'
};

export function icon(name) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('class', 'icon');
  svg.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS(svg.namespaceURI, 'path');
  path.setAttribute('d', paths[name] || paths.zap);
  svg.append(path);
  return svg;
}
