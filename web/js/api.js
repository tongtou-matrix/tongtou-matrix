import { t } from './i18n.js';

const initialHashParams = new URLSearchParams(location.hash.slice(1));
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
    // Private storage may be disabled.
  }
  return supplied || '';
}

const token = readCapability();

export function hasToken() {
  return /^[a-f0-9]{64}$/.test(token || '');
}

export function buildNewTabHref() {
  if (hasToken()) return `${location.pathname}#token=${token}&new=1`;
  return `${location.pathname}#new=1`;
}

const fallbackErrors = {
  400: ['请核对输入内容或参数格式', 'Check your input and parameters'],
  401: ['请重新打开 tongtou web 打印的完整链接', 'Reopen the full link printed by tongtou web'],
  403: ['请求被本地安全策略拦截', 'Request blocked by local security policy'],
  404: ['未找到对应资源', 'Resource not found'],
  409: ['状态已变更或席位忙碌，请稍后重试', 'State changed or seat busy; retry shortly'],
  413: ['输入内容超过单次大小限制', 'Request exceeds size limit'],
  422: ['脱敏校验未通过', 'Redaction verification failed'],
  429: ['并发流数量已达上限，请先等待或停止', 'Too many concurrent streams'],
  500: ['本地服务内部错误', 'Local server error']
};

function makeError(status, detail) {
  const pair = fallbackErrors[status] || ['操作失败', 'Operation failed'];
  const clean = (detail || '').trim();
  const zh = clean ? `${status} · ${clean}` : `${status} · ${pair[0]}`;
  const en = clean ? `${status} · ${clean}` : `${status} · ${pair[1]}`;
  return Object.assign(new Error(t(zh, en)), { status, translations: [zh, en] });
}

export async function api(path, body, opts = {}) {
  if (!hasToken()) throw makeError(401, '');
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
    throw new Error(t('与本地服务连接中断，请确认 tongtou web 正在运行', 'Lost connection to local server. Ensure tongtou web is running.'));
  }
  if (reply.ok) return reply.json();
  if (path === '/history' && reply.status === 409 && reply.headers.get('content-type')?.includes('application/json')) {
    const data = await reply.json();
    if (data.audit?.valid === false) return data;
  }
  const detail = await reply.text().catch(() => '');
  throw makeError(reply.status, detail.slice(0, 220));
}

export async function apiStream(path, body, handlers, signal) {
  if (!hasToken()) throw makeError(401, '');
  let reply;
  try {
    reply = await fetch('/api/v1' + path, {
      method: 'POST',
      headers: {
        'X-Tongtou-Token': token,
        'Content-Type': 'application/json',
        Accept: 'text/event-stream'
      },
      body: JSON.stringify(body),
      credentials: 'same-origin',
      cache: 'no-store',
      mode: 'same-origin',
      redirect: 'error',
      signal
    });
  } catch (err) {
    if (err?.name === 'AbortError') return;
    throw new Error(t('流式连接中断，请检查本地服务', 'Streaming connection interrupted.'));
  }
  if (!reply.ok) {
    const detail = await reply.text().catch(() => '');
    throw makeError(reply.status, detail.slice(0, 220));
  }
  if (!reply.body) throw new Error(t('浏览器不支持流式响应', 'Browser does not support streaming body.'));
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
      handlers[name]?.(JSON.parse(raw));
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
      if (line === '') flushFrame();
      else if (line.startsWith('event:')) eventName = line.slice(6).trim();
      else if (line.startsWith('data:')) dataLines.push(line.slice(5).trimStart());
    }
  }
  flushFrame();
}
