import { api, el, icon, localize, notify, t } from './api.js';

export function createLifecycleController({
  getThreadId,
  setThreadId,
  isStreaming,
  getInputText,
  getLeadSeat,
  onRunStep,
  onRefreshThreads
}) {
  let state = null;

  const pill = el('button', 'tool-btn lifecycle-pill');
  pill.type = 'button';
  pill.hidden = true;

  const stepBar = el('div', 'step-decomp-bar');
  stepBar.hidden = true;

  const decomposeBtn = el('button', 'chip-toggle', icon('layers'), el('span', '', ['大任务分步', 'Decompose']));
  decomposeBtn.type = 'button';
  localize(
    decomposeBtn,
    'title',
    [
      '把复杂大任务自动拆为 3–5 个顺序子步骤：每步收口自动给两个审席清屏重置(/new)，主写席满 60% 自动压缩',
      'Auto-split large task into sequential steps with post-step deputy /new reset and 60% Lead compaction'
    ]
  );

  function renderPill() {
    if (!state || (!state.lead_tokens && !state.slices_closed && !(state.steps && state.steps.length))) {
      pill.hidden = true;
      return;
    }
    pill.hidden = false;
    const pct = state.lead_pct || 0;
    const clears = Math.max(state.deputy_a_clears || 0, state.deputy_b_clears || 0);
    const warn = pct >= 55;
    pill.className = 'tool-btn lifecycle-pill' + (warn ? ' is-warn' : '');
    pill.replaceChildren(
      el('span', 'lc-dot' + (warn ? ' is-warn' : '')),
      el('span', 'mono-xs', [
        `主 ${pct}%/60% · 审清屏 ${clears}`,
        `Lead ${pct}%/60% · Clears ${clears}`
      ])
    );
    const tipZh =
      `三席上下文生命周期治理（空闲态点击可手动收口当前步并清屏副席）：\n` +
      `• 主写席水位：${pct}%（满 60% 于单步收口后自动压缩，已压缩 ${state.lead_compactions || 0} 次）\n` +
      `• 审席 A 倍率：${state.deputy_a_mult || 1}x · 审席 B 倍率：${state.deputy_b_mult || 1}x（>=3x 或每步定盘收口自动清屏重置 /new，已清屏 ${clears} 次）` +
      (state.latest_handoff_sha256_16 ? `\n• 最新收口交接指纹：${state.latest_handoff_sha256_16}` : '');
    const tipEn =
      `Context Lifecycle (click when idle to close current slice & reset deputies):\n` +
      `• Lead context: ${pct}% (auto-compacts >=60% on slice close, compactions: ${state.lead_compactions || 0})\n` +
      `• Deputy A: ${state.deputy_a_mult || 1}x · Deputy B: ${state.deputy_b_mult || 1}x (auto /new reset >=3x or on slice close, clears: ${clears})`;
    pill.title = t(tipZh, tipEn);
  }

  function renderStepBar() {
    const steps = state?.steps || [];
    if (!steps.length) {
      stepBar.hidden = true;
      stepBar.replaceChildren();
      return;
    }
    stepBar.hidden = false;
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
      runStepBtn.onclick = () => {
        if (isStreaming()) return;
        const stepPrompt = t(
          `【分步任务 第 ${active.index}/${steps.length} 步 — ${active.title}】\n目标与验收标准：${active.objective}`,
          `[Step ${active.index}/${steps.length} — ${active.title}]\nObjective & acceptance: ${active.objective}`
        );
        onRunStep(stepPrompt);
      };

      const closeStepBtn = el('button', 'tool-btn', icon('check'),
        el('span', '', ['收口清屏进下一步', 'Close & Reset Deputies']));
      closeStepBtn.type = 'button';
      localize(closeStepBtn, 'title', [
        '封印本步 sha256_16 交接单，给两个审席清屏重置(/new)，满 60% 自动压缩主写席并推进下一步',
        'Seal sha256_16 handoff, reset deputy sessions (/new), compact Lead if >=60%, and advance step'
      ]);
      closeStepBtn.onclick = () => closeCurrentStep(false);
      actions.append(runStepBtn, closeStepBtn);
    } else {
      actions.append(el('span', 'step-decomp-done', [
        `✓ 全部 ${doneCount}/${steps.length} 步已收口清零`,
        `✓ All ${doneCount}/${steps.length} steps closed`
      ]));
    }

    stepBar.replaceChildren(
      el('span', 'step-decomp-label', [
        `分步拆刀 (${doneCount}/${steps.length})`,
        `Steps (${doneCount}/${steps.length})`
      ]),
      chips,
      actions
    );
  }

  async function closeCurrentStep(forceCompact = false) {
    if (isStreaming()) {
      notify(['任务在途流式执行中，严禁中途清屏压缩；请等本轮完成后收口', 'Cannot clear/compact mid-stream; wait until idle'], true);
      return;
    }
    const tid = getThreadId();
    if (!tid) return;
    try {
      const res = await api('/lifecycle/close-step', { thread_id: tid, force_compact: forceCompact });
      update(res.lifecycle);
      notify([
        '已完成本步收口：两个审席已清屏重置(/new)，并挂载 sha256_16 交接纪要',
        'Step closed: deputy sessions reset (/new) with sealed sha256_16 handoff'
      ]);
    } catch (err) {
      notify(err.translations || err.message, true);
    }
  }

  pill.onclick = () => closeCurrentStep(false);

  decomposeBtn.onclick = async () => {
    if (isStreaming()) return;
    const prompt = getInputText().trim();
    if (!prompt) {
      notify(['请先在输入框填写要拆解的大任务目标', 'Enter a large task in the prompt box first'], true);
      return;
    }
    decomposeBtn.disabled = true;
    notify(['正在由主写席将大任务拆解为高内聚顺序子步骤…', 'Decomposing large task into sequential steps…']);
    try {
      const lead = getLeadSeat();
      const res = await api('/decompose', {
        thread_id: getThreadId(),
        prompt,
        route: lead.route,
        model: lead.model || '',
        effort: lead.effort || '',
        locale: document.documentElement.lang
      });
      if (res.thread_id) {
        setThreadId(res.thread_id);
        onRefreshThreads?.(res.thread_id);
      }
      update(res.lifecycle);
      notify([
        `已拆解为 ${res.steps?.length || 0} 个子步骤，点顶部“执行第 1 步”即可逐刀推进`,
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
    renderPill();
    renderStepBar();
  }

  function reset() {
    state = null;
    renderPill();
    renderStepBar();
  }

  return { pill, stepBar, decomposeBtn, update, reset, closeCurrentStep };
}
