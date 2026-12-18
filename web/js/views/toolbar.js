import { buildNewTabHref } from '../api.js';
import { closeOverlay, el, icon, notify, openPopover } from '../dom.js';
import { localize, t } from '../i18n.js';
import { exportThreadMarkdown } from '../utils/export.js';
import { computeIndependence } from '../utils/seats.js';
import { openAddReviewerPicker } from './seat_picker.js';

export function createToolbar(store, {
  autoCtrl,
  streamCtrl,
  onOpenDrawer,
  onOpenPalette,
  onOpenLineup
}) {
  const expandBtn = Object.assign(el('button', 'icon-btn icon-btn-sm btn-expand-sidebar', icon('panelLeft', 'icon-sm')), {
    type: 'button',
    onclick: () => store.toggleSidebar()
  });
  localize(expandBtn, 'title', ['展开侧栏 (⌘B)', 'Expand sidebar (⌘B)']);

  const wsName = el('span', 'truncate');
  const wsDirty = el('span', 'ws-dirty');
  wsDirty.hidden = true;
  const wsBtn = Object.assign(el('button', 'btn btn-ghost btn-sm ws-btn', icon('folder', 'icon-sm'), wsName, wsDirty), {
    type: 'button',
    onclick: () => onOpenDrawer('workspace')
  });

  const gradeBadge = el('span', 'badge');
  gradeBadge.hidden = true;

  const addSeatBtn = el('button', 'btn btn-ghost btn-sm', icon('plus', 'icon-sm'), ['新增审席', 'Add reviewer']);
  addSeatBtn.type = 'button';
  addSeatBtn.hidden = true;
  addSeatBtn.onclick = () => {
    openAddReviewerPicker(addSeatBtn, store, {
      onPick: route => store.addReviewerSeat(route),
      onManage: () => onOpenDrawer('models')
    });
  };

  const autoBtn = Object.assign(el('button', 'btn btn-xs auto-pill', el('span', 'dot'), ['自主: 开', 'Auto: On']), {
    type: 'button',
    onclick: () => autoCtrl.promptToggle()
  });
  autoBtn.hidden = true;

  const permBtn = el('button', 'btn btn-sm perm-pill');
  permBtn.type = 'button';
  permBtn.onclick = () => {
    if (store.state.permission === 'read_only' && !store.state.workspace?.path) {
      notify(['请先绑定项目目录再开启可写模式', 'Bind a workspace folder first'], true);
      onOpenDrawer('workspace');
      return;
    }
    store.state.permission = store.state.permission === 'read_only' ? 'workspace' : 'read_only';
    sync();
  };

  const cmdBtn = Object.assign(el('button', 'btn btn-ghost btn-sm', icon('search', 'icon-sm'), el('kbd', 'kbd', '⌘K')), {
    type: 'button',
    onclick: onOpenPalette
  });
  localize(cmdBtn, 'title', ['命令面板 (⌘K)', 'Command palette (⌘K)']);

  const moreBtn = Object.assign(el('button', 'icon-btn icon-btn-sm', icon('more')), {
    type: 'button'
  });
  localize(moreBtn, 'title', ['更多操作', 'More actions']);
  moreBtn.onclick = () => {
    const a = store.state.autonomous;
    const menu = el('div', 'stack-xs');
    const addItem = (glyph, label, run, opts = {}) => {
      const b = el('button', 'menu-item' + (opts.danger ? ' is-danger' : ''), icon(glyph, 'icon-sm'), el('span', 'flex-1', label), opts.kbd ? el('kbd', 'kbd', opts.kbd) : null);
      b.type = 'button';
      if (opts.disabled) b.disabled = true;
      b.onclick = () => { closeOverlay(); run(); };
      menu.append(b);
    };

    addItem('shield',
      a.enabled ? ['关闭受控自主模式', 'Disable autonomous mode'] : ['开启受控自主模式…', 'Enable autonomous mode…'],
      () => autoCtrl.promptToggle());
    addItem('sliders', ['席位分工与规则', 'Seat duties & rules'], onOpenLineup);
    menu.append(el('div', 'menu-sep'));
    addItem('shield', ['封存当前结论 (Ed25519)', 'Seal current run'], () => streamCtrl.sealCurrentRun(), {
      disabled: !store.state.lastRunId
    });
    addItem('download', ['导出 Markdown 报告', 'Export Markdown'], () => exportThreadMarkdown(store.state.activeThread), {
      disabled: !store.state.activeThread?.turns?.length
    });
    addItem('external', ['新开独立标签页', 'Open new tab'], () => window.open(buildNewTabHref(), '_blank', 'noopener'), {
      kbd: '⌃T'
    });
    menu.append(el('div', 'menu-sep'));
    addItem('sliders', ['重新运行首次配置引导', 'Re-run setup wizard'], () => store.setView('onboarding'));

    openPopover(moreBtn, menu, { align: 'right' });
  };

  const root = el('header', 'toolbar',
    el('div', 'toolbar-left', expandBtn, wsBtn),
    el('div', 'toolbar-center row-sm', gradeBadge, addSeatBtn),
    el('div', 'toolbar-right', autoBtn, permBtn, cmdBtn, moreBtn));

  function sync() {
    const ws = store.state.workspace;
    const name = ws?.name || (ws?.path ? ws.path.split(/[\\/]/).filter(Boolean).pop() : '');
    wsName.textContent = name || t('未绑定目录', 'No folder');
    const dirty = ws?.is_git ? (ws.files?.length || 0) : 0;
    wsDirty.hidden = dirty === 0;
    wsDirty.textContent = String(dirty);

    const count = store.state.activeSeats.length;
    if (count >= 2) {
      const ind = computeIndependence(store.state.models, store.state.activeSeats);
      gradeBadge.className = `badge ${ind.tone}`.trim();
      gradeBadge.replaceChildren(el('span', 'dot'), el('span', '', ind.label));
      gradeBadge.hidden = false;
    } else {
      gradeBadge.hidden = true;
    }
    addSeatBtn.hidden = !(count >= 2 && count < 4);

    const isWrite = store.state.permission === 'workspace';
    permBtn.classList.toggle('is-write', isWrite);
    permBtn.replaceChildren(icon(isWrite ? 'zap' : 'lock', 'icon-sm'), el('span', '', isWrite ? ['可写', 'Writable'] : ['只读', 'Read-only']));

    autoBtn.hidden = !(store.state.autonomous.known && store.state.autonomous.enabled);

    const busyPrefix = store.anyBusy() ? '● ' : '';
    document.title = `${busyPrefix}${name ? name + ' — ' : ''}Tongtou Matrix`;
  }

  sync();
  return { el: root, sync };
}
