import { action, api, el, icon, localize, notify, t } from './api.js';
import { ledgerSummary } from './pane_metrics.js';

export function createLifecycleController({
  getThreadId,
  setThreadId,
  getGeneration,
  getWorktree,
  isStreaming,
  getInputText,
  getLeadSeat,
  getPureCollab,
  onRunStep,
  onRefreshThreads,
  onLifecycleChange,
  onStepClosed,
  onClosingChange
}) {
  let state = null;
  let closingStep = false;

  const stepsPanel = el('div', 'step-decomp-bar');
  const ledgerPanel = el('div', 'step-decomp-bar');
  ledgerPanel.setAttribute('role', 'status');
  const stepBar = el('div', '', stepsPanel, ledgerPanel);
  stepsPanel.hidden = ledgerPanel.hidden = true;
  let ledgerSeq = 0;

  async function refreshLedger() {
    const tid = getThreadId();
    if (!tid) return;
    const seq = ++ledgerSeq;
    const gen = getGeneration?.();
    const data = await api('/ledger/unclosed?thread_id=' + encodeURIComponent(tid)).catch(() => null);
    if (seq !== ledgerSeq || gen !== getGeneration?.() || tid !== getThreadId()) return;
    ledgerPanel.hidden = data?.status === 'inactive';
    if (ledgerPanel.hidden) return;
    const refresh = action('', refreshLedger, 'icon-btn btn-xs', 'refresh');
    const label = ['刷新合议状态', 'Refresh consensus status'];
    localize(refresh, 'aria-label', label);
    localize(refresh, 'title', label);
    ledgerPanel.replaceChildren(ledgerSummary(data), refresh);
  }

  const decomposeBtn = el('button', 'tool-btn', icon('layers'), el('span', '', ['分步', 'Steps']));
  decomposeBtn.type = 'button';
  localize(
    decomposeBtn,
    'title',
    [
      '将复杂大任务自动拆分为 3–5 个顺序子步骤：每步收口自动为各审席执行单席软清屏（保留滚屏），主写席达 60% 自动压缩',
      'Split a large task into 3–5 steps. Each step ends with a deputy seat context reset (scrollback kept) and Lead compaction at 60%'
    ]
  );

  function renderStepBar() {
    const steps = state?.steps || [];
    if (!steps.length) {
      stepsPanel.hidden = true;
      stepsPanel.replaceChildren();
      return;
    }
    stepsPanel.hidden = false;
    const active = steps.find(s => s.status === 'active') || steps.find(s => s.status === 'pending');
    const doneCount = steps.filter(s => s.status === 'done').length;

    const chips = el('div', 'step-decomp-chips',
      ...steps.map(st => {
        const tag = el(
          'span',
          'step-decomp-chip is-' + st.status,
          `${st.status === 'done' ? '✓ ' : ''}${st.index}. ${st.title}`
        );
        tag.title = st.objective + (st.sha256_16 ? ` [sha256_16=${st.sha256_16}]` : '');
        return tag;
      })
    );

    const actions = el('div', 'step-decomp-actions');
    if (active) {
      const runStepBtn = el('button', 'tool-btn is-accent', icon('play'),
        el('span', '', [`执行第 ${active.index} 步`, `Run Step ${active.index}`]));
      runStepBtn.type = 'button';
      runStepBtn.disabled = closingStep;
      runStepBtn.onclick = () => {
        if (closingStep || isStreaming()) return;
        const stepPrompt = t(
          `【分步任务 第 ${active.index}/${steps.length} 步 — ${active.title}】\n目标与验收标准：${active.objective}`,
          `[Step ${active.index}/${steps.length} — ${active.title}]\nObjective & acceptance: ${active.objective}`
        );
        onRunStep(stepPrompt);
      };

      const closeStepBtn = el('button', 'tool-btn', icon('check'),
        el('span', '', ['收口清屏进下一步', 'Close & Reset Deputies']));
      closeStepBtn.type = 'button';
      closeStepBtn.disabled = closingStep;
      localize(closeStepBtn, 'title', [
        '封印本步 sha256_16 交接单，为各审席执行单席软清屏（保留滚屏），主写席达 60% 自动压缩并推进下一步',
        'Seal the sha256_16 handoff, run a deputy seat context reset (scrollback kept), compact Lead at 60%, and advance'
      ]);
      closeStepBtn.onclick = () => closeCurrentStep(false);
      actions.append(runStepBtn, closeStepBtn);
    } else {
      actions.append(el('span', 'step-decomp-done', [
        `✓ 已完成 ${doneCount}/${steps.length} 步`,
        `✓ ${doneCount}/${steps.length} steps completed`
      ]));
    }

    stepsPanel.replaceChildren(
      el('span', 'step-decomp-label', [
        `分步执行 (${doneCount}/${steps.length})`,
        `Steps (${doneCount}/${steps.length})`
      ]),
      chips,
      actions
    );
  }

  async function closeCurrentStep(forceCompact = false) {
    if (closingStep) return;
    if (isStreaming()) {
      notify(['任务在途流式执行中，严禁中途清屏压缩；请等本轮完成后收口', 'Cannot clear/compact mid-stream; wait until idle'], true);
      return;
    }
    const tid = getThreadId();
    if (!tid) return;
    const genAtStart = getGeneration ? getGeneration() : 0;
    const expectedSlices = state?.slices_closed || 0;
    closingStep = true;
    onClosingChange?.(true);
    renderStepBar();
    try {
      const res = await api('/lifecycle/close-step', {
        thread_id: tid,
        force_compact: forceCompact,
        expected_slices_closed: expectedSlices
      });
      if ((getGeneration && getGeneration() !== genAtStart) || getThreadId() !== tid) return;
      update(res.lifecycle);
      await onStepClosed?.(res.lifecycle, res.reset_roles, res.reset_turn_idx, { thread: res.thread || null, threadId: tid, gen: genAtStart });
      notify([
        '已完成本步收口：审席上下文已重置（历史保留仅供回看），并挂载 sha256_16 交接纪要',
        'Step closed: deputy contexts reset (history kept for review) with sealed sha256_16 handoff'
      ]);
    } catch (err) {
      if ((getGeneration && getGeneration() !== genAtStart) || getThreadId() !== tid) return;
      if (err.status === 409) {
        void refreshLedger();
        notify(['收步受阻 · ' + err.message, 'Close blocked · ' + err.message], true);
      } else {
        notify(err.translations || err.message, true);
      }
    } finally {
      closingStep = false;
      onClosingChange?.(false);
      renderStepBar();
    }
  }

  decomposeBtn.onclick = async () => {
    if (isStreaming()) return;
    const prompt = getInputText().trim();
    if (!prompt) {
      notify(['请先在分屏输入框填写要拆解的大任务目标', 'Enter a large task in a pane prompt box first'], true);
      return;
    }
    const genAtStart = getGeneration ? getGeneration() : 0;
    decomposeBtn.disabled = true;
    notify(['正在由主写席将大任务拆解为高内聚顺序子步骤…', 'Decomposing large task into sequential steps…']);
    try {
      const lead = getLeadSeat();
      const res = await api('/decompose', {
        thread_id: getThreadId(),
        pure_collab: getPureCollab(),
        worktree: getWorktree ? getWorktree() : '',
        prompt,
        route: lead.route,
        model: lead.model || '',
        effort: lead.effort || '',
        locale: document.documentElement.lang
      });
      if (getGeneration && getGeneration() !== genAtStart) return;
      if (res.thread_id) {
        setThreadId(res.thread_id);
        onRefreshThreads?.(res.thread_id);
      }
      update(res.lifecycle);
      notify([
        `已拆解为 ${res.steps?.length || 0} 个子步骤，点击顶部“执行第 1 步”即可按序推进`,
        `Decomposed into ${res.steps?.length || 0} steps. Click "Run Step 1" above`
      ]);
    } catch (err) {
      notify(err.translations || err.message, true);
    } finally {
      decomposeBtn.disabled = false;
    }
  };

  function update(next) {
    state = next || null;
    ledgerPanel.hidden = true;
    void refreshLedger();
    renderStepBar();
    onLifecycleChange?.(state);
  }

  function reset() {
    state = null;
    ledgerSeq++;
    ledgerPanel.hidden = true;
    ledgerPanel.replaceChildren();
    renderStepBar();
    onLifecycleChange?.(null);
  }

  return { stepBar, decomposeBtn, update, reset, closeCurrentStep, isClosingStep: () => closingStep };
}
