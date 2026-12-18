import { api, apiStream } from '../api.js';
import { el, notify, sealReceipt } from '../dom.js';
import { t } from '../i18n.js';
import { renderMarkdown, renderReasonTrace } from '../markdown.js';
import { deriveMode } from '../utils/seats.js';

export function renderVoteStrip(container, sha16, votes, opts = {}) {
  const evasions = Array.isArray(opts.evasions) ? opts.evasions : [];
  const list = Array.isArray(votes) ? votes : [];
  const allAccept = list.length > 0 && list.every(v => v.verdict === 'ACCEPT' && v.blockers === 0);
  const okPass = opts.converged === true && opts.persisted !== false && evasions.length === 0 && allAccept;
  const label = opts.verdictLabel || (okPass ? t('已收敛通过', 'Converged') : t('复核未齐 / 未收敛', 'Incomplete review'));

  const strip = el('div', 'vote-strip ' + (okPass ? 'is-pass' : 'is-warn'),
    el('strong', '', label),
    sha16 ? el('code', 'text-xs mono', sha16) : null,
    ...list.map(v => el('span', 'badge',
      `${v.label || v.role}: ${v.verdict}${v.blockers > 0 ? ` (${v.blockers})` : ''}`)));

  const existing = container.querySelector('.vote-strip.is-live-turn');
  if (existing) existing.remove();
  strip.classList.add('is-live-turn');
  container.append(strip);
}

export function createStreamController(store, { getPane, onOpenSeal }) {
  function ensureThreadId() {
    if (!store.state.activeThreadId) {
      const rnd = Math.random().toString(36).replace(/[^a-z0-9]/g, '').slice(0, 8);
      store.state.activeThreadId = 'th-' + rnd + Date.now().toString(36).slice(-5);
    }
    return store.state.activeThreadId;
  }

  async function clearSeat(role) {
    if (store.state.busyRoles.has(role)) {
      notify(['请先停止该席位再清空上下文', 'Stop this seat before clearing'], true);
      return;
    }
    const tid = store.state.activeThreadId;
    if (tid) {
      await api('/threads/clear-seat', { thread_id: tid, role });
    }
    const pane = getPane(role);
    pane?.appendResetDivider();
    notify(['已清空该席位上下文', 'Seat context cleared']);
  }

  async function stopSeat(role) {
    const info = store.state.busyRoles.get(role);
    if (!info) return;
    info.abort?.abort();
    await api('/stream/stop', {
      run_id: info.runId || store.state.lastRunId || '',
      role,
      exec_id: info.execId || ''
    }).catch(() => {});
  }

  async function sendPrompt({ prompt, targetSeats, pipeline = 'blind', files = [] }) {
    const text = (prompt || '').trim();
    if (!text) return;
    if (text === '/clear' && targetSeats.length === 1) {
      await clearSeat(targetSeats[0].role);
      return;
    }
    if (store.state.worktreeUnavailable) {
      notify(['原绑定目录不可用，请先重新选择项目目录', 'Bound workspace is unavailable; rebind first'], true);
      return;
    }
    const busyConflict = targetSeats.find(s => store.state.busyRoles.has(s.role));
    if (busyConflict) {
      notify(['目标席位正在运行中，请先等待或停止', 'Target seat is busy'], true);
      return;
    }

    store.recordCmd(text);
    const gen = store.state.threadGen;
    const tid = ensureThreadId();
    const abort = new AbortController();
    const startedAt = performance.now();
    let thisRunId = '';
    const activeBlocks = new Map(); // role -> { blk, execId, timer }
    const execBlocks = new Map(); // execId -> entry

    const openBlock = (role, phaseLabel = '', cls = '', execId = '') => {
      const pane = getPane(role);
      if (!pane) return null;
      const blk = pane.appendAssistantBlock(phaseLabel, cls);
      const timer = setInterval(() => {
        pane.setTimer(((performance.now() - startedAt) / 1000).toFixed(1) + 's', 'is-live');
      }, 120);
      const entry = { role, blk, execId, timer, raw: '', reasoning: '' };
      activeBlocks.set(role, entry);
      if (execId) execBlocks.set(execId, entry);
      store.state.busyRoles.set(role, { runId: thisRunId, execId, abort, startedAt });
      store.emit('busy');
      return entry;
    };

    for (const s of targetSeats) {
      const pane = getPane(s.role);
      pane?.appendUserMessage(text, files);
      openBlock(s.role);
    }

    const peerSeats = (targetSeats.length === 1 && store.state.activeSeats.length > 1)
      ? store.state.activeSeats.filter(s => s.role !== targetSeats[0].role && !store.state.busyRoles.has(s.role))
      : [];

    const effPerm = (store.state.permission === 'workspace' && !store.state.workspace?.path)
      ? 'read_only'
      : store.state.permission;

    const cleanupTimers = () => {
      for (const e of activeBlocks.values()) clearInterval(e.timer);
      for (const e of execBlocks.values()) clearInterval(e.timer);
    };

    const resolveEntry = ev => (ev.exec_id && execBlocks.get(ev.exec_id)) || activeBlocks.get(ev.role);

    try {
      await apiStream('/stream', {
        thread_id: tid,
        worktree: store.state.workspace?.path || '',
        prompt: text,
        mode: deriveMode(store.state.activeSeats.length),
        pipeline,
        permission: effPerm,
        redact: true,
        attach_diff: false,
        files,
        locale: document.documentElement.lang || 'zh-CN',
        seats: targetSeats,
        peer_seats: peerSeats
      }, {
        meta: info => {
          if (gen !== store.state.threadGen) return;
          if (info.thread_id) store.state.activeThreadId = info.thread_id;
          thisRunId = info.run_id || '';
          for (const [r, b] of store.state.busyRoles.entries()) {
            if (b.abort === abort) b.runId = thisRunId;
          }
          if (info.permission_downgraded) {
            notify(['同目录已有写任务在途，本轮已自动降级为只读', 'Downgraded to read-only due to concurrent write']);
          }
        },
        envelope: env => {
          if (gen !== store.state.threadGen) return;
          store.state.envelopes.push(env);
        },
        seat_start: ev => {
          if (gen !== store.state.threadGen) return;
          if (ev.phase === 'cross_exam') {
            openBlock(ev.role, t('交叉质询', 'Cross-examination'), 'is-critique', ev.exec_id || '');
          } else if (ev.phase === 'verdict') {
            const lbl = ev.round > 0
              ? t(`修订综合 (${ev.round})`, `Revised synthesis (${ev.round})`)
              : t('综合定盘草案', 'Synthesis draft');
            openBlock('lead', lbl, 'is-synthesis', ev.exec_id || '');
          } else if (ev.phase === 'peer') {
            const pane = getPane(ev.role);
            if (ev.prompt) pane?.appendUserMessage(ev.prompt, []);
            openBlock(ev.role, t('协同回复', 'Peer reply'), '', ev.exec_id || '');
          } else if (ev.exec_id && activeBlocks.has(ev.role)) {
            const entry = activeBlocks.get(ev.role);
            entry.execId = ev.exec_id;
            execBlocks.set(ev.exec_id, entry);
            const b = store.state.busyRoles.get(ev.role);
            if (b) b.execId = ev.exec_id;
          }
        },
        delta: ev => {
          if (gen !== store.state.threadGen) return;
          const entry = resolveEntry(ev);
          if (!entry) return;
          if (ev.reasoning) {
            entry.reasoning += ev.chunk;
            renderReasonTrace(entry.blk.reasonWrap, entry.reasoning, { hasAnswer: Boolean(entry.raw), isLive: true });
          } else {
            entry.raw += ev.chunk;
            renderReasonTrace(entry.blk.reasonWrap, entry.reasoning, { hasAnswer: true, isLive: true });
            renderMarkdown(entry.blk.mdBody, entry.raw);
          }
          getPane(ev.role)?.scrollToBottom();
        },
        seat_done: ev => {
          if (gen !== store.state.threadGen) return;
          const entry = resolveEntry(ev);
          if (!entry) return;
          clearInterval(entry.timer);
          const pane = getPane(ev.role);
          entry.blk.mdBody.classList.remove('is-streaming');
          if (entry.reasoning) renderReasonTrace(entry.blk.reasonWrap, entry.reasoning, { hasAnswer: Boolean(entry.raw), isLive: false });
          const sec = ((ev.elapsed_ms || 0) / 1000).toFixed(1) + 's';
          if (ev.status === 'error') {
            pane?.setTimer(t('失败 ', 'ERR ') + sec, 'is-err');
            entry.blk.mdBody.append(el('div', 'msg-error', ev.error || t('调用失败', 'Request failed')));
          } else if (ev.status === 'stopped') {
            pane?.setTimer(t('已停止 ', 'Stopped ') + sec, '');
          } else {
            pane?.setTimer(sec, '');
            const footText = ev.vote_status ? `${sec} · ${ev.vote_status}` : sec;
            entry.blk.foot.textContent = footText;
            entry.blk.foot.hidden = false;
          }
          const b = store.state.busyRoles.get(ev.role);
          if (b && b.abort === abort && (!b.execId || b.execId === ev.exec_id)) {
            store.state.busyRoles.delete(ev.role);
            store.emit('busy');
          }
          pane?.scrollToBottom();
        },
        votes: info => {
          if (gen !== store.state.threadGen) return;
          const leadPane = getPane('lead');
          if (!leadPane) return;
          renderVoteStrip(leadPane.inner, info.sha256_16, info.votes || [], {
            evasions: info.evasions || [],
            converged: info.converged === true,
            persisted: info.persisted !== false,
            verdictLabel: info.verdict_label || ''
          });
          leadPane.scrollToBottom();
        },
        lifecycle: lc => {
          if (gen !== store.state.threadGen) return;
          store.state.lifecycle = lc;
          store.emit('quotas');
        },
        error: ev => {
          if (gen !== store.state.threadGen) return;
          notify(ev?.message || t('执行出错', 'Stream error'), true);
        },
        done: async info => {
          if (gen !== store.state.threadGen) return;
          if (info.thread_id) store.state.activeThreadId = info.thread_id;
          if (info.run_id) store.state.lastRunId = info.run_id;
          await store.persistThreadSeats();
          const th = await api('/threads/get?id=' + encodeURIComponent(store.state.activeThreadId)).catch(() => null);
          if (th && gen === store.state.threadGen) store.state.activeThread = th;
          await store.refreshThreads();
          store.refreshQuotas();
        }
      }, abort.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err?.translations || err?.message || String(err), true);
    } finally {
      cleanupTimers();
      for (const [r, b] of [...store.state.busyRoles.entries()]) {
        if (b.abort === abort) store.state.busyRoles.delete(r);
      }
      store.emit('busy');
    }
  }

  async function runOfflineDemo() {
    const demoSeats = [
      { role: 'lead', route: 'sim:offline', model: 'offline', effort: '' },
      { role: 'deputy_a', route: 'sim:offline', model: 'offline', effort: '' }
    ];
    store.startNewThread(demoSeats);
    await new Promise(r => setTimeout(r, 40));
    await sendPrompt({
      prompt: t('离线演示：请两位席位对当前工作台做一次交叉盲审与定盘。', 'Offline demo: run a 2-seat cross-review and synthesis.'),
      targetSeats: demoSeats,
      pipeline: 'converge'
    });
  }

  async function sealCurrentRun() {
    const runId = store.state.lastRunId;
    if (!runId) {
      notify(['当前会话还没有可封存的运行记录', 'No completed run to seal yet'], true);
      return;
    }
    const pack = await api('/run/seal', { run_id: runId });
    await store.refreshHistory();
    notify(['已加盖 Ed25519 防篡改封条', 'Sealed with Ed25519']);
    onOpenSeal?.(sealReceipt(pack));
  }

  return { sendPrompt, stopSeat, clearSeat, runOfflineDemo, sealCurrentRun };
}
