import { el, icon } from '../dom.js';
import { localize, t } from '../i18n.js';
import { THEMES } from '../store.js';
import { getEnabledReadyModels } from '../utils/seats.js';

function modeCountLabel(mode) {
  if (mode === 'quad') return '4';
  if (mode === 'trio') return '3';
  if (mode === 'duo') return '2';
  return '1';
}

export function createSidebar(store, { onNewThread, onOpenThread, onDeleteThread, onOpenDrawer }) {
  const collapseBtn = Object.assign(el('button', 'icon-btn icon-btn-sm', icon('panelLeft', 'icon-sm')), {
    type: 'button',
    onclick: () => store.toggleSidebar()
  });
  localize(collapseBtn, 'title', ['折叠侧栏 (⌘B)', 'Collapse sidebar (⌘B)']);

  const head = el('div', 'sidebar-head',
    el('div', 'brand',
      Object.assign(el('img', 'brand-logo'), { src: '/logo.jpg', alt: '' }),
      el('span', 'brand-name', 'Tongtou Matrix')),
    collapseBtn);

  const newBtn = Object.assign(el('button', 'btn', icon('plus', 'icon-sm'), ['新建对话', 'New conversation']), {
    type: 'button',
    onclick: onNewThread
  });

  const listEl = el('div', 'thread-list');

  const modelsCount = el('span', 'nav-item-count');
  const modelsBtn = Object.assign(el('button', 'nav-item',
    icon('sliders', 'icon-sm'),
    el('span', 'nav-item-label', ['模型与订阅', 'Models & Keys']),
    modelsCount), { type: 'button', onclick: () => onOpenDrawer('models') });

  const trustBtn = Object.assign(el('button', 'nav-item',
    icon('shield', 'icon-sm'),
    el('span', 'nav-item-label', ['防篡改与审计', 'Trust & Audit'])),
  { type: 'button', onclick: () => onOpenDrawer('trust') });

  const helpBtn = Object.assign(el('button', 'nav-item',
    icon('help', 'icon-sm'),
    el('span', 'nav-item-label', ['帮助与快捷键', 'Help & Shortcuts'])),
  { type: 'button', onclick: () => onOpenDrawer('guide') });

  const langBtn = Object.assign(el('button', 'btn btn-ghost btn-xs', 'EN / 中文'), {
    type: 'button',
    onclick: () => store.applyLocale(store.state.locale === 'zh-CN' ? 'en' : 'zh-CN', true)
  });

  const themeBtn = Object.assign(el('button', 'btn btn-ghost btn-xs'), {
    type: 'button',
    onclick: () => store.cycleTheme()
  });

  const foot = el('div', 'sidebar-foot',
    modelsBtn,
    trustBtn,
    helpBtn,
    el('div', 'sidebar-prefs', langBtn, themeBtn));

  const root = el('aside', 'sidebar',
    head,
    el('div', 'sidebar-new', newBtn),
    el('div', 'sidebar-label', ['最近会话', 'Recent']),
    listEl,
    foot);

  function renderThreads() {
    const items = store.state.threads || [];
    if (!items.length) {
      listEl.replaceChildren(el('p', 'thread-empty', ['暂无会话记录', 'No conversations yet']));
      return;
    }
    listEl.replaceChildren(...items.map(th => {
      const del = Object.assign(el('button', 'thread-del', icon('x', 'icon-sm')), {
        type: 'button',
        onclick: e => { e.stopPropagation(); onDeleteThread(th.id); }
      });
      localize(del, 'title', ['删除会话', 'Delete']);
      const tag = modeCountLabel(th.mode) + (th.converged ? '✓' : '');
      const row = el('div', 'thread-item' + (th.id === store.state.activeThreadId ? ' is-active' : ''),
        el('span', 'thread-count' + (th.converged ? ' is-converged' : ''), tag),
        el('span', 'thread-title', th.title || t('未命名会话', 'Untitled')),
        del);
      row.onclick = () => onOpenThread(th.id);
      return row;
    }));
  }

  function syncMeta() {
    const enabledReady = getEnabledReadyModels(store.state.models, store.state.prefs).length;
    modelsCount.textContent = String(enabledReady);
    const cur = THEMES.find(x => x.id === store.state.theme) || THEMES[0];
    themeBtn.replaceChildren(icon(cur.icon, 'icon-sm'), el('span', '', cur.name));
  }

  renderThreads();
  syncMeta();
  return { el: root, renderThreads, syncMeta };
}
