import { installOnboarding } from './onboarding.js';
import { resetSeatStatus, syncSeatDots } from './seat_status.js';
import { openPairedTab } from './auth.js';
import { api, el, icon, initialLaunchMode, localize, notify, t } from './api.js';
import { createLifecycleController } from './lifecycle.js';
import { createLineupController } from './lineup.js';
import { buildSeatPane, renderPaneCacheChip, renderPaneQuotaForRole } from './pane_card.js';
import {
  canSubmitModel,
  computeClientGrade,
  createFilePickerController,
  defaultVariantFor,
  evaluateClientHeterogeneity,
  gradeMeta,
  loadCmdHistory,
  loadPaneFonts,
  pickDefaults,
  savePaneFonts
} from './pane_helpers.js';
import { createStreamRunner } from './stream_runner.js';
import { renderPaneWelcome, SEAT_SPECS } from './welcome.js';

export function createWorkbench(ctx) {
  const toolbarEl = document.getElementById('toolbar');
  const rootEl = document.getElementById('workbench');

  const state = {
    mode: 'trio',
    zoomedRole: '',
    focusedRole: 'lead',
    lastInputRole: 'lead',
    splitRatio: 52,
    permission: 'read_only',
    pureCollab: false,
    currentThreadId: '',
    currentThreadObj: null,
    currentEnvelopes: [],
    lastRunId: '',
    masterStreaming: false,
    masterAbortCtrl: null,
    activeMasterRun: null,
    masterRunSeq: 0,
    workspaceSwitching: false,
    closingStep: false,
    knownTurnCount: 0,
    seatConfig: pickDefaults(ctx.models),
    quotaMap: {},
    lifecycle: null,
    leadCtxPct: 0,
    threadGeneration: 0,
    execTokenSeq: 0,
    sealedPacksByRun: new Map(),
    cmdHistory: loadCmdHistory(),
    paneFonts: loadPaneFonts(),
    paneUI: {},
    paneAttachments: { lead: [], deputy_a: [], deputy_b: [], blade: [] }
  };

  let swapping = false;
  let streamRunner = null;
  let lifecycle = null;
  const filePicker = createFilePickerController({ ctx, rootEl, state });

  function anySeatBusy() {
    return swapping || Boolean(state.activeMasterRun) || state.masterStreaming || Boolean(state.closingStep) || Boolean(lifecycle?.isClosingStep?.()) || SEAT_SPECS.some(s => Boolean(state.paneUI[s.role]?.busy || state.paneUI[s.role]?.queue?.active()));
  }

  function ensureThreadId() {
    if (!state.currentThreadId) {
      const rnd = Math.random().toString(36).replace(/[^a-z0-9]/g, '').slice(0, 8);
      state.currentThreadId = 'th-' + rnd + Date.now().toString(36).slice(-5);
      setPureCollab(state.pureCollab);
    }
    return state.currentThreadId;
  }

  function activeRoles() {
    if (state.mode === 'solo') return ['lead'];
    if (state.mode === 'dual') return ['lead', 'deputy_a'];
    if (state.mode === 'quad') return ['lead', 'deputy_a', 'deputy_b', 'blade'];
    return ['lead', 'deputy_a', 'deputy_b'];
  }

  function seatPayloadForRoles(roles) {
    return roles.map(role => ({
      role,
      route: state.seatConfig[role].route,
      model: state.seatConfig[role].model || '',
      effort: state.seatConfig[role].effort || ''
    }));
  }

  function activeSeatPayload() {
    return seatPayloadForRoles(activeRoles());
  }

  function syncBusToCtx() {
    ctx.envelopes = state.currentEnvelopes;
  }

  function markWorkspaceUnavailable(badPath) {
    state.worktreeRestoreFailed = badPath || ctx.workspace?.path_id || 'unavailable';
    if (state.permission === 'workspace') {
      state.permission = 'read_only';
      syncPermBtn();
    }
    syncSeatLockStates();
  }

  function getLockedWorktree() {
    return state.worktreeRestoreFailed || (ctx.workspace?.unavailable ? (ctx.workspace?.path_id || 'unavailable') : '');
  }

  function onWorkspaceChanged(prevPath, nextPath, explicitRebind = false) {
    if (explicitRebind && Boolean(nextPath) && !ctx.workspace?.unavailable) {
      state.worktreeRestoreFailed = '';
    }
    if (prevPath !== nextPath) {
      Object.values(state.paneUI).forEach(ui => ui.queue?.pause());
      filePicker.clearAllPaneAttachments();
      if ((!nextPath || ctx.workspace?.unavailable) && state.permission === 'workspace') {
        state.permission = 'read_only';
        syncPermBtn();
      }
    }
    syncSeatLockStates();
  }

  // --- Slim Top Toolbar (Zero Clutter) ---
  const railExpandBtn = el('button', 'tool-btn rail-expand-btn', icon('panelLeft'), el('span', '', ['侧栏', 'Sidebar']));
  railExpandBtn.type = 'button';
  localize(railExpandBtn, 'title', ['展开左侧边栏 (⌘B)', 'Expand left sidebar (⌘B)']);
  railExpandBtn.onclick = () => document.getElementById('shell').classList.toggle('rail-collapsed');

  const projTopText = el('span', 'proj-top-name');
  const projDirtyBadge = el('span', 'ws-dirty');
  projDirtyBadge.hidden = true;
  const btnProjTop = el('button', 'tool-btn proj-top-btn', icon('folder'), projTopText, projDirtyBadge);
  btnProjTop.type = 'button';
  localize(btnProjTop, 'title', ['点击切换本窗项目目录、查看实时 Git Diff 或一键撤销单文件修改', 'Switch workspace folder, inspect live Git diff, or discard file edits']);
  btnProjTop.onclick = () => ctx.drawer.open('workspace');

  function syncProjectTitle() {
    const wsName = ctx.workspace?.name || ctx.workspace?.path_id || '';
    const customName = (ctx.windowTitle || '').trim();
    const displayLabel = customName ? (wsName ? `${customName} (${wsName})` : customName) : wsName;
    projTopText.textContent = displayLabel || t('未绑项目', 'No Folder');
    const dirtyCount = ctx.workspace?.is_git ? (ctx.workspace.files?.length || 0) : 0;
    projDirtyBadge.hidden = dirtyCount === 0;
    projDirtyBadge.textContent = dirtyCount > 0 ? String(dirtyCount) : '';
    const modeTag = state.mode === 'solo' ? t('单屏', 'Solo') : (state.mode === 'dual' ? t('双席 1+1', '2-Seat') : (state.mode === 'quad' ? t('四席', '4-Pane') : t('三席', '3-Pane')));
    const runPrefix = anySeatBusy() ? t('● 运行中 · ', '● Running · ') : '';
    const projPart = displayLabel ? `${displayLabel} · ${modeTag}` : modeTag;
    document.title = `${runPrefix}${projPart} — Tongtou Matrix`;
  }

  const lampDot = el('span', 'lamp-dot');
  const lampText = el('span', 'lamp-text');
  const lampPill = el('div', 'lamp-pill', lampDot, lampText);

  const btnSolo = el('button', 'seg-btn', icon('solo'), el('span', '', ['单屏', 'Solo']));
  btnSolo.type = 'button';
  const btnDual = el('button', 'seg-btn', icon('columns'), el('span', '', ['双席 1+1', '2-Seat']));
  btnDual.type = 'button';
  const btnTrio = el('button', 'seg-btn', icon('columns'), el('span', '', ['一窗三屏', '3-Pane Trio']));
  btnTrio.type = 'button';
  const btnBlade = el('button', 'seg-btn blade-toggle', icon('layers'), el('span', '', ['+1 扩展屏', '+1 Extension']));
  btnBlade.type = 'button';

  const btnNewWin = el('button', 'tool-btn new-win-btn', icon('external'), el('span', '', ['新开窗', 'New Tab']), el('kbd', 'kbd-inline', 'control+T'));
  btnNewWin.type = 'button';
  btnNewWin.onclick = () => openPairedTab(state.mode).catch(err => notify(err.message, true));
  localize(btnNewWin, 'title', [
    '在浏览器新标签页打开独立并行窗口（继承当前单屏/三屏模式，快捷键 Control+T / ⌃T）',
    'Open an independent parallel workbench tab (inherits Solo/Trio mode, Control+T / ⌃T)'
  ]);
  window.addEventListener('keydown', e => {
    if (e.ctrlKey && !e.metaKey && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 't') {
      e.preventDefault();
      btnNewWin.click();
    }
  });

  const permBtn = el('button', 'tool-btn', icon('zap'), el('span', '', ['可写', 'Writable']));
  permBtn.type = 'button';
  const chatNotice = [
    '当前主写席为纯对话模式（只读规划/综合，写盘由本地 CLI 席位或编辑器执行）',
    'The lead can plan and synthesize only. Use a local CLI seat or editor to write files.'
  ];
  const permissionTip = [
    '切换工作区读写权限：可写模式下单席可改文件（多席同目录并发自动锁单写手，协审席始终只读）；只读模式下 AGY/Grok Build/Codex/Claude 均启用 CLI 级只读与工具锁（无沙箱锁的 Gemini/Qwen/Kimi CLI 在只读模式下拒绝运行，可改选其 API 通道或切可写模式）',
    'Toggle workspace write access: Writable enables single-writer file edits; Read-Only enforces CLI-level tool/sandbox locks on AGY/Grok Build/Codex/Claude (unverified Gemini/Qwen/Kimi CLIs are blocked in Read-Only mode)'
  ];
  function syncPermBtn() {
    const isWrite = state.permission === 'workspace';
    const chatOnly = isWrite && /^(api|sub|local):/.test(state.seatConfig.lead.route);
    localize(permBtn, 'title', chatOnly ? chatNotice : permissionTip);
    permBtn.classList.toggle('is-warn', isWrite);
    permBtn.replaceChildren(
      icon(isWrite ? 'zap' : 'lock'),
      el('span', '', chatOnly ? ['可写 · 主写席仅对话', 'Writable · Chat-only lead'] : isWrite ? ['可写', 'Writable'] : ['只读', 'Read-Only'])
    );
    return chatOnly;
  }
  permBtn.onclick = () => {
    if (state.permission === 'read_only' && !ctx.workspace?.path_id) {
      notify(['请先点击左上角绑定一个项目目录后再开启可写模式', 'Bind a workspace project folder first to enable write mode'], true);
      ctx.drawer.open('workspace');
      return;
    }
    state.permission = state.permission === 'read_only' ? 'workspace' : 'read_only';
    if (syncPermBtn()) notify(chatNotice);
  };
  syncPermBtn();

  // Keep the opt-in scoped to this page and thread, including its first draft.
  const pureThreads = new Set();
  const pureBtn = el('button', 'tool-btn', icon('sparkles'), el('span', '', ['纯净协作', 'Pure Collab']));
  pureBtn.id = 'pure-collab';
  pureBtn.type = 'button';
  localize(pureBtn, 'aria-label', ['纯净协作模式', 'Pure Collaboration Mode']);
  localize(pureBtn, 'title', [
    '仅对本会话接下来发送的 CLI 请求生效。支持时限制本地人设来源，否则仅添加中性提示。不会修改本地配置。',
    'Applies to new CLI requests in this thread. Limits local persona sources where supported, otherwise adds a neutral prompt only. Local settings stay unchanged.'
  ]);
  function setPureCollab(enabled = pureThreads.has(state.currentThreadId)) {
    state.pureCollab = enabled;
    if (enabled && state.currentThreadId) pureThreads.add(state.currentThreadId);
    else pureThreads.delete(state.currentThreadId);
    pureBtn.setAttribute('aria-pressed', String(enabled));
    pureBtn.classList.toggle('is-accent', enabled);
  }
  pureBtn.onclick = () => setPureCollab(!state.pureCollab);
  setPureCollab();

  const btnSeal = el('button', 'tool-btn', icon('shield'), el('span', '', ['封存证明', 'Seal Proof']));
  btnSeal.type = 'button';
  btnSeal.hidden = true;
  localize(btnSeal, 'title', ['加盖本机 Ed25519 防篡改数字封条（改 1 个字节即验真失败）', 'Stamp local Ed25519 tamper-evident seal']);

  const btnExport = el('button', 'tool-btn', icon('download'), el('span', '', ['导出 .md', 'Export .md']));
  btnExport.type = 'button';
  btnExport.hidden = true;
  localize(btnExport, 'title', ['导出完整多席对话、盲审记录与定盘结论 Markdown', 'Export full session as Markdown']);

  const btnCmdK = el('button', 'tool-btn cmdk-btn', icon('search'), el('kbd', 'kbd-inline', '⌘K'));
  btnCmdK.type = 'button';
  localize(btnCmdK, 'title', ['全局命令面板 (⌘K)', 'Command Palette (⌘K)']);
  btnCmdK.onclick = () => ctx.openPalette?.();

  const btnHelp = el('button', 'tool-btn', icon('help'));
  btnHelp.type = 'button';
  localize(btnHelp, 'title', ['快速指南、离线演示与快捷键 (⌘/)', 'Quick Guide, Offline Demo & Shortcuts (⌘/)']);
  btnHelp.onclick = () => ctx.drawer.open('guide');

  lifecycle = createLifecycleController({
    getThreadId: () => state.currentThreadId,
    setThreadId: id => { state.currentThreadId = id; setPureCollab(state.pureCollab); },
    getGeneration: () => state.threadGeneration,
    getWorktree: () => ctx.workspace?.path_id || '',
    isStreaming: () => anySeatBusy() || Boolean(state.workspaceSwitching || state.worktreeRestoreFailed),
    getInputText: () => {
      const target = activeRoles().includes(state.lastInputRole) ? state.lastInputRole : 'lead';
      return state.paneUI[target]?.paneInput?.value || state.paneUI.lead?.paneInput?.value || '';
    },
    getLeadSeat: () => state.seatConfig.lead,
    getPureCollab: () => state.pureCollab,
    onRunStep: stepPrompt => streamRunner.startStream(stepPrompt, seatPayloadForRoles(['lead']), 'blind', { fromPane: true }),
    onRefreshThreads: id => ctx.refreshThreads(id),
    onLifecycleChange: lc => {
      state.lifecycle = lc || null;
      if (lc && typeof lc.lead_pct === 'number') state.leadCtxPct = lc.lead_pct;
      for (const spec of SEAT_SPECS) renderPaneQuotaForRole({ role: spec.role, state });
    },
    onClosingChange: v => {
      state.closingStep = Boolean(v);
      syncSeatLockStates();
    },
    onStepClosed: async (lc, resetRoles, resetTurnIdx, meta = {}) => {
      const roles = resetRoles?.length ? resetRoles : ['deputy_a', 'deputy_b', 'blade'];
      const rIdx = typeof resetTurnIdx === 'number' ? resetTurnIdx : lc?.last_reset_turn_idx;
      await streamRunner.syncAfterStepClosed(meta.threadId || state.currentThreadId, meta.gen ?? state.threadGeneration, roles, rIdx, meta.thread || null);
      refreshQuotas();
    }
  });

  const lineup = createLineupController(ctx, {
    getSeatConfig: () => state.seatConfig,
    getActiveRoles: () => activeRoles(),
    getPermission: () => state.permission,
    getGeneration: () => state.threadGeneration,
    hasContext: () => Boolean(state.knownTurnCount || state.lifecycle?.steps?.length || state.lifecycle?.compacted_brief),
    setSwapping: value => { swapping = value; syncSeatLockStates(); },
    onSeatChanged: role => {
      resetSeatStatus(state.paneUI[role]);
      syncSeatDots(state, activeRoles());
    },
    onLeadSwap: res => {
      if (res.lifecycle) {
        if (state.currentThreadObj) state.currentThreadObj.lifecycle = res.lifecycle;
        lifecycle.update(res.lifecycle);
      }
      refreshQuotas();
      const chatOnly = syncPermBtn();
      if (res.warning_zh || res.permission_notice) return [res.warning_zh || res.permission_notice, res.warning_en || chatNotice[1]];
      if (chatOnly) return chatNotice;
    },
    applyPreset: async (seats, announce) => {
      if (anySeatBusy()) return false;
      const hasHistory = Boolean(state.currentThreadId && state.currentThreadObj?.turns?.length);
      const visibleRoles = new Set(activeRoles());
      for (const st of seats) {
        if (!visibleRoles.has(st.role) || !state.seatConfig[st.role]) continue;
        const prevCfg = { ...state.seatConfig[st.role] };
        const nextCfg = { route: st.route, model: st.model || '', effort: st.effort || '' };
        state.seatConfig[st.role] = nextCfg;
        state.paneUI[st.role]?.syncControls();
        if (prevCfg.route !== nextCfg.route || prevCfg.model !== nextCfg.model) {
          const ok = await lineup.handleSwap({
            announce: (msg, warn) => { if (st.role === 'lead' || warn) announce(msg, warn); },
            role: st.role, prevCfg, nextCfg: state.seatConfig[st.role],
            threadId: state.currentThreadId, hasHistory, isBusy: false,
            permission: state.permission, activeSeats: activeSeatPayload(),
            onRevert: old => { state.seatConfig[st.role] = old; state.paneUI[st.role]?.syncControls(); updateLamp(); },
            onEnvelope: env => { state.currentEnvelopes.push(env); syncBusToCtx(); }
          });
          if (!ok) return false;
        }
      }
      lineup.syncButtonLabel();
      updateLamp();
      if (!state.currentThreadId && state.paneUI.lead?.stream.querySelector('.lead-welcome')) renderPaneEmpty('lead');
      return true;
    }
  });

  function syncSeatLockStates() {
    const closing = swapping || Boolean(state.closingStep) || Boolean(lifecycle?.isClosingStep?.());
    const anyBusy = anySeatBusy() || state.workspaceSwitching;
    const masterBusy = Boolean(state.activeMasterRun) || state.masterStreaming || closing;
    permBtn.disabled = swapping;
    lineup.setLocked(anyBusy);
    btnSolo.disabled = anyBusy;
    btnDual.disabled = anyBusy;
    btnTrio.disabled = anyBusy;
    btnBlade.disabled = anyBusy;
    for (const spec of SEAT_SPECS) {
      const ui = state.paneUI[spec.role];
      if (!ui) continue;
      const lockPane = masterBusy || state.workspaceSwitching || ui.busy || ui.queue?.active();
      ui.paneInput.disabled = swapping;
      ui.routeSel.disabled = lockPane;
      ui.modelSel.disabled = lockPane;
      ui.effortSel.disabled = lockPane;
      if (ui.modelPill) ui.modelPill.disabled = lockPane;
      if (lockPane && ui.modelPop) ui.modelPop.hidden = true;
      ui.paneSendBtn.disabled = Boolean(state.workspaceSwitching || state.worktreeRestoreFailed || closing || state.vendorConflict);
      if (state.vendorConflict) {
        localize(ui.paneSendBtn, 'title', [state.vendorConflict.reasonZH, state.vendorConflict.reasonEN]);
      } else {
        localize(ui.paneSendBtn, 'title', [`发送给 ${spec.short[0]} (Enter)`, `Send to ${spec.short[1]} (Enter)`]);
      }
      ui.queue?.refresh();
    }
    syncSeatDots(state, activeRoles());
    lifecycle.decomposeBtn.disabled = Boolean(state.workspaceSwitching || state.worktreeRestoreFailed || closing || state.vendorConflict);
    syncProjectTitle();
  }

  toolbarEl.replaceChildren(
    el('div', 'toolbar-left',
      railExpandBtn,
      btnProjTop,
      el('div', 'mode-seg', btnSolo, btnDual, btnTrio),
      btnBlade,
      btnNewWin,
      lineup.button,
      lampPill),
    el('div', 'toolbar-right', pureBtn, permBtn, btnSeal, btnExport, btnCmdK, btnHelp)
  );

  function updateLamp(gradeOverride = '') {
    syncPermBtn();
    const allActive = activeRoles().map(role => ({ role, route: state.seatConfig[role].route, model: state.seatConfig[role].model }));
    const het = evaluateClientHeterogeneity(allActive, ctx.models);
    state.vendorConflict = allActive.length > 1 && !het.allowed ? het : null;
    for (const spec of SEAT_SPECS) {
      const ui = state.paneUI[spec.role];
      if (!ui?.el) continue;
      const isConflict = Boolean(state.vendorConflict && het.conflictingRoles.has(spec.role));
      ui.el.classList.toggle('is-vendor-conflict', isConflict);
    }
    const g = gradeOverride || computeClientGrade(allActive, ctx.models);
    const incomplete = allActive.some(s => !canSubmitModel(ctx.models.find(m => m.route === s.route)));
    const info = incomplete ? { cls:'is-warn', text:['席位待配置', 'Setup needed'], tip:['请打开模型与密钥', 'Open Models & Keys'] }
      : gradeMeta(g, allActive, ctx.models);
    lampPill.className = 'lamp-pill ' + info.cls;
    lampText.replaceChildren(el('span', '', info.text));
    if (info.tip) localize(lampPill, 'title', info.tip);
    syncSeatLockStates();
  }

  // --- Full-Height Stage & Draggable Splitter ---
  const stage = el('div', 'stage');
  const splitter = el('div', 'stage-splitter');
  localize(splitter, 'title', ['拖拽调整左右分屏宽度（双击复位）', 'Drag to resize split (double-click to reset)']);

  function syncGridColumns() {
    if (state.zoomedRole || state.mode === 'solo') {
      stage.style.removeProperty('--left-fr');
      stage.style.removeProperty('--right-fr');
      splitter.hidden = true;
      return;
    }
    splitter.hidden = false;
    stage.style.setProperty('--left-fr', `${state.splitRatio}fr`);
    stage.style.setProperty('--right-fr', `${100 - state.splitRatio}fr`);
    splitter.style.left = `calc(${state.splitRatio}% - 3px)`;
  }

  splitter.ondblclick = () => { state.splitRatio = 52; syncGridColumns(); };
  splitter.onmousedown = e => {
    e.preventDefault();
    splitter.classList.add('is-dragging');
    const onMove = ev => {
      const rect = stage.getBoundingClientRect();
      if (rect.width < 400) return;
      const pct = ((ev.clientX - rect.left) / rect.width) * 100;
      state.splitRatio = Math.max(34, Math.min(68, Math.round(pct)));
      syncGridColumns();
    };
    const onUp = () => {
      splitter.classList.remove('is-dragging');
      window.removeEventListener('mousemove', onMove);
      window.removeEventListener('mouseup', onUp);
    };
    window.addEventListener('mousemove', onMove);
    window.addEventListener('mouseup', onUp);
  };

  function toggleZoom(role) {
    state.zoomedRole = state.zoomedRole === role ? '' : role;
    stage.dataset.zoom = state.zoomedRole ? 'single' : '';
    for (const spec of SEAT_SPECS) {
      const ui = state.paneUI[spec.role];
      const inMode = activeRoles().includes(spec.role);
      ui.el.hidden = state.zoomedRole ? spec.role !== state.zoomedRole : !inMode;
      ui.zoomBtn.replaceChildren(icon(state.zoomedRole === spec.role ? 'minimize' : 'maximize'));
    }
    syncGridColumns();
  }

  function setFocusedPane(role, isInputFocus = false) {
    state.focusedRole = role;
    if (isInputFocus) state.lastInputRole = role;
    for (const spec of SEAT_SPECS) {
      state.paneUI[spec.role]?.el.classList.toggle('is-focused-pane', spec.role === role);
    }
  }

  function applyPaneFont(role, px, announce = false) {
    const ui = state.paneUI[role];
    if (!ui) return;
    const clamped = Math.max(11, Math.min(28, Number(px) || 13.5));
    state.paneFonts[role] = clamped;
    ui.el.style.setProperty('--pane-font', clamped + 'px');
    if (role === 'lead') rootEl.style.setProperty('--lead-font', clamped + 'px');
    ui.fontBadge.textContent = clamped === 13.5 ? '' : `${Math.round(clamped)}px`;
    ui.fontBadge.hidden = clamped === 13.5;
    savePaneFonts(state.paneFonts);
    if (announce) {
      const spec = SEAT_SPECS.find(s => s.role === role);
      notify([`${spec.short[0]} 字体：${clamped}px（⌘0 复位）`, `${spec.short[1]} font: ${clamped}px (⌘0 reset)`]);
    }
  }

  window.addEventListener('keydown', e => {
    if (e.key === 'Escape' && state.zoomedRole && document.getElementById('drawer').hidden && !ctx.isPaletteOpen?.()) {
      toggleZoom('');
      return;
    }
    if ((e.metaKey || e.ctrlKey) && !e.altKey) {
      const targetRoleForZoom = activeRoles().includes(state.focusedRole) ? state.focusedRole : 'lead';
      const cur = Number(state.paneFonts[targetRoleForZoom]) || 13.5;
      if (e.key === '=' || e.key === '+') {
        e.preventDefault();
        applyPaneFont(targetRoleForZoom, Math.round(cur) + 1, true);
      } else if (e.key === '-' || e.key === '_') {
        e.preventDefault();
        applyPaneFont(targetRoleForZoom, Math.round(cur) - 1, true);
      } else if (e.key === '0') {
        e.preventDefault();
        applyPaneFont(targetRoleForZoom, 13.5, true);
      }
    }
  });

  function focusLeadInput() {
    const ui = state.paneUI.lead;
    if (!ui?.paneInput) return;
    state.lastInputRole = 'lead';
    ui.paneInput.focus();
  }

  function fillLeadInput(text) {
    const ui = state.paneUI.lead;
    if (!ui?.paneInput) return false;
    state.lastInputRole = 'lead';
    ui.paneInput.value = text;
    ui.paneInput.dispatchEvent(new Event('input', { bubbles: true }));
    ui.paneInput.focus();
    return true;
  }

  function renderPaneEmpty(role) {
    renderPaneWelcome({
      role,
      mode: state.mode,
      lineup,
      paneUI: state.paneUI,
      focusLeadInput
    });
  }

  function applyMode(nextMode, opts = {}) {
    if (!opts.force && (anySeatBusy() || state.workspaceSwitching)) {
      notify(['任务运行中暂不可切换分屏布局，请等本轮完成或先停止', 'Cannot switch layout while a run is active; wait or stop first'], true);
      return false;
    }
    filePicker.closePopover();
    if (nextMode !== 'solo' && state.savedRoster) {
      if (!state.currentThreadId) {
        state.seatConfig = state.savedRoster;
        for (const ui of Object.values(state.paneUI)) ui.syncControls();
      } else if (!opts.force) {
        notify(['请新建会话后配置多席，当前直聊记录将保留。', 'Start a new thread to configure a team. Your solo chat stays in history.']);
        return false;
      }
      state.savedRoster = null;
    }
    state.mode = nextMode;
    state.zoomedRole = '';
    stage.dataset.mode = state.mode;
    stage.dataset.zoom = '';
    btnSolo.classList.toggle('active', state.mode === 'solo');
    btnDual.classList.toggle('active', state.mode === 'dual');
    btnTrio.classList.toggle('active', state.mode === 'trio');
    btnBlade.classList.toggle('active', state.mode === 'quad');
    btnBlade.hidden = state.mode === 'solo' || state.mode === 'dual';
    lineup.button.hidden = state.mode === 'solo';
    lineup.syncButtonLabel();
    for (const spec of SEAT_SPECS) {
      state.paneUI[spec.role].el.hidden = !activeRoles().includes(spec.role);
      if (state.paneUI[spec.role].paneFoot) state.paneUI[spec.role].paneFoot.hidden = false;
      state.paneUI[spec.role].zoomBtn.replaceChildren(icon('maximize'));
      state.paneUI[spec.role].zoomBtn.hidden = state.mode === 'solo';
    }
    if (!activeRoles().includes(state.focusedRole)) setFocusedPane('lead');
    if (!activeRoles().includes(state.lastInputRole)) state.lastInputRole = 'lead';
    if (!state.currentThreadId && state.paneUI.lead?.stream && (state.paneUI.lead.stream.querySelector('.lead-welcome') || state.paneUI.lead.stream.querySelector('.solo-welcome'))) {
      renderPaneEmpty('lead');
    }
    syncGridColumns();
    updateLamp();
    syncProjectTitle();
  }

  btnSolo.onclick = () => applyMode('solo');
  btnDual.onclick = () => applyMode('dual');
  btnTrio.onclick = () => applyMode('trio');
  btnBlade.onclick = () => applyMode(state.mode === 'quad' ? 'trio' : 'quad');

  for (const spec of SEAT_SPECS) {
    const paneEl = buildSeatPane(spec, {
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
      getStreamRunner: () => streamRunner
    });
    stage.append(paneEl);
  }

  let quotaSeq = 0;
  async function refreshQuotas() {
    const seq = ++quotaSeq;
    const gen = state.threadGeneration;
    try {
      const qPath = '/quotas' + (state.currentThreadId ? '?thread_id=' + encodeURIComponent(state.currentThreadId) : '');
      const res = await api(qPath);
      if (gen !== state.threadGeneration || seq !== quotaSeq) return;
      state.quotaMap = res.quotas || {};
      state.leadCtxPct = res.lead_ctx_pct || 0;
      if (res.lifecycle) state.lifecycle = res.lifecycle;
      for (const spec of SEAT_SPECS) renderPaneQuotaForRole({ role: spec.role, state });
    } catch {}
  }

  streamRunner = createStreamRunner({
    ctx,
    state,
    lifecycle,
    filePicker,
    btnSeal,
    btnExport,
    activeRoles,
    seatPayloadForRoles,
    ensureThreadId,
    setPureCollab,
    applyMode,
    renderPaneEmpty,
    syncProjectTitle,
    syncPermBtn,
    syncSeatLockStates,
    syncBusToCtx,
    updateLamp,
    refreshQuotas
  });

  btnSeal.onclick = streamRunner.runSeal;
  btnExport.onclick = streamRunner.exportMarkdown;

  stage.append(splitter);
  rootEl.replaceChildren(lifecycle.stepBar, stage, filePicker.filePopover, lineup.backdrop);
  setFocusedPane('lead', true);
  applyMode('trio', { force: true });
  refreshQuotas();
  setInterval(refreshQuotas, 45000);
  setInterval(() => {
    const lc = state.lifecycle;
    if (!lc?.claude_last_active_unix && !(lc?.claude_last_active && Object.keys(lc.claude_last_active).length)) return;
    for (const spec of SEAT_SPECS) renderPaneCacheChip({ role: spec.role, state });
  }, 1000);

  function refreshModels() {
    for (const spec of SEAT_SPECS) {
      state.paneUI[spec.role].syncControls();
      if (!state.currentThreadId && (state.paneUI[spec.role].stream.querySelector('.pane-empty') || state.paneUI[spec.role].stream.querySelector('.lead-welcome') || state.paneUI[spec.role].stream.querySelector('.solo-welcome'))) {
        renderPaneEmpty(spec.role);
      }
    }
    updateLamp();
    syncProjectTitle();
  }

  async function setLeadRoute(route) {
    if (anySeatBusy()) {
      notify(['任务运行中暂不可切换模型，请等完成或点 ⏹ 停止', 'Cannot switch model while a seat is running'], true);
      return;
    }
    const m = ctx.models.find(x => x.route === route);
    if (!m) return;
    const prevCfg = { ...state.seatConfig.lead };
    state.seatConfig.lead = { route, ...defaultVariantFor(m) };
    state.paneUI.lead.syncControls();
    updateLamp();
    const ok = await lineup.handleSwap({
      role: 'lead', prevCfg, nextCfg: state.seatConfig.lead,
      threadId: state.currentThreadId,
      hasHistory: Boolean(state.currentThreadId && state.currentThreadObj?.turns?.length),
      isBusy: false,
      permission: state.permission, activeSeats: activeSeatPayload(),
      onRevert: old => { state.seatConfig.lead = old; state.paneUI.lead.syncControls(); updateLamp(); },
      onEnvelope: env => { state.currentEnvelopes.push(env); syncBusToCtx(); }
    });
    if (ok && !canSubmitModel(m)) ctx.drawer.open('models', m.route);
  }

  syncProjectTitle();
  if (initialLaunchMode) applyMode(initialLaunchMode, { force: true });

  return {
    newThread: streamRunner.newThread,
    loadThread: streamRunner.loadThread,
    showOnboarding: installOnboarding(ctx, { state, anySeatBusy, applyMode, setPureCollab, refreshModels, focusLeadInput }),
    refreshSeatDots: () => syncSeatDots(state, activeRoles()),
    isBusy: anySeatBusy,
    refreshModels,
    applyMode,
    runDemo: streamRunner.runDemo,
    runSeal: streamRunner.runSeal,
    exportMarkdown: streamRunner.exportMarkdown,
    setLeadRoute,
    fillLeadInput,
    syncProjectTitle,
    onWorkspaceChanged,
    markWorkspaceUnavailable,
    getLockedWorktree,
    isWorkspaceSwitching: () => Boolean(state.workspaceSwitching),
    isThreadPending: () => Boolean(state.currentThreadId && !state.currentThreadObj && !state.knownTurnCount),
    getCurrentThreadId: () => state.currentThreadId
  };
}
