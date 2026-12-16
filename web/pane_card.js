import { api, el, icon, localize, notify, t } from './api.js';
import {
  defaultVariantFor,
  isClearCommandText,
  populateSelect,
  populateVariantsAndEfforts
} from './pane_helpers.js';

export function isClaudeSeatConfig(cfg) {
  if (!cfg) return false;
  const r = (cfg.route || '').toLowerCase();
  if (r === 'cli:claude' || r === 'cli:agy-claude' || r === 'api:anthropic' || r === 'sub:claude') return true;
  const m = (cfg.model || '').toLowerCase();
  return m.startsWith('claude') || m === 'sonnet' || m === 'opus' || m === 'haiku';
}

export function renderPaneCacheChip({ role, state }) {
  const ui = state.paneUI[role];
  if (!ui?.paneCacheChip) return;
  const perSeat = state.lifecycle?.claude_last_active;
  const lastActive = perSeat
    ? (perSeat[role] || 0)
    : (state.lifecycle?.claude_last_active_unix || 0);
  if (!lastActive || !isClaudeSeatConfig(state.seatConfig[role])) {
    ui.paneCacheChip.hidden = true;
    return;
  }
  const ttl = state.lifecycle?.claude_cache_ttl_sec || 300;
  const warnAt = state.lifecycle?.claude_cache_warn_sec || 200;
  const idle = Math.max(0, Math.floor(Date.now() / 1000) - lastActive);
  const rem = Math.max(0, ttl - idle);
  const mm = Math.floor(rem / 60);
  const ss = String(rem % 60).padStart(2, '0');
  ui.paneCacheChip.hidden = false;
  if (idle >= ttl) {
    ui.paneCacheChip.className = 'pane-cache-chip is-expired';
    ui.paneCacheChip.textContent = t('缓存已过期', 'Cache expired');
    ui.paneCacheChip.title = t('Claude 5 分钟 Prompt 缓存已到期，下次发送将重建缓存', 'Claude 5-min prompt cache expired; next turn rebuilds cache');
  } else if (idle >= warnAt) {
    ui.paneCacheChip.className = 'pane-cache-chip is-warn';
    ui.paneCacheChip.textContent = t(`⚠ 缓存 ${mm}:${ss} 后失效`, `⚠ Cache ${mm}:${ss} left`);
    ui.paneCacheChip.title = t('Claude 5 分钟 Prompt 缓存即将到期，继续对话可复用热缓存', 'Claude 5-min prompt cache expiring soon; continue to reuse warm cache');
  } else {
    ui.paneCacheChip.className = 'pane-cache-chip is-fresh';
    ui.paneCacheChip.textContent = t(`缓存剩余 ${mm}:${ss}`, `Cache ${mm}:${ss}`);
    ui.paneCacheChip.title = t('Claude 5 分钟 Prompt 缓存热命中窗口剩余时间', 'Remaining Claude 5-min prompt cache warm window');
  }
}

export function renderPaneQuotaForRole({ role, state }) {
  const ui = state.paneUI[role];
  if (!ui?.paneQuota) return;
  if (ui.paneClearBadge) {
    const lc = state.lifecycle;
    const due = Boolean(
      (role === 'deputy_a' && lc?.deputy_a_clear_due_3x) ||
      (role === 'deputy_b' && lc?.deputy_b_clear_due_3x) ||
      (role === 'blade' && lc?.blade_clear_due_3x)
    );
    ui.paneClearBadge.hidden = !due;
    if (due) {
      ui.paneClearBadge.textContent = t('3× 建议收口清屏', '3× Reset Advised');
      ui.paneClearBadge.title = t('缓存上下文已达基线 3×，建议本步收口或输入 /clear 重置上下文', 'Cached context reached 3× baseline; close step or type /clear to reset');
    }
  }
  renderPaneCacheChip({ role, state });
  const cfg = state.seatConfig[role];
  let lookupRoute = cfg.route;
  if (cfg.route === 'cli:agy' && (cfg.model || '').startsWith('claude')) {
    lookupRoute = state.quotaMap['cli:agy-claude'] ? 'cli:agy-claude' : 'cli:agy';
  }
  const q = state.quotaMap[lookupRoute];
  if (!q) {
    if (role === 'lead' && state.leadCtxPct > 0) {
      ui.paneQuota.className = 'pane-quota-pill' + (state.leadCtxPct >= 55 ? ' is-warn' : '');
      ui.paneQuota.textContent = `│ ctx ${state.leadCtxPct}%`;
      ui.paneQuota.title = t('主写席当前上下文水位（满 60% 自动收口压缩）', 'Lead context watermark (auto-compacts at 60%)');
      return;
    }
    ui.paneQuota.className = 'pane-quota-pill';
    ui.paneQuota.textContent = t('│ ctx 0% │ 席位就绪', '│ ctx 0% │ Ready');
    return;
  }
  const pct = q.used_pct_max || 0;
  const tone = pct >= 85 ? ' is-bad' : (pct >= 60 ? ' is-warn' : ' is-good');
  ui.paneQuota.className = 'pane-quota-pill' + tone;
  const prefix = role === 'lead' ? `│ ctx ${state.leadCtxPct || 0}% │ ` : '│ ';
  ui.paneQuota.textContent = prefix + t(q.badge_zh, q.badge_en);
  ui.paneQuota.title = t(q.detail_zh || q.badge_zh, q.detail_en || q.badge_en);
}

export function ensureStreamContainer(paneUI, role) {
  const box = paneUI[role].stream;
  if (box.querySelector('.pane-empty') || box.querySelector('.lead-welcome') || box.querySelector('.solo-welcome')) {
    box.replaceChildren();
  }
  return box;
}

export function appendContextResetDivider(paneUI, role, afterTurnIdx = 0, opts = {}) {
  const box = paneUI[role]?.stream;
  if (!box || !box.children.length) return;
  if (box.querySelector('.pane-empty') || box.querySelector('.lead-welcome') || box.querySelector('.solo-welcome')) return;
  const idx = Number(afterTurnIdx) || 0;
  const appendOnly = Boolean(opts.appendOnly);
  if (idx > 0 && !appendOnly && box.querySelector(`.context-reset-divider[data-reset-turn-idx="${idx}"]`)) return;
  const divider = el('div', 'context-reset-divider',
    el('span', 'context-reset-label', [
      '── 上下文已重置（以上历史仅作回看，不再发给模型）──',
      '── Context reset (history above is for review only, not sent to model) ──'
    ]));
  if (idx > 0 && !appendOnly) {
    divider.dataset.resetTurnIdx = String(idx);
    const later = Array.from(box.children).find(ch => Number(ch.dataset?.turnIdx || 0) > idx);
    if (later) {
      box.insertBefore(divider, later);
      return;
    }
  }
  if (box.lastElementChild?.classList.contains('context-reset-divider')) return;
  box.append(divider);
  box.scrollTop = box.scrollHeight;
}

export function appendUserBubble(paneUI, role, text, files = [], turnIdx = 0) {
  const box = ensureStreamContainer(paneUI, role);
  const fileRow = files.length
    ? el('div', 'msg-files', ...files.map(f => el('code', 'msg-file-tag', '@' + f)))
    : null;
  const isPeerBus = /^\[[^\]]+→\s*本席\]/.test(text);
  const bubble = el('div', 'msg-user' + (isPeerBus ? ' is-peer-msg' : ''),
    fileRow,
    el('div', 'msg-user-text',
      el('span', 'msg-prompt-chevron', '❯ '),
      text));
  if (turnIdx > 0) bubble.dataset.turnIdx = String(turnIdx);
  box.append(bubble);
  box.scrollTop = box.scrollHeight;
  return { bubble, fileRow };
}

export function createAssistantBlock(paneUI, role, label = '', variant = '', turnIdx = 0) {
  const box = ensureStreamContainer(paneUI, role);
  const reasonWrap = el('div', 'terminal-trace');
  reasonWrap.hidden = true;
  const mdBody = el('div', 'md-body is-streaming');
  const workedFoot = el('div', 'worked-foot');
  workedFoot.hidden = true;

  const metaLabelEl = (variant && label) ? el('span', 'msg-label', label) : null;
  const blkState = { block: null, metaLabelEl, reasonWrap, mdBody, workedFoot, raw: '', reasoning: '' };
  const cls = 'msg-assistant' + (variant ? ' ' + variant : '');
  const metaHeader = metaLabelEl ? el('div', 'msg-meta', metaLabelEl) : null;
  const block = el('article', cls, metaHeader, reasonWrap, mdBody, workedFoot);
  if (turnIdx > 0) block.dataset.turnIdx = String(turnIdx);
  blkState.block = block;
  box.append(block);
  box.scrollTop = box.scrollHeight;
  return blkState;
}

export function renderVoteStrip(paneUI, sha16, votes = [], opts = {}) {
  if (!sha16 && !votes.length) return;
  const existing = paneUI.lead.stream.querySelector('.vote-strip-latest');
  if (existing) existing.remove();
  const evasions = Array.isArray(opts.evasions) ? opts.evasions : [];
  const allAccept = votes.length > 0 && votes.every(v => v.verdict === 'ACCEPT' && v.blockers === 0);
  const isConfirmedPass = opts.converged === true && opts.persisted !== false && evasions.length === 0 && allAccept;
  const srvLabel = typeof opts.verdictLabel === 'string' ? opts.verdictLabel.trim() : '';
  let titleText = srvLabel || ['表决统计中 · 等待服务端确认', 'Tallying Votes · Awaiting Server Confirmation'];
  if (isConfirmedPass) {
    titleText = srvLabel
      ? `${srvLabel} (${votes.length}/${votes.length} ACCEPT · blockers=0)`
      : [`全席签批通过 (${votes.length}/${votes.length} ACCEPT · blockers=0)`, `All Seats Signed Off (${votes.length}/${votes.length} ACCEPT · blockers=0)`];
  } else if (opts.persisted === false) {
    titleText = srvLabel
      ? [`${srvLabel} · 落盘失败`, `${srvLabel} · Persistence Failed`]
      : ['未收敛 · 落盘失败', 'Unconverged · Persistence Failed'];
  } else if (evasions.length > 0) {
    titleText = srvLabel
      ? [`${srvLabel} · 命中回避词 (${evasions.join(', ')})`, `${srvLabel} · Evasion phrase (${evasions.join(', ')})`]
      : [`未收敛 · 命中回避词 (${evasions.join(', ')})`, `Unconverged · Evasion phrase (${evasions.join(', ')})`];
  } else if (opts.converged === false) {
    titleText = srvLabel || ['未收敛 · 待续商', 'Unconverged · Pending Re-Negotiation'];
  }
  const strip = el('div', 'seal-receipt vote-strip-latest ' + (isConfirmedPass ? 'is-ok' : 'is-warn'),
    el('div', 'row spread wrap',
      el('div', 'row-sm', icon('shield'), el('strong', '', titleText)),
      sha16 ? el('code', 'badge-pill ' + (isConfirmedPass ? 'good' : 'warn'), `sha256_16: ${sha16}`) : null),
    el('div', 'row wrap', ...votes.map(v =>
      el('span', 'status-pill ' + (v.verdict === 'ACCEPT' && v.blockers === 0 ? 'is-ready' : 'is-bad'),
        el('span', 'dot'),
        `${v.role}: ${v.verdict} (blockers=${v.blockers})`)))) ;
  paneUI.lead.stream.append(strip);
  paneUI.lead.stream.scrollTop = paneUI.lead.stream.scrollHeight;
}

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
    seatPayloadForRoles,
    renderPaneEmpty,
    getStreamRunner
  } = deps;

  const routeSel = el('select', 'pane-select');
  const modelSel = el('select', 'pane-model-select');
  const effortSel = el('select', 'pane-effort-select');
  const setupBtn = el('button', 'btn-setup-key', icon('key'), el('span', '', ['安装/配Key', 'Setup']));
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

  const paneStatusDot = el('span', 'pane-status-dot', '●');
  const paneQuota = el('span', 'pane-quota-pill');
  const paneClearBadge = el('span', 'pane-clear-badge');
  paneClearBadge.hidden = true;
  const paneCacheChip = el('span', 'pane-cache-chip');
  paneCacheChip.hidden = true;
  const paneModeTag = el('span', 'pane-mode-tag');
  const paneStatusLine = el('div', 'pane-status-line',
    el('div', 'pane-status-left', paneStatusDot, paneQuota, paneClearBadge, paneCacheChip),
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

  const head = el('div', 'pane-head',
    el('div', 'pane-head-left',
      el('span', 'role-dot role-' + spec.accent),
      localize(el('span', 'pane-role', spec.short), 'title', spec.title),
      routeSel,
      modelSel,
      effortSel,
      setupBtn),
    el('div', 'pane-head-right', fontBadge, statusBadge, stopSeatBtn, copyPaneBtn, zoomBtn));

  const paneEl = el('section', 'pane pane-' + spec.accent, head, streamBox, paneFoot);
  paneEl.dataset.role = spec.role;
  paneEl.addEventListener('mouseenter', () => setFocusedPane(spec.role, false));
  paneEl.addEventListener('mousedown', () => setFocusedPane(spec.role, false));
  paneEl.addEventListener('focusin', e => setFocusedPane(spec.role, e.target === paneInput));

  const updatePaneModeTag = () => {
    const cur = state.seatConfig[spec.role];
    const m = ctx.models.find(x => x.route === cur.route);
    const v = (m?.variants || []).find(x => x.id === cur.model);
    const modelLabel = v?.label || cur.model || m?.label || cur.route;
    const modeLabel = cur.effort ? `${modelLabel} · ${cur.effort}` : modelLabel;
    paneModeTag.textContent = modeLabel;
    paneModeTag.title = modeLabel;
  };

  const syncControls = () => {
    const cur = state.seatConfig[spec.role];
    populateSelect(ctx.models, routeSel, cur.route, spec.role);
    const synced = populateVariantsAndEfforts(ctx.models, modelSel, effortSel, cur.route, cur.model, cur.effort);
    cur.model = synced.model;
    cur.effort = synced.effort;
    const m = ctx.models.find(x => x.route === cur.route);
    setupBtn.hidden = !m || m.ready;
    setupBtn.onclick = () => ctx.drawer.open('models', m?.name || '');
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
    if (state.activeMasterRun || state.masterStreaming || uiState.busy) return;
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
    el: paneEl, routeSel, modelSel, effortSel, setupBtn, fontBadge, statusBadge, stopSeatBtn,
    copyPaneBtn, zoomBtn, stream: streamBox, paneFoot, paneQuota, paneClearBadge, paneCacheChip,
    paneInput, paneSendBtn, fileBtn, attachRow, growInput,
    lastText: '', syncControls,
    busy: false, ownerToken: 0, activeRunId: '', activeExecId: '', lastCompletedRunId: '', soloAbort: null,
    claimBusy(token, runId = '', abortCtrl = null, execId = '') {
      uiState.ownerToken = token;
      uiState.busy = true;
      uiState.activeRunId = runId;
      uiState.activeExecId = execId;
      uiState.soloAbort = abortCtrl || null;
      stopSeatBtn.hidden = false;
      paneSendBtn.classList.add('is-stop');
      paneSendBtn.replaceChildren(icon('stop'));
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
      }
    },
    releaseBusy(token, completedRunId = '') {
      if (token && uiState.ownerToken !== token) return;
      if (completedRunId) uiState.lastCompletedRunId = completedRunId;
      uiState.busy = false;
      uiState.ownerToken = 0;
      uiState.activeRunId = '';
      uiState.activeExecId = '';
      uiState.soloAbort = null;
      stopSeatBtn.hidden = true;
      paneSendBtn.classList.remove('is-stop');
      paneSendBtn.replaceChildren(icon('send'));
      syncSeatLockStates();
      uiState.drainPendingQueue();
    },
    pendingQueue: [],
    drainPendingQueue() {
      if (uiState.busy || !uiState.pendingQueue.length || (state.activeMasterRun && state.activeMasterRun.roles?.includes(spec.role))) return;
      setTimeout(() => {
        if (uiState.busy || !uiState.pendingQueue.length || (state.activeMasterRun && state.activeMasterRun.roles?.includes(spec.role))) return;
        const head = uiState.pendingQueue[0];
        if (head.threadId !== state.currentThreadId || head.originWs !== (ctx.workspace?.path || '')) {
          uiState.pendingQueue.shift();
          uiState.drainPendingQueue();
          return;
        }
        submitPanePrompt(head);
      }, 0);
    },
    async stopOnlyThisSeat() {
      uiState.pendingQueue.length = 0;
      const tok = uiState.ownerToken;
      const rid = uiState.activeRunId;
      const eid = uiState.activeExecId;
      const ab = uiState.soloAbort;
      if (ab) {
        uiState.soloAbort = null;
        ab.abort();
        if (rid || eid) {
          api('/stream/stop', { run_id: rid, role: spec.role, exec_id: eid }).catch(() => {});
        }
        uiState.releaseBusy(tok);
        return;
      }
      if (!rid && !eid) return;
      try {
        const res = await api('/stream/stop', { run_id: rid, role: spec.role, exec_id: eid });
        if (res?.stopped) {
          uiState.releaseBusy(tok);
        }
      } catch (err) {
        notify(err.translations || err.message || ['停止请求未确认，请重试', 'Stop request failed; retry'], true);
      }
    }
  };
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

  const submitPanePrompt = async (queued = null) => {
    const runner = getStreamRunner();
    const txt = queued ? queued.txt : paneInput.value.trim();
    if (!txt) {
      if (!queued) paneInput.focus();
      return;
    }
    if (state.workspaceSwitching || state.closingStep) {
      if (!queued) notify(state.closingStep
        ? ['正在收口清屏并保存本步交接单，请稍候再发送…', 'Closing step and resetting contexts, please wait…']
        : ['正在同步当前会话的项目工作区目录，请稍候…', 'Syncing session project directory, please wait…'], true);
      return;
    }
    if (!queued && isClearCommandText(txt)) {
      if (uiState.busy) await uiState.stopOnlyThisSeat();
      clearPaneInput();
      await runner.tryHandleLocalCommand(txt, spec.role);
      return;
    }
    const masterLocked = Boolean(state.activeMasterRun && state.activeMasterRun.roles?.includes(spec.role));
    if (uiState.busy || masterLocked) {
      if (queued) return;
      const qFiles = [...(state.paneAttachments[spec.role] || [])];
      state.paneAttachments[spec.role] = [];
      filePicker.renderPaneAttachChips(spec.role);
      clearPaneInput();
      uiState.pendingQueue.push({ txt, files: qFiles, originWs: ctx.workspace?.path || '', threadId: state.currentThreadId });
      notify([`已排队（${uiState.pendingQueue.length} 条），本轮结束后自动发送`, `Queued (${uiState.pendingQueue.length}); will send automatically when ready`], false);
      return;
    }
    if (!queued && await runner.tryHandleLocalCommand(txt, spec.role)) {
      clearPaneInput();
      return;
    }
    const seatCfg = state.seatConfig[spec.role];
    const m = ctx.models.find(x => x.route === seatCfg.route);
    if (m && !m.ready) {
      if (queued) uiState.pendingQueue.shift();
      notify([`${m.label} 尚未安装或配置密钥（输入草稿已为你保留）`, `${m.label} needs setup (your draft is preserved)`], true);
      ctx.drawer.open('models', m.name);
      return;
    }
    const originWs = queued ? queued.originWs : (ctx.workspace?.path || '');
    const filesForTurn = queued ? [...(queued.files || [])] : [...(state.paneAttachments[spec.role] || [])];
    if (queued) {
      uiState.pendingQueue.shift();
    } else {
      state.paneAttachments[spec.role] = [];
      filePicker.renderPaneAttachChips(spec.role);
      clearPaneInput();
    }
    runner.startStream(txt, seatPayloadForRoles([spec.role]), 'blind', {
      fromPane: true,
      files: filesForTurn,
      restoreOnEarlyFail: () => {
        if (!paneInput.value) {
          paneInput.value = txt;
          growInput();
        }
        if (filesForTurn.length && !state.paneAttachments[spec.role].length && (ctx.workspace?.path || '') === originWs) {
          state.paneAttachments[spec.role] = filesForTurn;
          filePicker.renderPaneAttachChips(spec.role);
        }
      }
    });
  };

  paneSendBtn.onclick = () => {
    if (uiState.busy) uiState.stopOnlyThisSeat();
    else submitPanePrompt();
  };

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
