import { api, apiStream, el, notify, receipt, t } from './api.js';
import { renderMarkdown, renderReasonTrace } from './markdown.js';
import { appendUserBubble, createAssistantBlock, renderVoteStrip } from './pane_card.js';
import { downloadMarkdownReport, isClearCommandText, pushHistoryEntry } from './pane_helpers.js';
import { SEAT_SPECS } from './welcome.js';

export function createStreamRunner(deps) {
  const {
    ctx,
    state,
    lifecycle,
    filePicker,
    btnSeal,
    btnExport,
    activeRoles,
    seatPayloadForRoles,
    ensureThreadId,
    applyMode,
    renderPaneEmpty,
    syncProjectTitle,
    syncPermBtn,
    syncSeatLockStates,
    syncBusToCtx,
    updateLamp,
    refreshQuotas
  } = deps;

  function abortAllStreams() {
    if (state.masterAbortCtrl) {
      state.masterAbortCtrl.abort();
      state.masterAbortCtrl = null;
    }
    state.masterStreaming = false;
    for (const spec of SEAT_SPECS) {
      const ui = state.paneUI[spec.role];
      if (ui?.busy) {
        ui.stopOnlyThisSeat();
      }
    }
  }

  async function refreshCurrentThreadSnapshot(expectedGen, expectedThreadId) {
    if (!expectedThreadId) return;
    const snap = await api('/threads/get?id=' + encodeURIComponent(expectedThreadId)).catch(() => null);
    if (!snap || expectedGen !== state.threadGeneration || expectedThreadId !== state.currentThreadId) return;
    if ((snap.turns?.length || 0) < (state.currentThreadObj?.turns?.length || 0)) return;
    state.currentThreadObj = snap;
  }

  function newThread() {
    ctx.invalidateNav?.();
    state.threadGeneration++;
    state.activeWsSwitchSeq = 0;
    state.worktreeRestoreFailed = '';
    state.workspaceSwitching = false;
    if (ctx.workspace?.unavailable) ctx.updateWorkspace({ path: '', is_git: false, files: [] }, { explicitRebind: true });
    abortAllStreams();
    syncSeatLockStates();
    state.currentThreadId = '';
    state.currentThreadObj = null;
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
    for (const spec of SEAT_SPECS) {
      state.paneUI[spec.role].lastText = '';
      state.paneUI[spec.role].lastCompletedRunId = '';
      state.paneUI[spec.role].statusBadge.textContent = '';
      state.paneUI[spec.role].statusBadge.className = 'pane-timer';
      renderPaneEmpty(spec.role);
    }
    updateLamp();
    state.paneUI.lead?.paneInput?.focus();
  }

  async function tryHandleLocalCommand(rawText, fromRole = '') {
    const trimmed = rawText.trim();
    const lower = trimmed.toLowerCase();
    const gen = state.threadGeneration;
    if (isClearCommandText(trimmed)) {
      if (fromRole && state.mode !== 'solo') {
        const sp = SEAT_SPECS.find(s => s.role === fromRole);
        const tid = state.currentThreadId;
        if (tid) {
          try {
            const res = await api('/threads/clear-seat', { thread_id: tid, role: fromRole });
            if (gen !== state.threadGeneration || tid !== state.currentThreadId) return true;
            if (res?.lifecycle) lifecycle.update(res.lifecycle);
            refreshQuotas();
          } catch (err) {
            if (gen === state.threadGeneration) {
              notify(err.translations || err.message || ['清屏请求失败，请重试', 'Clear failed; retry'], true);
            }
            return true;
          }
        }
        state.paneUI[fromRole].lastText = '';
        state.paneUI[fromRole].statusBadge.textContent = '';
        state.paneUI[fromRole].statusBadge.className = 'pane-timer';
        renderPaneEmpty(fromRole);
        notify([`已清空 ${sp?.short[0] || fromRole} 屏幕与上下文（0 Token）`, `Cleared ${sp?.short[1] || fromRole} pane & context (0 tokens)`]);
      } else {
        newThread();
        notify(['已清空全屏并开启新会话（0 Token）', 'Cleared screen & started fresh session (0 tokens)']);
      }
      return true;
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
        notify([`三席已同步切换至项目目录：${updated.name || updated.path}`, `Switched all seats to workspace: ${updated.name || updated.path}`]);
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
    if (state.workspaceSwitching || state.worktreeRestoreFailed) {
      opts.restoreOnEarlyFail?.();
      notify(state.worktreeRestoreFailed
        ? ['原会话项目目录不可用，请先在左上角重新绑定有效项目目录或新建会话', 'Original thread folder unavailable; rebind a valid folder or start a new thread']
        : ['正在同步会话项目目录，请稍候再发送…', 'Syncing project workspace directory, please wait…'], true);
      return;
    }

    const seats = seatsOverride || seatPayloadForRoles(['lead']);
    const busyConflict = seats.find(s => state.paneUI[s.role]?.busy);
    if (busyConflict) {
      const sp = SEAT_SPECS.find(x => x.role === busyConflict.role);
      opts.restoreOnEarlyFail?.();
      notify([`${sp?.short[0] || busyConflict.role} 正在运行中，其他空闲分屏可独立对话，或先点该屏 ⏹ 停止`, `${sp?.short[1] || busyConflict.role} is busy; other idle panes remain usable`], true);
      return;
    }

    const unready = seats.find(s => {
      const m = ctx.models.find(x => x.route === s.route);
      return m && !m.ready;
    });
    if (unready) {
      const m = ctx.models.find(x => x.route === unready.route);
      opts.restoreOnEarlyFail?.();
      notify([`${m.label} 尚未安装或配置密钥，已为你打开引导面板`, `${m.label} needs setup — opening Models & Keys`], true);
      ctx.drawer.open('models', m.name);
      return;
    }

    const gen = state.threadGeneration;
    pushHistoryEntry(state, promptText);
    const filesToSend = Array.isArray(opts.files) ? opts.files : [];
    const tid = ensureThreadId();
    const localAbort = new AbortController();
    if (!fromPane) {
      state.masterAbortCtrl = localAbort;
      state.masterStreaming = true;
      syncSeatLockStates();
    }

    const activeExecByRole = {};
    const execEntries = new Map();
    const userBubbles = {};
    let thisRunId = '';
    let gotMeta = false;

    const resolveEntry = ev => {
      if (ev?.exec_id && execEntries.has(ev.exec_id)) {
        return execEntries.get(ev.exec_id);
      }
      return activeExecByRole[ev?.role] || null;
    };

    const startSeatBlock = (role, label = '', variant = '', isPrimaryCaller = false, execId = '') => {
      const ui = state.paneUI[role];
      if (!ui) return false;
      const curActive = activeExecByRole[role];
      if (!isPrimaryCaller && ui.busy && ui.ownerToken !== curActive?.tok) {
        return false;
      }
      if (curActive?.timer) clearInterval(curActive.timer);
      const tok = ++state.execTokenSeq;
      const blk = createAssistantBlock(state.paneUI, role, label, variant);
      const t0 = performance.now();
      ui.statusBadge.className = 'pane-timer is-live';
      ui.statusBadge.textContent = '0.0s';
      ui.claimBusy(tok, thisRunId, isPrimaryCaller && seats.length === 1 ? localAbort : null, execId);
      const timer = setInterval(() => {
        if (ui.ownerToken !== tok) {
          clearInterval(timer);
          return;
        }
        const s = ((performance.now() - t0) / 1000).toFixed(1);
        ui.statusBadge.textContent = s + 's';
      }, 100);
      const entry = { role, tok, blk, timer, execId };
      activeExecByRole[role] = entry;
      if (execId) execEntries.set(execId, entry);
      return true;
    };

    for (const st of seats) {
      userBubbles[st.role] = appendUserBubble(state.paneUI, st.role, promptText, filesToSend);
      startSeatBlock(st.role, '', '', true, '');
    }

    const cleanupTimers = () => {
      for (const e of Object.values(activeExecByRole)) clearInterval(e.timer);
      for (const e of execEntries.values()) clearInterval(e.timer);
    };

    const peerSeats = (seats.length === 1 && state.mode !== 'solo')
      ? activeRoles().filter(r => r !== seats[0].role && !state.paneUI[r]?.busy).map(r => ({
          role: r,
          route: state.seatConfig[r].route,
          model: state.seatConfig[r].model || '',
          effort: state.seatConfig[r].effort || ''
        }))
      : [];

    const effectivePerm = (state.permission === 'workspace' && !ctx.workspace?.path) ? 'read_only' : state.permission;

    try {
      await apiStream('/stream', {
        thread_id: tid,
        worktree: ctx.workspace?.path || '',
        prompt: promptText,
        mode: state.mode,
        pipeline,
        permission: effectivePerm,
        redact: true,
        attach_diff: false,
        files: filesToSend,
        locale: document.documentElement.lang,
        seats,
        peer_seats: peerSeats
      }, {
        meta: info => {
          if (gen !== state.threadGeneration) return;
          gotMeta = true;
          state.currentThreadId = info.thread_id || state.currentThreadId;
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
        envelope: env => {
          if (gen !== state.threadGeneration) return;
          state.currentEnvelopes.push(env);
          syncBusToCtx();
        },
        seat_start: ev => {
          if (gen !== state.threadGeneration) return;
          if (ev.phase === 'cross_exam') {
            startSeatBlock(ev.role, t('第二阶 · 全员多向交叉质询', 'Phase 2 · Multi-Seat Critique'), 'is-critique', false, ev.exec_id || '');
          } else if (ev.phase === 'verdict') {
            startSeatBlock('lead', t('第三阶 · 无异议综合定盘', 'Phase 3 · Converged Synthesis'), 'is-synthesis', false, ev.exec_id || '');
          } else if (ev.phase === 'peer' && state.paneUI[ev.role]) {
            const cur = activeExecByRole[ev.role];
            if (state.paneUI[ev.role].busy && state.paneUI[ev.role].ownerToken !== cur?.tok) return;
            if (ev.prompt) appendUserBubble(state.paneUI, ev.role, ev.prompt);
            startSeatBlock(ev.role, '', '', false, ev.exec_id || '');
          } else if (ev.exec_id && activeExecByRole[ev.role] && !activeExecByRole[ev.role].execId) {
            const entry = activeExecByRole[ev.role];
            entry.execId = ev.exec_id;
            execEntries.set(ev.exec_id, entry);
            state.paneUI[ev.role]?.setExecId(entry.tok, ev.exec_id);
          }
        },
        delta: ev => {
          if (gen !== state.threadGeneration) return;
          const entry = resolveEntry(ev);
          const blk = entry?.blk;
          if (!blk) return;
          if (ev.reasoning) {
            blk.reasoning += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: Boolean(blk.raw), isLive: true });
          } else {
            blk.raw += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: true, isLive: true });
            renderMarkdown(blk.mdBody, blk.raw);
          }
          state.paneUI[ev.role].stream.scrollTop = state.paneUI[ev.role].stream.scrollHeight;
        },
        seat_done: ev => {
          if (gen !== state.threadGeneration) return;
          const entry = resolveEntry(ev);
          if (!entry) return;
          clearInterval(entry.timer);
          const ui = state.paneUI[ev.role];
          const blk = entry.blk;
          const tok = entry.tok;
          if (!ui || !blk) return;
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
          } else if (ev.status === 'done') {
            blk.workedFoot.textContent = `Worked for ${sec}`;
            blk.workedFoot.hidden = false;
          }
          ui.releaseBusy(tok, ev.status === 'done' ? thisRunId : '');
        },
        votes: info => {
          if (gen !== state.threadGeneration) return;
          renderVoteStrip(state.paneUI, info.sha256_16, info.votes || []);
        },
        lifecycle: lc => {
          if (gen !== state.threadGeneration) return;
          lifecycle.update(lc);
        },
        done: async info => {
          if (gen !== state.threadGeneration) return;
          if (info.persisted === false) {
            notify(['警告：本轮会话未能写入磁盘，重启后可能无法保留；请检查磁盘空间与权限', 'Warning: session persistence failed; turn may not survive reload'], true);
          }
          state.lastRunId = info.run_id || state.lastRunId;
          state.currentThreadId = info.thread_id || state.currentThreadId;
          if (info.independence_grade) updateLamp(info.independence_grade);
          if (info.lifecycle) lifecycle.update(info.lifecycle);
          btnSeal.hidden = false;
          btnExport.hidden = false;
          await refreshCurrentThreadSnapshot(gen, state.currentThreadId);
          refreshQuotas();
          ctx.refreshThreads(state.currentThreadId);
        }
      }, localAbort.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') {
        if (!gotMeta && gen === state.threadGeneration) {
          for (const st of seats) {
            userBubbles[st.role]?.bubble?.remove();
            activeExecByRole[st.role]?.blk?.block?.remove();
            if (state.paneUI[st.role] && !state.paneUI[st.role].stream.children.length) {
              renderPaneEmpty(st.role);
            }
          }
          opts.restoreOnEarlyFail?.();
        } else if (gen === state.threadGeneration) {
          for (const st of seats) {
            activeExecByRole[st.role]?.blk?.mdBody?.append(el('div', 'pane-error', t(...(err.translations || [err.message || '请求中断', err.message || 'Stream failed']))));
          }
        }
        notify(err.translations || err.message, true);
      }
    } finally {
      cleanupTimers();
      for (const entry of Object.values(activeExecByRole)) {
        state.paneUI[entry.role]?.releaseBusy(entry.tok);
      }
      for (const entry of execEntries.values()) {
        state.paneUI[entry.role]?.releaseBusy(entry.tok);
        entry.blk.mdBody.classList.remove('is-streaming');
      }
      for (const entry of Object.values(activeExecByRole)) {
        entry.blk.mdBody.classList.remove('is-streaming');
      }
      if (!fromPane && state.masterAbortCtrl === localAbort) {
        state.masterStreaming = false;
        state.masterAbortCtrl = null;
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
      targetPane.stream.scrollTop = targetPane.stream.scrollHeight;
      notify(['已加盖本机 Ed25519 防篡改封条', 'Sealed locally with Ed25519']);
      ctx.refreshHistory();
    } catch (err) {
      notify(err.translations || err.message, true);
    } finally {
      btnSeal.disabled = false;
    }
  }

  function exportMarkdown() {
    downloadMarkdownReport(state, notify);
  }

  function runDemo() {
    if (state.mode === 'solo') applyMode('trio');
    const prompt = state.paneUI.lead?.paneInput?.value.trim() || t('审查我们的新产品上线方案、架构解耦与安全边界', 'Review our launch plan, modular decoupling, and security boundaries');
    startStream(prompt, [
      { role: 'lead', route: 'sim:offline', model: 'offline' },
      { role: 'deputy_a', route: 'sim:offline', model: 'offline' },
      { role: 'deputy_b', route: 'sim:offline', model: 'offline' }
    ], 'converge', { fromPane: false });
  }

  async function loadThread(thread) {
    const gen = ++state.threadGeneration;
    abortAllStreams();
    state.currentThreadId = thread.id;
    state.currentThreadObj = thread;
    state.currentEnvelopes = [];
    state.lastRunId = '';
    state.sealedPacksByRun.clear();
    filePicker.clearAllPaneAttachments();
    applyMode(thread.mode === 'solo' ? 'solo' : (thread.mode === 'quad' ? 'quad' : 'trio'));
    for (const spec of SEAT_SPECS) {
      state.paneUI[spec.role].stream.replaceChildren();
      state.paneUI[spec.role].lastText = '';
      state.paneUI[spec.role].lastCompletedRunId = '';
      state.paneUI[spec.role].statusBadge.textContent = '';
      state.paneUI[spec.role].statusBadge.className = 'pane-timer';
    }
    const wSeq = ctx.nextWsSeq ? ctx.nextWsSeq() : 0;
    const needRestore = Boolean(thread.worktree && (thread.worktree !== ctx.workspace?.path || ctx.workspace?.unavailable || state.worktreeRestoreFailed));
    if (!thread.worktree && !ctx.workspace?.unavailable) state.worktreeRestoreFailed = '';
    if (needRestore) {
      state.activeWsSwitchSeq = wSeq;
      state.workspaceSwitching = true;
      syncSeatLockStates();
      try {
        const ws = await api('/workspace', { path: thread.worktree, tab_only: true, thread_id: thread.id });
        if (gen !== state.threadGeneration || (ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(wSeq))) return;
        ctx.updateWorkspace(ws, { explicitRebind: true });
      } catch (err) {
        if (gen !== state.threadGeneration || (ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(wSeq))) return;
        state.worktreeRestoreFailed = thread.worktree;
        if (state.permission === 'workspace') {
          state.permission = 'read_only';
          syncPermBtn?.();
        }
        notify([
          `原会话项目目录 (${thread.worktree}) 无法访问，已锁止发送并切只读；请先在左上角重新绑定目录`,
          `Original workspace (${thread.worktree}) unavailable; locked send & switched to Read-Only until rebound`
        ], true);
      } finally {
        if (state.activeWsSwitchSeq === wSeq) {
          state.activeWsSwitchSeq = 0;
          state.workspaceSwitching = false;
          syncSeatLockStates();
        }
      }
    } else {
      state.activeWsSwitchSeq = 0;
      if (!thread.worktree && ctx.workspace?.unavailable) state.worktreeRestoreFailed = ctx.workspace.path || 'unavailable';
      else state.worktreeRestoreFailed = '';
      if (state.workspaceSwitching) state.workspaceSwitching = false;
      syncSeatLockStates();
    }
    const latestSeats = {};
    for (const turn of thread.turns || []) {
      for (const s of turn.seats || []) {
        if (s.role && s.route && s.route !== 'sim:offline') {
          latestSeats[s.role] = s;
        }
      }
    }
    for (const [r, st] of Object.entries(latestSeats)) {
      if (state.seatConfig[r] && ctx.models.some(m => m.route === st.route)) {
        state.seatConfig[r] = { route: st.route, model: st.model || '', effort: st.effort || '' };
        state.paneUI[r]?.syncControls();
      }
    }
    for (const turn of thread.turns || []) {
      state.lastRunId = turn.run_id;
      if (turn.pack_id && turn.run_id) state.sealedPacksByRun.set(turn.run_id, turn.pack_id);
      if (turn.prompt) pushHistoryEntry(state, turn.prompt);
      if (turn.envelopes?.length) state.currentEnvelopes.push(...turn.envelopes);
      for (const s of turn.seats || []) {
        if (!state.paneUI[s.role]) continue;
        appendUserBubble(state.paneUI, s.role, s.prompt || turn.prompt, s.prompt ? [] : (turn.files || []));
        const blk = createAssistantBlock(state.paneUI, s.role);
        blk.mdBody.classList.remove('is-streaming');
        if (s.reasoning) {
          blk.reasoning = s.reasoning;
          renderReasonTrace(blk, { hasAnswer: Boolean(s.output), isLive: false });
        }
        renderMarkdown(blk.mdBody, s.output || '');
        if (s.error) blk.mdBody.append(el('div', 'pane-error', s.error));
        state.paneUI[s.role].lastText = s.output || '';
        state.paneUI[s.role].lastCompletedRunId = turn.run_id || '';
        const sec = ((s.elapsed_ms || 0) / 1000).toFixed(1) + 's';
        state.paneUI[s.role].statusBadge.textContent = sec;
        state.paneUI[s.role].statusBadge.className = 'pane-timer ' + (s.status === 'error' ? 'is-err' : 'is-done');
        if (s.status === 'done' && s.elapsed_ms > 0) {
          blk.workedFoot.textContent = `Worked for ${sec}`;
          blk.workedFoot.hidden = false;
        }
      }
      for (const c of turn.critiques || []) {
        if (!state.paneUI[c.role]) continue;
        const cb = createAssistantBlock(state.paneUI, c.role, t('第二阶 · 全员多向交叉质询', 'Phase 2 · Multi-Seat Critique'), 'is-critique');
        cb.mdBody.classList.remove('is-streaming');
        renderMarkdown(cb.mdBody, c.output || '');
        if (c.error) cb.mdBody.append(el('div', 'pane-error', c.error));
        state.paneUI[c.role].lastText = c.output || state.paneUI[c.role].lastText;
      }
      if (turn.synthesis) {
        const sb = createAssistantBlock(state.paneUI, 'lead', t('第三阶 · 无异议综合定盘', 'Phase 3 · Converged Synthesis'), 'is-synthesis');
        sb.mdBody.classList.remove('is-streaming');
        renderMarkdown(sb.mdBody, turn.synthesis);
        state.paneUI.lead.lastText = turn.synthesis;
      }
      if (turn.synthesis_sha256_16 || turn.votes?.length) {
        renderVoteStrip(state.paneUI, turn.synthesis_sha256_16, turn.votes || []);
      }
      updateLamp(turn.independence_grade || turn.grade);
    }
    for (const r of activeRoles()) {
      if (!state.paneUI[r].stream.children.length) renderPaneEmpty(r);
    }
    syncBusToCtx();
    lifecycle.update(thread.lifecycle || null);
    refreshQuotas();
    btnSeal.hidden = !state.lastRunId;
    btnExport.hidden = !state.lastRunId;
  }

  return {
    abortAllStreams,
    tryHandleLocalCommand,
    startStream,
    runSeal,
    exportMarkdown,
    runDemo,
    newThread,
    loadThread
  };
}
