import { api, apiStream, el, localize, notify, receipt, t } from './api.js';
import { renderReasonTrace } from './markdown.js';
import { renderMarkdown } from './markdown_preview.js';
import { resetSeatStatus } from './seat_status.js';
import { followLatest } from './seat_scroll.js';
import { appendContextResetDivider, appendUserBubble, createAssistantBlock, renderVoteStrip } from './pane_card.js';
import { reviewSynthesisLabel } from './pane_metrics.js';
import { pickDefaults, applyLiveReply, applyThreadPanes, canSubmitModel, downloadMarkdownReport, evaluateClientHeterogeneity, isClearCommandText, pushHistoryEntry, restoreThreadSeats, restoreThreadWorkspace } from './pane_helpers.js';
import { SEAT_SPECS } from './welcome.js';
import { createProcessSummary } from './process_bar.js';

function showPureMode(entry, mode) {
  if (!entry || entry.modeLabel?.dataset.mode === mode) return;
  const fallback = mode === 'prompt_preamble_only';
  if (!fallback && mode !== 'native_session') return;
  const label = el('span', 'pure-mode', fallback
    ? ['纯净协作 · 仅添加中性提示', 'Pure Collab · Neutral prompt only']
    : ['纯净协作 · 会话级限制', 'Pure Collab · Session controls']);
  localize(label, 'title', fallback
    ? ['本地人设仍可能生效', 'Local personas may still apply']
    : ['本次运行使用 CLI 原生选项限制人设来源', 'This run uses native CLI options to limit persona sources']);
  label.dataset.mode = mode;
  if (entry.modeLabel) entry.modeLabel.replaceWith(label);
  else entry.blk.reasonWrap.before(label);
  entry.modeLabel = label;
}

export function createStreamRunner(deps) {
  const {
    ctx, state, lifecycle, filePicker, btnSeal, btnExport,
    activeRoles, seatPayloadForRoles, ensureThreadId, setPureCollab, applyMode, renderPaneEmpty,
    syncProjectTitle, syncPermBtn, syncSeatLockStates, syncBusToCtx, updateLamp, refreshQuotas
  } = deps;

  function abortAllStreams() {
    if (state.activeMasterRun) state.activeMasterRun = null;
    state.masterAbortCtrl = null;
    state.masterStreaming = false;
    for (const { role } of SEAT_SPECS) {
      const ui = state.paneUI[role];
      ui.queue.discard(true);
      if (ui.busy) ui.stopOnlyThisSeat();
    }
  }

  let snapshotSeq = 0;
  const clearingSeats = new Map();
  const activeStreams = new Map();
  // Pane inputs are cleared on submission, before the server can accept the
  // turn. Retain those prompts until meta so a 401 cannot discard them.
  const awaitingMeta = new Map();
  ctx.collectPaneDrafts = () => {
    const drafts = {};
    for (const { role } of SEAT_SPECS) {
      const ui = state.paneUI[role];
      const pending = awaitingMeta.get(role);
      const texts = [pending?.generation === state.threadGeneration && pending.text,
        ...ui.pendingQueue.map(item => item.txt), ui.paneInput.value].filter(Boolean);
      if (texts.length) drafts[role] = texts.join('\n\n');
    }
    return drafts;
  };
  let pendingEvictionResync = null;
  const streamKey = (tid, gen) => `${gen}:${tid || ''}`;
  const bumpStream = (key, delta) => {
    const next = (activeStreams.get(key) || 0) + delta;
    if (next > 0) activeStreams.set(key, next);
    else activeStreams.delete(key);
  };
  const anySeatRunning = () => SEAT_SPECS.some(s => Boolean(state.paneUI[s.role]?.busy)) || Boolean(state.activeMasterRun) || state.masterStreaming;
  const hasActiveStreamFor = (tid, gen) => (activeStreams.get(streamKey(tid, gen)) || 0) > 0 || anySeatRunning();
  const markPendingEvictionResync = (tid, gen) => {
    if (tid && gen === state.threadGeneration && tid === state.currentThreadId) pendingEvictionResync = { threadId: tid, gen };
  };

  const paneReplayHooks = () => ({
    appendUserBubble, createAssistantBlock, renderVoteStrip, appendContextResetDivider,
    updateLamp, activeRoles, renderPaneEmpty, syncBusToCtx, lifecycle, btnSeal, btnExport, SEAT_SPECS
  });

  const resetPaneChrome = empty => {
    for (const spec of SEAT_SPECS) {
      const ui = state.paneUI[spec.role];
      if (!empty) ui.stream.replaceChildren();
      ui.lastText = '';
      resetSeatStatus(ui);
      if (empty) renderPaneEmpty(spec.role);
    }
  };

  async function syncAuthoritativeThread(expectedGen, expectedThreadId, opts = {}) {
    if (!expectedThreadId) return 'failed';
    const seq = ++snapshotSeq;
    const snap = opts.thread || await api('/threads/get?id=' + encodeURIComponent(expectedThreadId)).catch(() => null);
    if (snap?.id === expectedThreadId) opts.observe?.(snap);
    if (seq !== snapshotSeq || expectedGen !== state.threadGeneration || expectedThreadId !== state.currentThreadId) return 'superseded';
    if (!snap) return 'failed';
    const snapLen = snap.turns?.length || 0;
    const prevLen = Math.max(state.currentThreadObj?.turns?.length || 0, state.knownTurnCount || 0, opts.expectedCount || 0);
    const hasRun = !opts.runId || (snap.turns || []).some(turn => turn.run_id === opts.runId);
    const shrank = snapLen < prevLen;
    const deferredMatch = pendingEvictionResync?.threadId === expectedThreadId && pendingEvictionResync?.gen === expectedGen;
    const shouldRender = (opts.forceRender || opts.forceResync || deferredMatch || (shrank && opts.allowEvictionResync)) && hasRun;
    if (shouldRender) {
      if (hasActiveStreamFor(expectedThreadId, expectedGen)) {
        markPendingEvictionResync(expectedThreadId, expectedGen);
        return 'superseded';
      }
      applyThreadPanes(snap, state, paneReplayHooks());
      if (seq === snapshotSeq && pendingEvictionResync?.threadId === expectedThreadId && pendingEvictionResync?.gen === expectedGen) {
        pendingEvictionResync = null;
      }
      return 'synced';
    }
    if (shrank || !hasRun) return 'superseded';
    state.currentThreadObj = snap;
    state.knownTurnCount = Math.max(state.knownTurnCount || 0, snapLen);
    return 'synced';
  }

  async function flushPendingEvictionResync(targetThreadId = state.currentThreadId, targetGen = state.threadGeneration) {
    if (!pendingEvictionResync || targetGen !== state.threadGeneration || targetThreadId !== state.currentThreadId) return;
    const p = pendingEvictionResync;
    if (p.threadId !== state.currentThreadId || p.gen !== state.threadGeneration) { pendingEvictionResync = null; return; }
    if (hasActiveStreamFor(p.threadId, p.gen)) return;
    await syncAuthoritativeThread(p.gen, p.threadId, { forceRender: true });
  }

  async function syncAfterStepClosed(tid, expectedGen, roles, rIdx, threadOverride = null) {
    if (expectedGen === state.threadGeneration && tid === state.currentThreadId) {
      for (const r of roles) {
        state.paneUI[r]?.queue.discard();
        resetSeatStatus(state.paneUI[r]);
      }
      syncSeatLockStates();
    }
    const prevCount = Math.max(state.currentThreadObj?.turns?.length || 0, state.knownTurnCount || 0);
    const evicted = typeof rIdx === 'number' && rIdx < prevCount;
    if (evicted && tid) {
      if (hasActiveStreamFor(tid, expectedGen)) { markPendingEvictionResync(tid, expectedGen); return; }
      const status = await syncAuthoritativeThread(expectedGen, tid, { forceResync: true, thread: threadOverride });
      if (status === 'synced' || status === 'superseded') return;
      if (expectedGen !== state.threadGeneration || tid !== state.currentThreadId) return;
    } else if (expectedGen !== state.threadGeneration || (tid && tid !== state.currentThreadId)) {
      return;
    }
    const idx = Number(rIdx) || 0;
    if (!evicted && idx > 0) state.knownTurnCount = Math.max(state.knownTurnCount || 0, idx);
    for (const r of roles) appendContextResetDivider(state.paneUI, r, idx, { appendOnly: evicted });
  }

  function resetRoster() {
    state.savedRoster = null;
    state.seatConfig = pickDefaults(ctx.models);
    for (const ui of Object.values(state.paneUI)) ui.syncControls?.();
  }

  function newThread() {
    ctx.invalidateNav?.();
    state.threadGeneration++;
    clearingSeats.clear();
    activeStreams.clear();
    pendingEvictionResync = null;
    state.activeWsSwitchSeq = 0;
    state.worktreeRestoreFailed = '';
    state.workspaceSwitching = false;
    if (ctx.workspace?.unavailable) ctx.updateWorkspace({ path_id: '', is_git: false, files: [] }, { explicitRebind: true });
    abortAllStreams();
    syncSeatLockStates();
    state.currentThreadId = '';
    resetRoster();
    applyMode('trio', {force:true});
    setPureCollab();
    state.currentThreadObj = null;
    state.knownTurnCount = 0;
    state.currentEnvelopes = [];
    state.lastRunId = '';
    state.sealedPacksByRun.clear();
    filePicker.clearAllPaneAttachments();
    lifecycle.reset();
    state.leadCtxPct = 0;
    refreshQuotas();
    syncBusToCtx();
    btnSeal.hidden = true;
    btnExport.hidden = true;
    resetPaneChrome(true);
    updateLamp();
    state.paneUI.lead?.paneInput?.focus();
  }

  async function tryHandleLocalCommand(rawText, fromRole = '') {
    const trimmed = rawText.trim();
    const lower = trimmed.toLowerCase();
    const gen = state.threadGeneration;
    if (isClearCommandText(trimmed)) {
      const targetRole = fromRole || 'lead';
      state.paneUI[targetRole].queue.discard();
      if (clearingSeats.has(targetRole)) return true;
      const sp = SEAT_SPECS.find(s => s.role === targetRole);
      const tid = state.currentThreadId;
      const prevCount = Math.max(state.currentThreadObj?.turns?.length || 0, state.knownTurnCount || 0);
      let resetTurnIdx = prevCount;
      let evicted = false;
      let threadOverride = null;
      const clearTok = ++state.execTokenSeq;
      clearingSeats.set(targetRole, clearTok);
      try {
        if (tid) {
          try {
            const res = await api('/threads/clear-seat', { thread_id: tid, role: targetRole });
            if (gen !== state.threadGeneration || tid !== state.currentThreadId) return true;
            if (res?.lifecycle) lifecycle.update(res.lifecycle);
            if (res?.thread) threadOverride = res.thread;
            if (typeof res?.reset_turn_idx === 'number') {
              resetTurnIdx = res.reset_turn_idx;
              const curCount = Math.max(prevCount, state.currentThreadObj?.turns?.length || 0, state.knownTurnCount || 0);
              evicted = resetTurnIdx < curCount;
              if (!evicted) state.knownTurnCount = Math.max(state.knownTurnCount || 0, resetTurnIdx);
            }
            refreshQuotas();
          } catch (err) {
            if (gen === state.threadGeneration) {
              notify(err.translations || err.message || ['清屏请求失败，请重试', 'Clear failed; retry'], true);
            }
            return true;
          }
        }
        let resyncStatus = 'skipped';
        if (evicted && tid) {
          if (hasActiveStreamFor(tid, gen)) {
            markPendingEvictionResync(tid, gen);
            resyncStatus = 'deferred';
          } else {
            resyncStatus = await syncAuthoritativeThread(gen, tid, { forceResync: true, thread: threadOverride });
            if (resyncStatus === 'superseded') return true;
          }
        }
        if (gen !== state.threadGeneration || tid !== state.currentThreadId) return true;
        state.paneUI[targetRole].lastText = '';
        resetSeatStatus(state.paneUI[targetRole]);
        syncSeatLockStates();
        if (resyncStatus !== 'synced' && resyncStatus !== 'deferred') {
          appendContextResetDivider(state.paneUI, targetRole, resetTurnIdx, { appendOnly: evicted });
        }
        notify([`已重置 ${sp?.short[0] || targetRole} 上下文（以上历史保留仅供回看，0 Token）`, `Reset ${sp?.short[1] || targetRole} context (history kept for review, 0 tokens)`]);
        return true;
      } finally {
        if (clearingSeats.get(targetRole) === clearTok) clearingSeats.delete(targetRole);
      }
    }
    if (lower === '/new' || lower === '/reset' || trimmed === '新会话' || trimmed === '重置会话') {
      newThread();
      notify(['已开启全新会话（0 Token）', 'Started fresh session (0 tokens)']);
      return true;
    }
    const cdMatch = /^(?:\/cd|cd)\s+(.+)$/i.exec(trimmed);
    if (cdMatch) {
      const targetDir = cdMatch[1].trim().replace(/^['"]|['"]$/g, '');
      const wSeq = ctx.nextWsSeq ? ctx.nextWsSeq() : 0;
      try {
        const updated = await api('/workspace', { path: targetDir, tab_only: true, thread_id: state.currentThreadId || '' });
        if (gen !== state.threadGeneration || (ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(wSeq))) return true;
        ctx.updateWorkspace(updated, { explicitRebind: true });
        syncProjectTitle();
        notify([`三席已同步切换至项目目录：${updated.name || updated.path_id}`, `Switched all seats to workspace: ${updated.name || updated.path_id}`]);
      } catch (err) {
        if (gen === state.threadGeneration) notify(err.translations || err.message, true);
      }
      return true;
    }
    return false;
  }

  async function startStream(promptTextRaw, seatsOverride = null, pipeline = 'blind', opts = {}) {
    const fromPane = Boolean(opts.fromPane);
    const promptText = (promptTextRaw || '').trim();
    if (!promptText) return;
    if (state.workspaceSwitching || state.worktreeRestoreFailed || state.closingStep || lifecycle?.isClosingStep?.()) {
      opts.restoreOnEarlyFail?.();
      notify((state.closingStep || lifecycle?.isClosingStep?.())
        ? ['正在收口清屏并保存本步交接单，请稍候再发送…', 'Closing step in progress, please wait…']
        : (state.worktreeRestoreFailed
          ? ['原会话项目目录不可用，请先在左上角重新绑定有效项目目录或新建会话', 'Original thread folder unavailable; rebind a valid folder or start a new thread']
          : ['正在同步会话项目目录，请稍候再发送…', 'Syncing project workspace directory, please wait…']), true);
      return;
    }

    const seats = seatsOverride || seatPayloadForRoles(['lead']);
    const checkSeats = seats.length > 1 ? seats : activeRoles().map(role => ({ role, route: state.seatConfig[role].route, model: state.seatConfig[role].model }));
    if (checkSeats.length > 1) {
      const het = evaluateClientHeterogeneity(checkSeats, ctx.models);
      if (!het.allowed) {
        opts.restoreOnEarlyFail?.();
        notify([het.reasonZH, het.reasonEN], true);
        return;
      }
    }
    if ((!fromPane && state.activeMasterRun) || (state.activeMasterRun && seats.some(s => state.activeMasterRun.roles?.includes(s.role)))) {
      opts.restoreOnEarlyFail?.();
      notify(['当前多席/五步流程仍在运行中，请等本轮完成后再发送（草稿已保留）', 'A multi-seat turn is already active; wait until finished (draft preserved)'], true);
      return;
    }
    const busyConflict = seats.find(s => state.paneUI[s.role]?.busy || state.paneUI[s.role]?.queue.active() || clearingSeats.has(s.role));
    if (busyConflict) {
      const sp = SEAT_SPECS.find(x => x.role === busyConflict.role);
      opts.restoreOnEarlyFail?.();
      notify(clearingSeats.has(busyConflict.role)
        ? [`${sp?.short[0] || busyConflict.role} 正在清屏同步中，请稍候再发送（草稿已保留）`, `${sp?.short[1] || busyConflict.role} is clearing & syncing; wait a moment (draft preserved)`]
        : [`${sp?.short[0] || busyConflict.role} 正在运行中，其他空闲分屏可独立对话，或先点该屏 ⏹ 停止`, `${sp?.short[1] || busyConflict.role} is busy; other idle panes remain usable`], true);
      return;
    }

    const unready = seats.find(s => { const m = ctx.models.find(x => x.route === s.route); return !canSubmitModel(m); });
    if (unready) {
      const m = ctx.models.find(x => x.route === unready.route);
      opts.restoreOnEarlyFail?.();
      notify([`${m?.label || unready.route} 需要配置，草稿已保留，已为你打开引导面板`, `${m?.label || unready.route} needs setup — opening Models & Keys`], true);
      ctx.drawer.open('models', unready.route);
      return;
    }

    const gen = state.threadGeneration;
    pushHistoryEntry(state, promptText);
    const filesToSend = Array.isArray(opts.files) ? opts.files : [];
    const tid = ensureThreadId();
    const localAbort = new AbortController();
    const masterRunId = !fromPane ? ++state.masterRunSeq : 0;
    if (!fromPane) {
      state.activeMasterRun = { id: masterRunId, ctrl: localAbort, roles: seats.map(s => s.role) };
      state.masterAbortCtrl = localAbort;
      state.masterStreaming = true;
      syncSeatLockStates();
    }

    const turnIdx = Math.max(state.currentThreadObj?.turns?.length || 0, state.knownTurnCount || 0) + 1;
    const activeExecByRole = {};
    const turn = { epochs: null, snapshot: null, complete: false, failed: false };
    const execEntries = new Map();
    const userBubbles = {};
    let thisRunId = '';
    let gotMeta = false;
    let formalReview = pipeline === 'converge';
    let lastVerdictBlk = null;
    let lastVoteInfo = null;
    let evictedDuringTurn = false;
    let doneSyncOpts = null;
    let streamTid = tid;
    let activeStreamKey = streamKey(streamTid, gen);
    const moveStreamKey = nextTid => {
      if (!nextTid || nextTid === streamTid) return;
      bumpStream(activeStreamKey, -1);
      streamTid = nextTid;
      activeStreamKey = streamKey(streamTid, gen);
      bumpStream(activeStreamKey, 1);
    };
    const markUnconverged = persisted => {
      if (!lastVoteInfo && !(gotMeta && formalReview)) return;
      const outcome = renderVoteStrip(state.paneUI, lastVoteInfo?.sha256_16, lastVoteInfo?.votes || [], {
        evasions: lastVoteInfo?.evasions || [], converged: false, persisted
      });
      if (lastVerdictBlk?.metaLabelEl) localize(lastVerdictBlk.metaLabelEl, '', reviewSynthesisLabel(outcome));
    };

    const resolveEntry = ev => (ev?.exec_id && execEntries.has(ev.exec_id)) ? execEntries.get(ev.exec_id) : (activeExecByRole[ev?.role] || null);

    const startSeatBlock = (role, label = '', variant = '', isPrimaryCaller = false, execId = '') => {
      const ui = state.paneUI[role];
      if (!ui) return false;
      const curActive = activeExecByRole[role];
      if (!curActive && ui.queue.active()) return false;
      if (!isPrimaryCaller && ui.busy && ui.ownerToken !== curActive?.tok) return false;
      if (curActive?.timer) clearInterval(curActive.timer);
      const tok = ++state.execTokenSeq;
      const blk = createAssistantBlock(state.paneUI, role, label, variant, turnIdx);
      if (variant === 'is-synthesis') lastVerdictBlk = blk;
      const t0 = performance.now();
      ui.statusBadge.className = 'pane-timer is-live';
      ui.statusBadge.textContent = '0.0s';
      ui.queue.begin(turn);
      ui.claimBusy(tok, thisRunId, isPrimaryCaller && seats.length === 1 ? localAbort : null, execId);
      const timer = setInterval(() => {
        if (ui.ownerToken !== tok || ui.stopping) { clearInterval(timer); return; }
        ui.statusBadge.textContent = ((performance.now() - t0) / 1000).toFixed(1) + 's';
      }, 100);
      const entry = { role, tok, blk, timer, execId };
      activeExecByRole[role] = entry;
      if (execId) execEntries.set(execId, entry);
      return true;
    };

    for (const st of seats) {
      userBubbles[st.role] = appendUserBubble(state.paneUI, st.role, promptText, filesToSend, turnIdx);
      startSeatBlock(st.role, '', '', true, '');
    }

    const cleanupTimers = () => {
      for (const e of Object.values(activeExecByRole)) clearInterval(e.timer);
      for (const e of execEntries.values()) clearInterval(e.timer);
    };

    const configuredRoles = state.mode === 'solo' ? ['lead'] : seats.length === 1 ? [...activeRoles()] : [];
    const peerSeats = state.mode !== 'solo' && configuredRoles.length
      ? configuredRoles.filter(r => r !== seats[0].role && !state.paneUI[r]?.busy && !state.paneUI[r]?.queue.active()).map(r => ({
          role: r, route: state.seatConfig[r].route, model: state.seatConfig[r].model || '', effort: state.seatConfig[r].effort || ''
        }))
      : [];

    const effectivePerm = (state.permission === 'workspace' && !ctx.workspace?.path_id) ? 'read_only' : state.permission;
    bumpStream(activeStreamKey, 1);
    const pendingRole = fromPane && seats[0]?.role;
    const pending = { generation: gen, text: promptText };
    if (pendingRole) awaitingMeta.set(pendingRole, pending);
    const clearPending = () => {
      if (awaitingMeta.get(pendingRole) === pending) awaitingMeta.delete(pendingRole);
    };

    try {
      const ollamaPage = seats.length === 1 && seats[0].route === 'local:ollama' && pipeline === 'blind'
        ? crypto.randomUUID() : undefined;
      await apiStream('/stream', {
        command_id: opts.commandId, expected_clear_epoch: opts.expectedClearEpoch,
        ollama_page: ollamaPage,
        pure_collab: opts.pureCollab ?? state.pureCollab,
        thread_id: tid, worktree: ctx.workspace?.path_id || '', prompt: promptText,
        mode: state.mode, pipeline, permission: effectivePerm, redact: true, attach_diff: false,
        files: filesToSend, locale: document.documentElement.lang, seats, peer_seats: peerSeats, configured_roles: configuredRoles
      }, {
        meta: info => {
          clearPending();
          if (gotMeta || info.thread_id !== tid) turn.failed = true;
          turn.epochs = info.clear_seq;
          for (const seat of info.seats || []) {
            const entry = activeExecByRole[seat.role];
            if (!entry || !seat.exec_id) continue;
            entry.execId = seat.exec_id;
            showPureMode(entry, seat.pure_collab_mode);
            execEntries.set(seat.exec_id, entry);
            const ui = state.paneUI[seat.role];
            ui?.setRunId(entry.tok, info.run_id);
            ui?.setExecId(entry.tok, entry.execId);
          }
          window.dispatchEvent(new Event('tongtou:process-refresh'));
          if (gen !== state.threadGeneration) return;
          gotMeta = true;
          if (info.thread_id) { state.currentThreadId = info.thread_id; moveStreamKey(info.thread_id); }
          thisRunId = info.run_id || '';
          for (const entry of Object.values(activeExecByRole)) {
            state.paneUI[entry.role]?.setRunId(entry.tok, thisRunId);
          }
          if (info.permission_downgraded) {
            notify([
              '同目录已有另一写任务在途，本轮已自动降级为只读安全模式以防并发写冲突',
              'Another write run is active in this worktree; downgraded this turn to read-only to prevent write conflicts'
            ]);
          }
          if (Array.isArray(info.files)) {
            for (const st of seats) {
              const ub = userBubbles[st.role];
              if (ub?.fileRow) {
                if (!info.files.length) ub.fileRow.remove();
                else ub.fileRow.replaceChildren(...info.files.map(f => el('code', 'msg-file-tag', '@' + f)));
              }
            }
          }
          if (info.skipped_files?.length) {
            notify([
              `已跳过 ${info.skipped_files.length} 个不可读或超限附件：${info.skipped_files.join(', ')}`,
              `Skipped ${info.skipped_files.length} unreadable/oversized file(s): ${info.skipped_files.join(', ')}`
            ], true);
          }
        },
        window_budget: ev => {
          if (!ollamaPage || !ev?.challenge_id || gen !== state.threadGeneration || localAbort.signal.aborted) return;
          const b = ev.budget;
          const windowSize = b.window || (b.clue_4k ? t('未知（4096 仅为线索）','Unknown (4096 is an estimate)') : t('未知','Unknown'));
          const seat = state.paneUI[seats[0].role];
          seat.awaitingInput = true;
          syncSeatLockStates();
          const accept = window.confirm(t(
            `本地 Ollama 可能截断输入。窗口 ${windowSize}，按字节估算共 ${b.total} tokens（输入 ${b.input_estimate}、工具 ${b.tool_estimate}、输出预留 ${b.output_reserve}、余量 ${b.margin}）。\n仅本次继续本地对话？`,
            ev.warning + '\nContinue locally for this request only?'
          ));
          seat.awaitingInput = false;
          syncSeatLockStates();
          api('/ollama/confirm', { challenge_id: ev.challenge_id, page: ollamaPage, accept })
            .catch(() => notify(['本次确认失效，未重试。', 'Confirmation failed. No retry was sent.'], true));
        },
        envelope: env => {
          if (gen !== state.threadGeneration) return;
          state.currentEnvelopes.push(env);
          syncBusToCtx();
        },
        seat_start: ev => {
          if (gen !== state.threadGeneration) return;
          if (ev.phase === 'cross_exam' || ev.phase === 'verdict') formalReview = true;
          if (ev.phase === 'cross_exam') {
            startSeatBlock(ev.role, t('第二阶 · 全员多向交叉质询', 'Phase 2 · Multi-Seat Critique'), 'is-critique', false, ev.exec_id || '');
          } else if (ev.phase === 'verdict') {
            const vLabel = ev.round > 0
              ? t(`第三阶 · 续商修订 (${ev.round})`, `Phase 3 · Re-Negotiation (R${ev.round})`)
              : t('第三阶 · 综合草案（待签批）', 'Phase 3 · Synthesis Draft (Pending Sign-Off)');
            startSeatBlock(ev.role, vLabel, 'is-synthesis', false, ev.exec_id || '');
          } else if (ev.phase === 'peer' && state.paneUI[ev.role]) {
            const cur = activeExecByRole[ev.role];
            if (state.paneUI[ev.role].busy && state.paneUI[ev.role].ownerToken !== cur?.tok) return;
            if (ev.prompt) appendUserBubble(state.paneUI, ev.role, ev.prompt, [], turnIdx);
            startSeatBlock(ev.role, '', '', false, ev.exec_id || '');
          } else if (ev.exec_id && activeExecByRole[ev.role] && !activeExecByRole[ev.role].execId) {
            const entry = activeExecByRole[ev.role];
            entry.execId = ev.exec_id;
            execEntries.set(ev.exec_id, entry);
            state.paneUI[ev.role]?.setExecId(entry.tok, ev.exec_id);
          }
          showPureMode(execEntries.get(ev.exec_id), ev.pure_collab_mode);
        },
        process_step: ev => {
          if (gen !== state.threadGeneration || !ev?.exec_id || !ev.id) return;
          const entry = execEntries.get(ev.exec_id);
          const ui = state.paneUI[ev.role];
          if (!entry || entry.role !== ev.role || ui?.ownerToken !== entry.tok || ui.stopping) return;
          entry.steps ??= createProcessSummary(entry.blk.reasonWrap);
          entry.steps.update(ev);
        },
        delta: ev => {
          if (gen !== state.threadGeneration) return;
          const entry = resolveEntry(ev);
          const blk = entry?.blk;
          const owner = state.paneUI[ev.role];
          if (!blk || !owner || owner.ownerToken !== entry.tok || owner.stopping) return;
          if (ev.reasoning) {
            blk.reasoning += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: Boolean(blk.raw), isLive: true });
          } else {
            blk.raw += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: true, isLive: true });
            renderMarkdown(blk.mdBody, blk.raw);
          }
          if (!entry.steps?.expanded()) followLatest(owner.stream);
        },
        seat_done: ev => {
          if (gen !== state.threadGeneration) return;
          const entry = resolveEntry(ev);
          if (!entry) return;
          clearInterval(entry.timer);
          entry.steps?.finish();
          const ui = state.paneUI[ev.role];
          const blk = entry.blk;
          const tok = entry.tok;
          if (!ui || !blk || ui.ownerToken !== tok || ui.stopping) return;
          entry.success = ev.status === 'done';
          if (!entry.success) turn.failed = true;
          blk.mdBody.classList.remove('is-streaming');
          if (blk.reasoning) renderReasonTrace(blk, { hasAnswer: Boolean(blk.raw), isLive: false });
          const sec = ((ev.elapsed_ms || 0) / 1000).toFixed(1) + 's';
          if (ui.ownerToken === tok) {
            if (ev.status === 'error') {
              ui.statusBadge.className = 'pane-timer is-err';
              ui.statusBadge.textContent = t('失败 ', 'ERR ') + sec;
            } else if (ev.status === 'stopped') {
              ui.statusBadge.className = 'pane-timer';
              ui.statusBadge.textContent = t('已停止 ', 'Stopped ') + sec;
            } else {
              ui.statusBadge.className = 'pane-timer is-done';
              ui.statusBadge.textContent = sec;
              ui.lastText = blk.raw;
            }
          }
          if (ev.status === 'error') {
            blk.mdBody.append(el('div', 'pane-error', ev.error || t('调用失败', 'Request failed')));
            followLatest(ui.stream);
          } else if (ev.status === 'done') {
            applyLiveReply(ctx, ev, blk.raw);
            const suffix = ev.vote_status ? ' · ' + ev.vote_status : '';
            localize(blk.workedFoot, '', [`用时 ${sec}${suffix}`, `Worked for ${sec}${suffix}`]);
            blk.workedFoot.hidden = false;
          }
          ui.releaseBusy(tok, ev.status === 'done' ? thisRunId : '');
        },
        votes: info => {
          if (gen !== state.threadGeneration) return;
          lastVoteInfo = info;
          const evs = Array.isArray(info.evasions) ? info.evasions : [];
          const votes = info.votes || [];
          const outcome = renderVoteStrip(state.paneUI, info.sha256_16, votes, {
            evasions: evs, converged: info.converged === true, persisted: info.persisted !== false, verdictLabel: info.verdict_label || ''
          });
          if (lastVerdictBlk?.metaLabelEl) {
            localize(lastVerdictBlk.metaLabelEl, '', reviewSynthesisLabel(outcome));
          }
        },
        lifecycle: lc => {
          if (gen !== state.threadGeneration) return;
          const prevSlices = state.lifecycle?.slices_closed || 0;
          lifecycle.update(lc);
          if ((lc?.slices_closed || 0) > prevSlices) {
            const roles = lc.last_reset_roles?.length ? lc.last_reset_roles : ['deputy_a', 'deputy_b', 'blade'];
            const rIdx = typeof lc.last_reset_turn_idx === 'number' ? lc.last_reset_turn_idx : turnIdx;
            const shrank = rIdx < Math.max(state.knownTurnCount || 0, turnIdx);
            if (shrank) evictedDuringTurn = true;
            for (const r of roles) {
              state.paneUI[r]?.queue.discard();
              resetSeatStatus(state.paneUI[r]);
              appendContextResetDivider(state.paneUI, r, rIdx, { appendOnly: shrank });
            }
          }
        },
        error: () => { turn.failed = true; },
        done: info => {
          if (gen !== state.threadGeneration) return;
          if (doneSyncOpts) turn.failed = true;
          turn.complete = gotMeta && Boolean(thisRunId) && info.run_id === thisRunId &&
            info.thread_id === tid && info.complete === true && info.persisted === true;
          if (info.persisted === false) {
            notify(['警告：本轮会话未能写入磁盘，重启后可能无法保留；请检查磁盘空间与权限', 'Warning: session persistence failed; turn may not survive reload'], true);
          }
          if (!info.complete || info.persisted === false || (formalReview && !lastVoteInfo)) {
            markUnconverged(info.persisted !== false);
          }
          state.lastRunId = info.run_id || state.lastRunId;
          if (info.thread_id) { state.currentThreadId = info.thread_id; moveStreamKey(info.thread_id); }
          if (info.persisted !== false) state.knownTurnCount = Math.max(state.knownTurnCount || 0, turnIdx);
          if (info.independence_grade) updateLamp(info.independence_grade);
          if (info.lifecycle) lifecycle.update(info.lifecycle);
          btnSeal.hidden = false;
          btnExport.hidden = false;
          doneSyncOpts = {
            observe: snap => { turn.snapshot = snap; },
            threadId: state.currentThreadId, runId: info.run_id || '',
            expectedCount: Math.max(state.knownTurnCount || 0, turnIdx),
            allowEvictionResync: info.persisted !== false, forceResync: evictedDuringTurn && info.persisted !== false
          };
        }
      }, localAbort.signal);
    } catch (err) {
      turn.failed = true;
      if (gen === state.threadGeneration) markUnconverged(true);
      if (err?.name !== 'AbortError') {
        if (!gotMeta && gen === state.threadGeneration) {
          for (const st of seats) {
            userBubbles[st.role]?.bubble?.remove();
            activeExecByRole[st.role]?.blk?.block?.remove();
            if (state.paneUI[st.role] && !state.paneUI[st.role].stream.children.length) renderPaneEmpty(st.role);
          }
          if (opts.expectedClearEpoch !== undefined && err.status === 409 && err.message.includes('seat clear epoch changed')) {
            state.paneUI[pendingRole].queue.discard();
          } else opts.restoreOnEarlyFail?.();
        } else if (gen === state.threadGeneration) {
          for (const st of seats) {
            activeExecByRole[st.role]?.blk?.mdBody?.append(el('div', 'pane-error', t(...(err.translations || [err.message || '请求中断', err.message || 'Stream failed']))));
          }
        }
        notify(err.translations || err.message, true);
      }
    } finally {
      clearPending();
      cleanupTimers();
      for (const entry of [...Object.values(activeExecByRole), ...execEntries.values()]) {
        entry.steps?.finish();
        state.paneUI[entry.role]?.releaseBusy(entry.tok);
        entry.blk.mdBody.classList.remove('is-streaming');
      }
      if (!fromPane && state.activeMasterRun?.id === masterRunId) {
        state.activeMasterRun = null; state.masterStreaming = false; state.masterAbortCtrl = null;
        syncSeatLockStates();
      }
      bumpStream(activeStreamKey, -1);
      if (doneSyncOpts && gen === state.threadGeneration) {
        const targetTid = doneSyncOpts.threadId || state.currentThreadId;
        await syncAuthoritativeThread(gen, targetTid, doneSyncOpts);
        if (gen === state.threadGeneration && targetTid === state.currentThreadId) {
          refreshQuotas(); ctx.refreshThreads(targetTid);
        }
      }
      if (gen === state.threadGeneration && streamTid === state.currentThreadId && !hasActiveStreamFor(streamTid, gen)) {
        await flushPendingEvictionResync(streamTid, gen);
      }
      if (gen === state.threadGeneration) {
        const success = turn.complete && !turn.failed && !localAbort.signal.aborted &&
          turn.snapshot?.turns?.some(t => t.run_id === thisRunId);
        for (const entry of Object.values(activeExecByRole)) {
          // A demo can run offline while the visible picker names a live provider.
          const original = seats.find(s => s.role === entry.role);
          const sameRoute = !original || original.route === state.seatConfig[entry.role].route;
          state.paneUI[entry.role].queue.finish(turn, success && entry.success && sameRoute);
        }
        syncSeatLockStates();
      }
    }
  }

  async function runSeal() {
    const gen = state.threadGeneration;
    const targetRole = state.focusedRole;
    const targetRunId = state.paneUI[targetRole]?.lastCompletedRunId || state.lastRunId;
    if (!targetRunId) return;
    btnSeal.disabled = true;
    try {
      const pack = await api('/run/seal', { run_id: targetRunId });
      if (gen !== state.threadGeneration) return;
      if (pack.pack_id) state.sealedPacksByRun.set(targetRunId, pack.pack_id);
      const targetPane = state.paneUI[targetRole] || state.paneUI.lead;
      const card = receipt(pack);
      targetPane.stream.append(card);
      followLatest(targetPane.stream);
      notify(['已加盖本机 Ed25519 防篡改封条', 'Sealed locally with Ed25519']);
      ctx.refreshHistory();
    } catch (err) {
      notify(err.translations || err.message, true);
    } finally {
      btnSeal.disabled = false;
    }
  }

  const exportMarkdown = () => downloadMarkdownReport(state, notify);

  function runDemo() {
    if ((state.mode === 'solo' || state.mode === 'dual') && applyMode('trio') === false) return;
    const prompt = state.paneUI.lead?.paneInput?.value.trim() || t('审查我们的新产品上线方案、架构解耦与安全边界', 'Review our launch plan, modular decoupling, and security boundaries');
    startStream(prompt, [
      { role: 'lead', route: 'sim:offline', model: 'offline' },
      { role: 'deputy_a', route: 'sim:offline', model: 'offline' },
      { role: 'deputy_b', route: 'sim:offline', model: 'offline' }
    ], 'converge', { fromPane: false });
  }

  function normalizeThreadMode(raw) {
    return ['solo', 'dual', 'trio', 'quad'].includes(raw) ? raw : 'trio';
  }

  async function loadThread(thread) {
    const gen = ++state.threadGeneration;
    clearingSeats.clear();
    activeStreams.clear();
    pendingEvictionResync = null;
    abortAllStreams();
    resetRoster();
    state.currentThreadId = thread.id;
    setPureCollab();
    state.currentThreadObj = thread;
    state.knownTurnCount = thread.turns?.length || 0;
    state.currentEnvelopes = [];
    state.lastRunId = '';
    state.sealedPacksByRun.clear();
    filePicker.clearAllPaneAttachments();
    applyMode(normalizeThreadMode(thread.mode), { force: true });
    resetPaneChrome(false);
    if (!(await restoreThreadWorkspace(thread, gen, state, ctx, { syncSeatLockStates, syncPermBtn }))) return;
    restoreThreadSeats(thread, state, ctx);
    applyThreadPanes(thread, state, paneReplayHooks(), { resetLifecycle: true });
    refreshQuotas();
  }

  return { abortAllStreams, tryHandleLocalCommand, startStream, runSeal, exportMarkdown, runDemo, newThread, loadThread, syncAfterStepClosed };
}
