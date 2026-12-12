// A capability belongs to one loopback service. Only reuse it on a tab reload.
function readCapability() {
  const supplied = new URLSearchParams(location.hash.slice(1)).get('token');
  history.replaceState(null, '', location.pathname);
  const key = 'tongtou.capability';
  try {
    if (supplied === null && performance.getEntriesByType('navigation')[0]?.type === 'reload') {
      return sessionStorage.getItem(key);
    }
    sessionStorage.removeItem(key);
    if (/^[a-f0-9]{64}$/.test(supplied)) sessionStorage.setItem(key, supplied);
  } catch {
    // Private storage may be disabled. The original link still works.
  }
  return supplied;
}
const token = readCapability();

const errors = {
  400: ['请核对输入内容、格式与长度。', 'Check the input, format and length.'],
  401: ['请重新打开 tongtou web 打印的完整链接。', 'Reopen the full link printed by tongtou web.'],
  403: ['请求被拒绝，请检查连接与路由就绪状态。', 'Request denied. Check the connection and route readiness.'],
  409: ['预览已失效或范围已变更，请刷新记录或重新预览。', 'The preview expired or the scope changed. Refresh records or preview again.'],
  413: ['请求超过大小限制。', 'Request exceeds the size limit.'],
  422: ['脱敏结果未通过校验。', 'Redaction checks failed.'],
  500: ['本地状态不可用，请先检查记录。', 'Local state unavailable. Check history before retrying.']
};

function requestError(pair, status) {
  const translations = status ? pair.map(text => status + ' · ' + text) : pair;
  return Object.assign(Error(t(...translations)), { translations });
}

export async function api(path, body) {
  if (!/^[a-f0-9]{64}$/.test(token)) throw requestError(errors[401], 401);
  const headers = { 'X-Tongtou-Token': token };
  const post = body !== undefined;
  if (post && !(body instanceof FormData)) {
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(body);
  }
  let reply;
  try {
    reply = await fetch('/api/v1' + path, {
      method: post ? 'POST' : 'GET', headers, body, credentials: 'omit',
      cache: 'no-store', mode: 'same-origin', redirect: 'error'
    });
  } catch {
    throw Error(t('连接中断，请检查本地服务与记录。', 'Connection lost. Check the local server and history.'));
  }
  if (reply.ok) return reply.json();
  if (path === '/history' && reply.status === 409 && reply.headers.get('content-type')?.includes('application/json')) {
    const data = await reply.json();
    if (data.audit?.valid === false) return data;
  }
  const reason = errors[reply.status] || ['操作失败', 'Operation failed'];
  throw requestError(reason, reply.status);
}

// Text bindings stay with their DOM nodes. Discarding a result also releases its translations.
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

export const field = (name, control) => el('label', 'field', el('span', '', name), control);
export const check = (name, control) => el('label', 'check', control, name);

let timer;
export function notify(message, failure = false) {
  const toast = document.querySelector('#toast');
  clearTimeout(timer);
  toast.replaceChildren(el('span', '', message));
  toast.classList.toggle('danger', failure);
  toast.hidden = false;
  timer = setTimeout(() => { toast.hidden = true; }, failure ? 6500 : 2200);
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
      notify(error.translations || error.message, true);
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
      notify(['已复制', 'Copied']);
    } catch {
      notify(['剪贴板不可用，请手动复制。', 'Clipboard unavailable. Select the text to copy.'], true);
    }
  }, 'copy', 'copy');
}

export function receipt(pack) {
  const digest = pack.anchor_sha256;
  return el('section', 'inset stack receipt',
    el('div', 'row good', icon('shield'), el('strong', '', ['已封存至本机', 'Sealed locally'])),
    el('code', 'pack-id', pack.pack_id),
    el('div', 'spread', ['锚 SHA-256', 'Anchor SHA-256'], copy(digest, ['复制锚摘要', 'Copy digest'])),
    el('code', 'digest', digest), el('pre', '', pack.verify_command),
    el('div', 'spread', el('span', 'mono muted', 'official_pass: ' + pack.official_pass),
      copy(pack.verify_command, ['复制验真命令', 'Copy verify command'])));
}

const paths = {
  workbench: "M3 4h18v16H3ZM3 9h18M9 9v11",
  clock: "M3 12a9 9 0 1 1 9 9 9 9 0 0 1-9-9M12 7v5l3 2",
  history: "M3 11a9 9 0 1 1 2 7M3 5v6h6M12 7v5l3 2",
  arrow: "M4 12h16m-6-6 6 6-6 6",
  activity: "M2 12h5l3-9 4 18 3-9h5",
  external: "M14 3h7v7M21 3 10 14M10 5H4v15h15v-6",
  upload: "M4 15v5h16v-5M12 3v12M6 9l6-6 6 6",
  download: "M4 15v5h16v-5M12 3v12M6 9l6 6 6-6",
  trash: "M3 6h18M6 6l1 15h10l1-15M9 6V3h6v3M10 10v7m4-7v7",
  refresh: "M20 4v6h-6M4 20v-6h6M20 10a8 8 0 0 0-15-2M4 14a8 8 0 0 0 15 2",
  sparkles: "M10 3q1 8 8 9-7 1-8 9-1-8-8-9 7-1 8-9M19 2v6m-3-3h6",

  person:"M16 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM4 21v-2a6 5 0 0 1 6-5h4a6 5 0 0 1 6 5v2",
  group:"M13 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM2 21v-2q0-5 7-5t7 5v2M17 4a4 4 0 0 1 0 7M18 14q4 1 4 6",
  sun:"M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0Z" +
    "M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5",
  moon:"M21 13a9 9 0 1 1-10-10A8 8 0 0 0 21 13Z",
  shield:"M12 2 3 6v6q0 6 9 10 9-4 9-10V6ZM8 12l3 3 5-6",
  scan:"M3 8V4h5m8 0h5v4M3 16v4h5m8 0h5v-4M2 12h20m-14-3h8M8 15h5",
  box:"M12 2 2 7v10l10 5 10-5V7ZM2 7l10 5 10-5M12 12v10M7 4.5l10 5",
  play:"M6 4v16l14-8Z",
  copy:"M9 9h12v12H9ZM15 5V3H3v12h2",
  plug:"M8 3v5m8-5v5M5 8h14v4a7 7 0 0 1-14 0ZM12 19v3",
};
export function icon(name) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("class", "icon");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(svg.namespaceURI, "path");
  path.setAttribute("d", paths[name]);
  svg.append(path);
  return svg;
}
