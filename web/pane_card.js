import { cancelProcess } from './process_bar.js';
import { el, icon, localize, notify } from './api.js';
import { createSeatControls } from './seat_controls.js';
import { followLatest, seatViewport } from './seat_scroll.js';
import { installSeatQueue } from './seat_queue.js';
import {
  defaultVariantFor,
  modelBadge,
  populateSelect,
  populateVariantsAndEfforts
} from './pane_helpers.js';

import { renderPaneQuotaForRole } from './pane_metrics.js';
export { isClaudeSeatConfig, renderPaneCacheChip, renderPaneQuotaForRole, ensureStreamContainer,
  appendContextResetDivider, appendUserBubble, createAssistantBlock, renderVoteStrip } from './pane_metrics.js';

export function buildSeatPane(spec, deps) {
  const {
    ctx,
    state,
    lineup,
    filePicker,
    applyPaneFont,
    toggleZoom,
    setFocusedPane,
    syncSeatLockStates,
    updateLamp,
    syncBusToCtx,
    activeSeatPayload,
    renderPaneEmpty
  } = deps;

  const routeSel = el('select', 'pane-select');
  const modelSel = el('select', 'pane-model-select');
  const effortSel = el('select', 'pane-effort-select');
  localize(routeSel, 'aria-label', ['模型来源', 'Model provider']);
  localize(modelSel, 'aria-label', ['模型版本', 'Model variant']);
  localize(effortSel, 'aria-label', ['推理强度', 'Reasoning effort']);
  const setupLabel = el('span');
  const setupBtn = el('button', 'btn-setup-key', icon('key'), setupLabel);
  setupBtn.type = 'button';
  setupBtn.hidden = true;

  const fontBadge = el('span', 'pane-font-badge');
  fontBadge.hidden = true;
  localize(fontBadge, 'title', ['点击复位本屏字号 (⌘0)', 'Click to reset pane font size (⌘0)']);
  fontBadge.onclick = () => applyPaneFont(spec.role, 13.5, true);

  const statusBadge = el('span', 'pane-timer');
  const stopSeatBtn = el('button', 'btn-stop-seat', icon('stop'));
  stopSeatBtn.type = 'button';
  stopSeatBtn.hidden = true;
  localize(stopSeatBtn, 'title', ['仅停止本席位运行', 'Stop only this seat']);

  const copyPaneBtn = el('button', 'icon-btn btn-xs', icon('copy'));
  copyPaneBtn.type = 'button';
  localize(copyPaneBtn, 'title', ['复制本席最新回复', 'Copy latest reply']);

  const zoomBtn = el('button', 'icon-btn btn-xs', icon('maximize'));
  zoomBtn.type = 'button';
  localize(zoomBtn, 'title', ['放大/还原当前席位 (Esc)', 'Zoom / Restore pane (Esc)']);
  zoomBtn.onclick = () => toggleZoom(spec.role);

  const streamBox = el('div', 'pane-stream');
  const attachRow = el('div', 'attached-bar pane-attached-bar');
  attachRow.hidden = true;

  const paneStatusDot = el('span', 'pane-status-dot');
  const paneHealthText = el('span', 'pane-health-text');
  const paneQuota = el('span', 'pane-quota-pill');
  const paneClearBadge = el('span', 'pane-clear-badge');
  paneClearBadge.hidden = true;
  const paneCacheChip = el('span', 'pane-cache-chip');
  paneCacheChip.hidden = true;
  const paneModeTag = el('span', 'pane-mode-tag');
  const paneStatusLine = el('div', 'pane-status-line',
    el('div', 'pane-status-left', paneStatusDot, paneHealthText, paneQuota, paneClearBadge, paneCacheChip),
    paneModeTag);

  const panePromptGlyph = el('span', 'pane-prompt-glyph', '❯');
  const paneInput = el('textarea', 'pane-direct-input');
  paneInput.rows = 1;
  localize(paneInput, 'placeholder', [
    spec.role === 'lead'
      ? '发给主写席（单席直答；提及“三席协同”自动联动）…'
      : `发送至 ${spec.short[0]}（仅发送至当前席位）…`,
    spec.role === 'lead'
      ? 'Ask Lead (direct reply; mention "3-seat" to coordinate)...'
      : `Message ${spec.short[1]} (current seat only)...`
  ]);
  const fileBtn = el('button', 'pane-file-btn', '@');
  fileBtn.type = 'button';
  localize(fileBtn, 'title', ['附加当前项目源码文件 (@文件)', 'Attach workspace source files (@file)']);
  fileBtn.onclick = e => filePicker.togglePaneFilePicker(spec.role, fileBtn, e);

  const paneSendBtn = el('button', 'pane-direct-send', icon('send'));
  paneSendBtn.type = 'button';
  localize(paneSendBtn, 'title', [`发送给 ${spec.short[0]} (Enter)`, `Send to ${spec.short[1]} (Enter)`]);
  const paneInputRow = el('div', 'pane-input-row', panePromptGlyph, paneInput, fileBtn, paneSendBtn);
  const paneFoot = el('div', 'pane-foot', attachRow, paneInputRow, paneStatusLine);

  const controls = createSeatControls(modelSel, effortSel);
  const { modelWrap, modelPill, modelPop } = controls;

  const head = el('div', 'pane-head',
    el('div', 'pane-head-left',
      el('span', 'role-dot role-' + spec.accent),
      localize(el('span', 'pane-role', spec.short), 'title', spec.title),
      routeSel,
      modelWrap,
      setupBtn),
    el('div', 'pane-head-right', fontBadge, statusBadge, stopSeatBtn, copyPaneBtn, zoomBtn));

  const paneEl = el('section', 'pane pane-' + spec.accent, head, seatViewport(streamBox), paneFoot);
  paneEl.dataset.role = spec.role;
  paneEl.addEventListener('mouseenter', () => setFocusedPane(spec.role, false));
  paneEl.addEventListener('mousedown', () => setFocusedPane(spec.role, false));
  paneEl.addEventListener('focusin', e => setFocusedPane(spec.role, e.target === paneInput));

  const updatePaneModeTag = () => {
    const cur = state.seatConfig[spec.role];
    const m = ctx.models.find(x => x.route === cur.route);
    const v = (m?.variants || []).find(x => x.id === cur.model);
    const rawLabel = v?.label || cur.model || m?.label || cur.route;
    const shortLabel = rawLabel.replace(/\s*\((?:默认|Default)\)\s*/gi, '').trim();
    const effortShort = cur.effort ? cur.effort.replace(/^medium$/i, 'Med').replace(/^high$/i, 'High').replace(/^low$/i, 'Low') : '';
    const modeLabel = effortShort ? `${shortLabel} · ${effortShort}` : shortLabel;
    controls.showSelection(modeLabel, cur.effort);
    paneModeTag.textContent = modeLabel;
    paneModeTag.title = modeLabel;
    paneModeTag.hidden = true;
  };

  const syncControls = () => {
    const cur = state.seatConfig[spec.role];
    populateSelect(ctx.models, routeSel, cur.route, spec.role);
    const synced = populateVariantsAndEfforts(ctx.models, modelSel, effortSel, cur.route, cur.model, cur.effort);
    cur.model = synced.model;
    cur.effort = synced.effort;
    controls.refresh();
    const m = ctx.models.find(x => x.route === cur.route);
    const health = modelBadge(m);
    paneStatusDot.textContent = health.mark;
    paneStatusDot.className = 'pane-status-dot is-' + health.state;
    localize(paneHealthText, '', health.text);
    setupBtn.hidden = health.state === 'ready';
    localize(setupLabel, '', m?.group === 'cli' && m.installed && m.eligible !== false
      ? ['登录命令', 'Sign-in command'] : ['配置指引', 'Setup']);
    setupBtn.onclick = () => ctx.drawer.open('models', m?.route || '');
    updatePaneModeTag();
    renderPaneQuotaForRole({ role: spec.role, state });
    lineup.syncButtonLabel();
  };

  routeSel.onchange = async () => {
    const prevCfg = { ...state.seatConfig[spec.role] };
    const m = ctx.models.find(x => x.route === routeSel.value);
    state.seatConfig[spec.role] = { route: routeSel.value, ...defaultVariantFor(m) };
    syncControls();
    updateLamp();
    const ok = await lineup.handleSwap({
      role: spec.role, prevCfg, nextCfg: state.seatConfig[spec.role],
      threadId: state.currentThreadId,
      hasHistory: Boolean(state.currentThreadId && state.currentThreadObj?.turns?.length),
      isBusy: Boolean(state.activeMasterRun) || state.masterStreaming || uiState.busy,
      permission: state.permission, activeSeats: activeSeatPayload(),
      onRevert: old => { state.seatConfig[spec.role] = old; syncControls(); updateLamp(); },
      onEnvelope: env => { state.currentEnvelopes.push(env); syncBusToCtx(); }
    });
    if (ok && !state.currentThreadId && (state.paneUI.lead?.stream.querySelector('.lead-welcome') || state.paneUI.lead?.stream.querySelector('.solo-welcome'))) {
      renderPaneEmpty('lead');
    }
  };

  modelSel.onchange = async () => {
    const prevCfg = { ...state.seatConfig[spec.role] };
    const m = ctx.models.find(x => x.route === state.seatConfig[spec.role].route);
    const v = (m?.variants || []).find(x => x.id === modelSel.value);
    state.seatConfig[spec.role].model = modelSel.value;
    state.seatConfig[spec.role].effort = v?.default_effort || '';
    syncControls();
    updateLamp();
    const ok = await lineup.handleSwap({
      role: spec.role, prevCfg, nextCfg: state.seatConfig[spec.role],
      threadId: state.currentThreadId,
      hasHistory: Boolean(state.currentThreadId && state.currentThreadObj?.turns?.length),
      isBusy: Boolean(state.activeMasterRun) || state.masterStreaming || uiState.busy,
      permission: state.permission, activeSeats: activeSeatPayload(),
      onRevert: old => { state.seatConfig[spec.role] = old; syncControls(); updateLamp(); },
      onEnvelope: env => { state.currentEnvelopes.push(env); syncBusToCtx(); }
    });
    if (ok && !state.currentThreadId && (state.paneUI.lead?.stream.querySelector('.lead-welcome') || state.paneUI.lead?.stream.querySelector('.solo-welcome'))) {
      renderPaneEmpty('lead');
    }
  };

  effortSel.onchange = () => {
    if (effortSel.disabled || state.activeMasterRun || state.masterStreaming || uiState.busy || !effortSel.selectedOptions.length) {
      effortSel.value = state.seatConfig[spec.role].effort;
      return;
    }
    state.seatConfig[spec.role].effort = effortSel.value;
    updatePaneModeTag();
  };

  let paneHistIdx = -1;
  let paneDraft = '';
  const growInput = () => {
    paneInput.style.height = 'auto';
    const sh = paneInput.scrollHeight;
    paneInput.style.overflowY = sh > 108 ? 'auto' : 'hidden';
    paneInput.style.height = Math.min(108, Math.max(30, sh)) + 'px';
  };

  const uiState = {
    el: paneEl, routeSel, modelSel, effortSel, modelPill, modelPop, setupBtn, fontBadge, statusBadge, stopSeatBtn,
    copyPaneBtn, zoomBtn, stream: streamBox, paneFoot, paneQuota, paneClearBadge, paneCacheChip,
    paneInput, paneSendBtn, fileBtn, attachRow, growInput,
    lastText: '', syncControls,
    busy: false, ownerToken: 0, activeRunId: '', activeExecId: '', lastCompletedRunId: '', soloAbort: null,
    claimBusy(token, runId = '', abortCtrl = null, execId = '') {
      uiState.stopping = false;
      uiState.ownerToken = token;
      uiState.busy = true;
      uiState.activeRunId = runId;
      uiState.activeExecId = execId;
      uiState.soloAbort = abortCtrl || null;
      stopSeatBtn.hidden = false;
      queue.refresh();
      syncSeatLockStates();
    },
    setRunId(token, runId) {
      if (uiState.ownerToken === token && runId) {
        uiState.activeRunId = runId;
      }
    },
    setExecId(token, execId) {
      if (uiState.ownerToken === token && execId) {
        uiState.activeExecId = execId;
        if (uiState.stopping) uiState.stopOnlyThisSeat();
      }
    },
    releaseBusy(token, completedRunId = '', confirmed = false) {
      if (uiState.stopping && uiState.activeExecId && !confirmed) return;
      if (token !== uiState.ownerToken) return;
      uiState.stopping = false;
      if (completedRunId) uiState.lastCompletedRunId = completedRunId;
      uiState.busy = false;
      uiState.ownerToken = 0;
      uiState.activeRunId = '';
      uiState.activeExecId = '';
      uiState.soloAbort = null;
      stopSeatBtn.hidden = true;
      followLatest(streamBox);
      queue.refresh();
      syncSeatLockStates();
    },
    pendingQueue: [],
    async stopOnlyThisSeat() {
      queue.pause();
      const tok = uiState.ownerToken;
      uiState.stopping = true;
      localize(statusBadge, '', ['取消中', 'Cancelling']);
      const exec = uiState.activeExecId;
      if (!exec) return;
      try {
        await cancelProcess({ run_id: uiState.activeRunId, role: spec.role, exec_id: exec });
      } catch {
        if (tok === uiState.ownerToken) notify(['取消未确认，请重试', 'Stop unconfirmed. Retry.'], true);
      }
    }
  };
  window.addEventListener('tongtou:process', evt => {
    const p = /** @type {CustomEvent} */ (evt).detail;
    if (!uiState.busy || !p?.exec_id || uiState.activeExecId !== p.exec_id) return;
    if (p.progress_state === 'cancelling') {
      queue.pause();
      uiState.stopping = true;
      localize(statusBadge, '', ['取消中', 'Cancelling']);
    }
    if (p.progress_state === 'cancelled' && p.reap_confirmed) {
      queue.pause();
      statusBadge.className = 'pane-timer';
      localize(statusBadge, '', ['已取消', 'Cancelled']);
      uiState.releaseBusy(uiState.ownerToken, '', true);
    }
  });
  stopSeatBtn.onclick = () => uiState.stopOnlyThisSeat();

  paneInput.addEventListener('input', () => {
    state.lastInputRole = spec.role;
    paneHistIdx = -1;
    growInput();
  });
  const clearPaneInput = () => {
    paneInput.value = '';
    paneInput.style.height = '30px';
    paneInput.style.overflowY = 'hidden';
    paneHistIdx = -1;
  };

  const queue = installSeatQueue(spec.role, uiState, deps, clearPaneInput);
  const submitPanePrompt = queue.submit;

  paneInput.addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      submitPanePrompt();
      return;
    }
    if (e.key === 'ArrowUp' && !e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
      const before = paneInput.value.slice(0, paneInput.selectionStart);
      if (!before.includes('\n') && state.cmdHistory.length > 0) {
        e.preventDefault();
        if (paneHistIdx === -1) {
          paneDraft = paneInput.value;
          paneHistIdx = state.cmdHistory.length - 1;
        } else if (paneHistIdx > 0) {
          paneHistIdx--;
        }
        paneInput.value = state.cmdHistory[paneHistIdx];
        growInput();
        queue.refresh();
        paneInput.setSelectionRange(paneInput.value.length, paneInput.value.length);
      }
      return;
    }
    if (e.key === 'ArrowDown' && !e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
      const after = paneInput.value.slice(paneInput.selectionEnd);
      if (paneHistIdx !== -1 && !after.includes('\n')) {
        e.preventDefault();
        if (paneHistIdx < state.cmdHistory.length - 1) {
          paneHistIdx++;
          paneInput.value = state.cmdHistory[paneHistIdx];
        } else {
          paneHistIdx = -1;
          paneInput.value = paneDraft;
        }
        growInput();
        queue.refresh();
        paneInput.setSelectionRange(paneInput.value.length, paneInput.value.length);
      }
    }
  });

  copyPaneBtn.onclick = async () => {
    const txt = uiState.lastText;
    if (!txt) return notify(['当前席位暂无内容可复制', 'Nothing to copy yet'], true);
    try {
      await navigator.clipboard.writeText(txt);
      notify(['已复制本席内容', 'Copied pane output']);
    } catch {
      notify(['剪贴板不可用', 'Clipboard unavailable'], true);
    }
  };

  state.paneUI[spec.role] = uiState;
  if (state.paneFonts[spec.role]) applyPaneFont(spec.role, state.paneFonts[spec.role], false);
  syncControls();
  renderPaneEmpty(spec.role);
  return paneEl;
}
