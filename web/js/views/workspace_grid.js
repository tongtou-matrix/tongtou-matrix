import { el, icon } from '../dom.js';
import { createPaneView } from './pane.js';
import { openAddReviewerPicker } from './seat_picker.js';

export function createWorkspaceGrid(store, { streamCtrl, onOpenModels, onOpenWorkspace }) {
  const stage = el('main', 'workspace-stage');
  const panes = new Map(); // role -> paneView

  const primaryCol = el('div', 'pane-col-primary');
  const secondaryCol = el('div', 'pane-col-secondary');
  const handle = el('div', 'split-handle');

  let dragging = false;
  handle.addEventListener('pointerdown', e => {
    dragging = true;
    handle.classList.add('is-dragging');
    handle.setPointerCapture(e.pointerId);
  });
  handle.addEventListener('pointermove', e => {
    if (!dragging) return;
    const rect = stage.getBoundingClientRect();
    const pct = Math.max(28, Math.min(72, ((e.clientX - rect.left) / rect.width) * 100));
    store.state.splitPct = pct;
    stage.style.setProperty('--split-pct', `${pct.toFixed(1)}%`);
  });
  const endDrag = () => {
    if (!dragging) return;
    dragging = false;
    handle.classList.remove('is-dragging');
  };
  handle.addEventListener('pointerup', endDrag);
  handle.addEventListener('pointercancel', endDrag);

  const addBtn = el('button', 'btn btn-sm add-seat-fab', icon('plus', 'icon-sm'), ['新增审席', 'Add reviewer']);
  addBtn.type = 'button';
  addBtn.onclick = () => {
    openAddReviewerPicker(addBtn, store, {
      onPick: route => store.addReviewerSeat(route),
      onManage: onOpenModels
    });
  };

  function getOrCreatePane(seat) {
    if (panes.has(seat.role)) return panes.get(seat.role);
    const pv = createPaneView(store, seat, {
      streamCtrl,
      onOpenModels,
      onOpenWorkspace,
      onClose: role => store.removeSeat(role)
    });
    panes.set(seat.role, pv);
    return pv;
  }

  function renderEmptyNoModel() {
    const btn = Object.assign(el('button', 'btn btn-primary', icon('sliders', 'icon-sm'), ['配置模型与订阅', 'Configure models']), {
      type: 'button', onclick: onOpenModels
    });
    const demoBtn = Object.assign(el('button', 'btn btn-ghost', icon('play', 'icon-sm'), ['体验离线演示', 'Run offline demo']), {
      type: 'button', onclick: () => streamCtrl.runOfflineDemo()
    });
    stage.className = 'workspace-stage count-1';
    stage.replaceChildren(el('div', 'pane-welcome',
      el('h2', 'pane-welcome-title', ['尚未选择默认主对话', 'No primary model selected']),
      el('p', 'pane-welcome-sub', ['先在配置页启用至少一个订阅、API 或自定义 URL，即可开始对话。', 'Enable at least one subscription, API, or custom URL to start.']),
      el('div', 'row-sm', btn, demoBtn)));
  }

  function layout() {
    const seats = store.state.activeSeats;
    if (!seats.length) {
      renderEmptyNoModel();
      return;
    }

    const activeRoleSet = new Set(seats.map(s => s.role));
    for (const [r, pv] of [...panes.entries()]) {
      if (!activeRoleSet.has(r)) {
        pv.el.remove();
        panes.delete(r);
      }
    }

    const count = seats.length;
    const zoomed = store.state.zoomedRole;
    stage.className = `workspace-stage count-${count}` + (zoomed ? ' is-zoomed' : '');
    stage.style.setProperty('--split-pct', `${store.state.splitPct}%`);

    primaryCol.replaceChildren();
    secondaryCol.replaceChildren();

    const ordered = seats.map(getOrCreatePane);
    ordered.forEach(p => p.sync());

    if (zoomed && panes.has(zoomed)) {
      primaryCol.append(panes.get(zoomed).el);
      stage.replaceChildren(primaryCol);
      return;
    }

    if (count === 1) {
      primaryCol.append(ordered[0].el);
      stage.replaceChildren(primaryCol, addBtn);
      return;
    }

    if (count === 4) {
      primaryCol.append(ordered[0].el, ordered[3].el);
      secondaryCol.append(ordered[1].el, ordered[2].el);
      stage.replaceChildren(primaryCol, handle, secondaryCol);
      return;
    }

    // 2 or 3 seats
    primaryCol.append(ordered[0].el);
    for (let i = 1; i < ordered.length; i++) secondaryCol.append(ordered[i].el);
    stage.replaceChildren(primaryCol, handle, secondaryCol);
  }

  function syncAll() {
    for (const pv of panes.values()) pv.sync();
  }

  function reloadThread(thread) {
    panes.clear();
    layout();
    for (const pv of panes.values()) pv.renderThreadHistory(thread);
    if (store.state.activeSeats.length === 1) {
      panes.get('lead')?.focus();
    }
  }

  return {
    el: stage,
    layout,
    syncAll,
    reloadThread,
    getPane: role => panes.get(role)
  };
}
