import { api } from '../api.js';
import { el, icon } from '../dom.js';
import { t } from '../i18n.js';

export function attachFilePicker(inputEl, wrapEl, onPick, getWorkspacePath) {
  let pop = null;
  let cachedFiles = null;
  let cachedWS = '';
  let items = [];
  let activeIdx = 0;

  const close = () => {
    if (pop) { pop.remove(); pop = null; }
    items = [];
  };

  async function ensureFiles() {
    const ws = getWorkspacePath() || '';
    if (!ws) return [];
    if (cachedFiles && cachedWS === ws) return cachedFiles;
    const res = await api('/workspace/files?worktree=' + encodeURIComponent(ws)).catch(() => ({ files: [] }));
    cachedWS = ws;
    cachedFiles = Array.isArray(res.files) ? res.files : [];
    return cachedFiles;
  }

  function findTrigger() {
    const pos = inputEl.selectionStart ?? inputEl.value.length;
    const before = inputEl.value.slice(0, pos);
    const m = /(?:^|\s)@([^\s@]{0,120})$/.exec(before);
    if (!m) return null;
    return { start: pos - m[1].length - 1, end: pos, query: m[1].toLowerCase() };
  }

  function render(trigger) {
    if (!items.length) { close(); return; }
    if (!pop) {
      pop = el('div', 'file-picker-pop');
      wrapEl.append(pop);
    }
    pop.replaceChildren(...items.map((f, idx) => {
      const btn = el('button', 'menu-item' + (idx === activeIdx ? ' is-active' : ''),
        icon('file', 'icon-sm'),
        el('span', 'mono text-xs truncate', f));
      btn.type = 'button';
      btn.onmousedown = e => {
        e.preventDefault();
        choose(f, trigger);
      };
      return btn;
    }));
  }

  function choose(file, trigger) {
    const val = inputEl.value;
    inputEl.value = val.slice(0, trigger.start) + val.slice(trigger.end);
    inputEl.selectionStart = inputEl.selectionEnd = trigger.start;
    onPick(file);
    close();
    inputEl.focus();
  }

  inputEl.addEventListener('input', async () => {
    const trigger = findTrigger();
    if (!trigger) { close(); return; }
    const all = await ensureFiles();
    const cur = findTrigger();
    if (!cur || cur.query !== trigger.query) return;
    items = all.filter(f => f.toLowerCase().includes(cur.query)).slice(0, 12);
    activeIdx = 0;
    if (!items.length && cur.query === '') {
      if (!pop) { pop = el('div', 'file-picker-pop'); wrapEl.append(pop); }
      pop.replaceChildren(el('div', 'text-xs text-muted picker-section-title',
        getWorkspacePath() ? t('未找到可引用文件', 'No files found') : t('请先绑定项目目录', 'Bind a project folder first')));
      return;
    }
    render(cur);
  });

  inputEl.addEventListener('keydown', e => {
    if (!pop || !items.length) return;
    const trigger = findTrigger();
    if (!trigger) { close(); return; }
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      activeIdx = (activeIdx + 1) % items.length;
      render(trigger);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      activeIdx = (activeIdx - 1 + items.length) % items.length;
      render(trigger);
    } else if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault();
      e.stopImmediatePropagation();
      choose(items[activeIdx], trigger);
    } else if (e.key === 'Escape') {
      e.preventDefault();
      close();
    }
  });

  inputEl.addEventListener('blur', () => setTimeout(close, 140));
  return { invalidate: () => { cachedFiles = null; }, close };
}
