import { localize, t } from './i18n.js';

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

export function toggleSwitch(checked, onChange, disabled = false) {
  const input = document.createElement('input');
  input.type = 'checkbox';
  input.checked = Boolean(checked);
  input.disabled = Boolean(disabled);
  input.onchange = () => onChange(input.checked, input);
  return el('label', 'switch', input, el('span', 'switch-track'));
}

let toastTimer = null;
export function notify(message, isError = false) {
  const box = document.getElementById('toast');
  if (!box) return;
  clearTimeout(toastTimer);
  box.replaceChildren(el('span', '', message));
  box.classList.toggle('is-error', Boolean(isError));
  box.hidden = false;
  toastTimer = setTimeout(() => { box.hidden = true; }, isError ? 5200 : 2400);
}

export function action(label, run, className = 'btn', glyph = '') {
  const btn = el('button', className, glyph ? icon(glyph) : null, label);
  btn.type = 'button';
  btn.onclick = async e => {
    e.stopPropagation();
    if (btn.disabled) return;
    btn.disabled = true;
    btn.setAttribute('aria-busy', 'true');
    try {
      await run(e);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err?.translations || err?.message || String(err), true);
    } finally {
      btn.removeAttribute('aria-busy');
      btn.disabled = false;
    }
  };
  return btn;
}

export function copy(text, label = ['复制', 'Copy']) {
  return action(label, async () => {
    try {
      await navigator.clipboard.writeText(text);
      notify(['已复制到剪贴板', 'Copied to clipboard']);
    } catch {
      notify(['剪贴板不可用，请手动复制', 'Clipboard unavailable'], true);
    }
  }, 'btn btn-ghost btn-xs', 'copy');
}

export function sealReceipt(pack) {
  const digest = pack.anchor_sha256 || '';
  return el('div', 'card stack-sm',
    el('div', 'row-sm',
      el('span', 'badge badge-good', icon('check', 'icon-sm'), ['已加盖 Ed25519 封条', 'Sealed with Ed25519']),
      el('code', 'text-xs mono', pack.pack_id || '')),
    el('details', 'fold',
      el('summary', '', ['查看验真命令与 SHA-256 指纹', 'Show verify command & SHA-256']),
      el('div', 'stack-xs',
        el('div', 'spread', el('span', 'text-xs text-muted', 'SHA-256'), copy(digest)),
        el('pre', 'code-box', digest),
        el('div', 'spread', el('span', 'text-xs text-muted', ['验真命令', 'Verify command']), copy(pack.verify_command || '')),
        el('pre', 'code-box', pack.verify_command || ''))));
}

const ICONS = {
  plus: 'M12 5v14M5 12h14',
  panelLeft: 'M3 4h18v16H3ZM9 4v16',
  folder: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z',
  git: 'M6 3v12M18 9a3 3 0 1 0 0-6 3 3 0 0 0 0 6ZM6 21a3 3 0 1 0 0-6 3 3 0 0 0 0 6ZM18 9a9 9 0 0 1-9 9',
  sliders: 'M4 21v-7m0-4V3m8 18v-9m0-4V3m8 18v-5m0-4V3M2 14h4m4-6h4m4 8h4',
  shield: 'M12 2 3 6v6q0 6 9 10 9-4 9-10V6ZM8 12l3 3 5-6',
  sun: 'M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0ZM12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5',
  moon: 'M21 13a9 9 0 1 1-10-10A8 8 0 0 0 21 13Z',
  palette: 'M12 2a10 10 0 0 0 0 20 2 2 0 0 0 2-2v-.5a1.5 1.5 0 0 1 1.5-1.5H17a5 5 0 0 0 5-5c0-5.5-4.5-11-10-11Z',
  send: 'M22 2 11 13M22 2l-7 20-4-9-9-4Z',
  stop: 'M6 6h12v12H6Z',
  copy: 'M9 9h12v12H9ZM15 5V3H3v12h2',
  check: 'M20 6 9 17l-5-5',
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
  chevronDown: 'M6 9l6 6 6-6',
  chevronRight: 'M9 18l6-6-6-6',
  maximize: 'M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7',
  minimize: 'M4 14h6v6M20 10h-6V4M14 10l7-7M3 21l7-7',
  search: 'M11 19a8 8 0 1 0 0-16 8 8 0 0 0 0 16ZM21 21l-4.3-4.3',
  help: 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20ZM9.1 9a3 3 0 0 1 5.8 1c0 2-3 3-3 3M12 17h.01',
  more: 'M12 12h.01M19 12h.01M5 12h.01',
  file: 'M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8ZM14 2v6h6',
  arrowUp: 'M12 19V5M5 12l7-7 7 7',
  arrowLeft: 'M19 12H5M12 19l-7-7 7-7',
  rotateCcw: 'M3 12a9 9 0 1 0 3-6.7L3 8M3 3v5h5',
  userPlus: 'M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8ZM19 8v6M22 11h-6'
};

export function icon(name, extraClass = '') {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('class', extraClass ? `icon ${extraClass}` : 'icon');
  svg.setAttribute('aria-hidden', 'true');
  const p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
  p.setAttribute('d', ICONS[name] || ICONS.help);
  svg.append(p);
  return svg;
}

let activeOverlayCleanup = null;

export function closeOverlay() {
  if (activeOverlayCleanup) {
    const fn = activeOverlayCleanup;
    activeOverlayCleanup = null;
    fn();
  }
}

export function openPopover(anchor, contentNode, { align = 'left' } = {}) {
  closeOverlay();
  const root = document.getElementById('overlay-root');
  if (!root || !anchor) return () => {};

  const backdrop = el('div', 'popover-backdrop');
  const pop = el('div', 'popover', contentNode);
  root.append(backdrop, pop);

  const position = () => {
    const r = anchor.getBoundingClientRect();
    const pr = pop.getBoundingClientRect();
    let top = r.bottom + 6;
    if (top + pr.height > window.innerHeight - 12 && r.top - pr.height - 6 > 12) {
      top = r.top - pr.height - 6;
    }
    let left = align === 'right' ? r.right - pr.width : r.left;
    left = Math.max(8, Math.min(left, window.innerWidth - pr.width - 8));
    pop.style.top = `${Math.round(top)}px`;
    pop.style.left = `${Math.round(left)}px`;
  };
  position();

  const onKey = e => { if (e.key === 'Escape') closeOverlay(); };
  const cleanup = () => {
    window.removeEventListener('keydown', onKey);
    window.removeEventListener('resize', closeOverlay);
    backdrop.remove();
    pop.remove();
  };
  backdrop.onclick = closeOverlay;
  window.addEventListener('keydown', onKey);
  window.addEventListener('resize', closeOverlay);
  activeOverlayCleanup = cleanup;
  return closeOverlay;
}

export function openModal({ title, body, footer, className = '' }) {
  closeOverlay();
  const root = document.getElementById('overlay-root');
  if (!root) return () => {};

  const closeBtn = el('button', 'icon-btn icon-btn-sm', icon('x'));
  closeBtn.type = 'button';
  closeBtn.onclick = closeOverlay;

  const modal = el('div', className ? `modal ${className}` : 'modal',
    title ? el('div', 'modal-head', el('h3', 'modal-title', title), closeBtn) : null,
    el('div', 'modal-body', body),
    footer ? el('div', 'modal-foot', footer) : null);
  modal.onclick = e => e.stopPropagation();

  const backdrop = el('div', 'modal-backdrop', modal);
  backdrop.onclick = closeOverlay;
  root.append(backdrop);

  const onKey = e => { if (e.key === 'Escape') closeOverlay(); };
  const cleanup = () => {
    window.removeEventListener('keydown', onKey);
    backdrop.remove();
  };
  window.addEventListener('keydown', onKey);
  activeOverlayCleanup = cleanup;
  return closeOverlay;
}

export function roleLabel(role) {
  switch (role) {
    case 'lead': return ['主对话', 'Primary'];
    case 'deputy_a': return ['审席 1', 'Reviewer 1'];
    case 'deputy_b': return ['审席 2', 'Reviewer 2'];
    case 'blade': return ['审席 3', 'Reviewer 3'];
    default: return [role, role];
  }
}

export const roleLabelText = role => t(...roleLabel(role));
