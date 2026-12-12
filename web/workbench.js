import { action, api, check, el, field, icon, localize, receipt, t } from './api.js';

const roles = {
  author: ['主写席', 'Author'],
  reviewer_a: ['审席 A', 'Reviewer A'],
  reviewer_b: ['审席 B', 'Reviewer B'],
  blade: ['刀刃位', 'Challenger']
};

const provenance = {
  solo_draft: ['单席草稿，未经独立复核', 'Solo draft without independent review'],
  simulated: ['演练结果不构成独立复核', 'Simulation does not establish independence'],
  incomplete: ['部分席位未完成，不能封存', 'Incomplete run. Sealing is unavailable.'],
  unverified_route: ['路由身份未核实', 'Route identity unverified'],
  self_review_blocked: ['已阻止自审', 'Self-review blocked'],
  assisted_review: ['仅作辅助审查', 'Assisted review only'],
  cross_vendor_eligible: ['满足跨厂编组条件', 'Eligible for cross-vendor review']
};

function routeStatus(seats) {
  if (seats.some(s => s.cost_class === 'metered')) return 'metered';
  return seats.some(s => s.cost_class === 'zero_local') ? 'local' : 'simulated';
}

function seatPlan(s) {
  const metered = s.cost_class === 'metered';
  return el('div', 'row seat-plan',
    el('strong', '', roles[s.role]), el('code', '', s.route), s.model,
    el('span', 'muted', s.host || ['无目标主机', 'No host']),
    el('code', metered ? 'badge warn' : 'badge', s.cost_class),
    metered ? el('code', '', '$' + (s.budget_micro_usd / 1e6).toFixed(6)) : null);
}

function diff(before, after) {
  if (before === after) return el('pre', '', after);
  let left = 0, right = 0;
  while (before[left] === after[left]) left++;
  while (right < Math.min(before.length, after.length) - left &&
    before.at(-right - 1) === after.at(-right - 1)) right++;
  const end = after.length - right;
  return el('pre', '', after.slice(0, left), el('mark', '', after.slice(left, end)), after.slice(end));
}

function confirmation(card, original, clock, commit, cancel) {
  const prefixed = card.seats.filter(s => s.prompt_prefix);
  const status = card.changed ? ['已脱敏或规范化', 'Redacted or normalized'] : ['无改动', 'Unchanged'];
  return el('article', 'panel stack preview',
    el('div', 'row spread', el('h2', '', ['核对发送内容', 'Review before sending']),
      el('span', 'row mono', icon('clock'), clock)),
    ...card.seats.map(seatPlan),
    card.budget_notice ? el('p', 'warn', [
      '计量席位按 4352 个输入和 1024 个输出 token 本地预留，实际费用可能更高。',
      card.budget_notice]) : null,
    el('div', 'row', el('strong', '', ['发送净稿', 'Sanitized prompt']), el('span', 'badge', status)),
    diff(original, card.redacted_prompt),
    el('code', 'muted', 'SHA-256  ' + card.prompt_sha256),
    prefixed.length ? el('details', '',
      el('summary', '', ['逐席附加前缀与发送摘要', 'Seat prefixes and outbound digests']),
      ...prefixed.map(s => el('div', 'stack', el('strong', '', roles[s.role]),
        el('pre', '', s.prompt_prefix), el('code', '', 'SHA-256  ' + s.outbound_sha256)))) : null,
    el('div', 'row spread', el('div', 'row',
      el('code', '', 'official_pass: ' + card.official_pass),
      card.transcript ? ['写入加密会话', 'Save encrypted transcript'] : ['不保存会话', 'Transcript off']),
      el('div', 'row', cancel, commit)));
}

function resultCard(s) {
  return el('article', 'panel stack' + (s.role === 'blade' ? ' blade' : ''),
    el('div', 'row spread', el('h3', '', roles[s.role]),
      el('code', s.phase === 'receipt' ? 'badge good' : 'badge warn', s.phase)),
    el('code', 'muted', s.route + ' · ' + s.model),
    el('pre', '', s.output || ['没有可展示的输出', 'No output available']),
    s.route.startsWith('api:') ? el('small', 'muted', s.cost_known
      ? '$' + (s.spent_micro_usd / 1e6).toFixed(6) : ['费用未知', 'Cost unknown']) : null);
}

function renderRun(output, result, seal) {
  const grade = result.independence_grade;
  const banner = el('div', 'row spread provenance',
    el('div', 'row', icon('shield'), el('strong', '', provenance[grade] || grade),
      el('code', 'badge', grade), el('code', 'muted', 'official_pass: ' + result.official_pass)),
    result.transcript_persisted ? el('span', 'good', ['已写入加密会话', 'Encrypted transcript saved']) : null);
  const footer = el('div', 'row spread', el('code', 'muted', result.run_id));
  if (result.complete) {
    footer.append(action(['一键封存为本地证据包', 'Seal as local evidence'],
      () => seal(result.run_id, footer), 'primary', 'box'));
  }
  const canvas = el('div', result.seats.length > 1 ? 'grid canvas multi' : 'grid canvas',
    ...result.seats.map(resultCard));
  output.replaceChildren(banner, canvas, footer);
  if (result.warning) banner.append(el('p', 'warn', [
    '运行已结束，会话未保存。请勿为重试保存而再次发送。', result.warning]));
}

function cleanView(result, adopt) {
  return el('article', 'panel stack',
    el('div', 'row spread', el('h2', '', ['脱敏检查', 'Redaction check']),
      el('div', 'row', ['敏感值', 'Secrets'], String(result.counts.secrets),
        ['路径', 'Paths'], String(result.counts.paths))),
    el('pre', '', result.redacted),
    result.changed ? action(['采用净稿', 'Use redacted text'], adopt, 'accent')
      : el('span', 'good', ['文本未改动', 'Text unchanged']));
}

function checkbox() {
  const control = el('input', '');
  control.type = 'checkbox';
  return control;
}

function composer(routes, invalidate) {
  let multiple = false;
  const prompt = el('textarea', '');
  Object.assign(prompt, { id: 'prompt', autocomplete: 'off', spellcheck: false, rows: 5 });
  localize(prompt, 'placeholder', ['输入任务或粘贴待审内容，请勿输入真实密钥…',
    'Describe a task or paste a brief. Leave out real keys…']);
  localize(prompt, 'aria-label', ['任务', 'Task']);
  const transcript = checkbox();
  const extra = checkbox();
  const blade = check(['+1 第 4 刀刃位', '+1 Fourth seat'], extra);
  const selectors = Object.values(roles).map(role => {
    const select = el('select', '', ...routes.map(route => el('option', '', route)));
    return { select, label: field(role, select) };
  });
  const pickers = el('div', 'grid seat-pickers', ...selectors.map(s => s.label));
  const solo = action(['单席', 'Solo'], () => mode(false), '', 'person');
  const multi = action(['多席', 'Multi-Seat'], () => mode(true), '', 'group');
  const editor = el('fieldset', 'panel stack composer', prompt,
    el('div', 'row spread', el('div', 'segmented', solo, multi),
      el('div', 'row', blade, check(['写入加密本地会话', 'Save encrypted local transcript'], transcript))),
    pickers);
  function mode(enabled) {
    multiple = enabled;
    for (const button of [solo, multi]) {
      const active = enabled === (button === multi);
      button.classList.toggle('active', active);
      button.setAttribute('aria-pressed', String(active));
    }
    blade.hidden = !enabled;
    pickers.classList.toggle('multi', enabled);
    const count = enabled ? 3 + Number(extra.checked) : 1;
    selectors.forEach(({ label }, i) => { label.hidden = i >= count; });
    invalidate();
  }

  editor.addEventListener('input', invalidate);
  editor.addEventListener('change', event => {
    if (event.target === extra) mode(multiple);
    else invalidate();
  });
  mode(false);
  return { editor, prompt, selectors, transcript };
}

function addActions(routes, controls, start, preview, inspect) {
  const { editor, prompt, selectors } = controls;
  const demo = action(['一键离线演练 · sim:offline', 'Try offline · sim:offline'], () => {
    selectors.forEach(({ select }) => { select.value = 'sim:offline'; });
    if (!prompt.value.trim()) prompt.value = t('审查发布计划中的回滚步骤。', 'Review the rollback steps in the release plan.');
    return start(preview);
  }, 'accent', 'play');
  demo.hidden = routes.some(r => r.startsWith('api:')) || !routes.includes('sim:offline');
  editor.append(el('div', 'row spread run-actions', demo, el('div', 'row',
    action(['仅脱敏检查', 'Check redaction only'], () => start(inspect), '', 'scan'),
    action(['预览并确认发送', 'Preview before sending'], () => start(preview), 'primary', 'arrow'))));
}

export function workbench(root, ctx) {
  const routes = [...new Set(ctx.catalog.routes.filter(r => r.runnable).map(r => r.route))];
  const review = el('div', 'stack');
  const output = el('div', 'stack');
  let timer, controls;

  function invalidate() {
    clearInterval(timer);
    review.replaceChildren();
    if (!controls) return ctx.status('idle');
    const active = controls.selectors.filter(s => !s.label.hidden).map(s => s.select.value);
    ctx.status(routeStatus(ctx.catalog.routes.filter(r => active.includes(r.route))));
  }

  controls = composer(routes, invalidate);
  const { editor, prompt, selectors, transcript } = controls;

  async function locked(operation) {
    editor.disabled = true;
    output.inert = review.inert = true;
    try {
      return await operation();
    } finally {
      editor.disabled = false;
      output.inert = review.inert = false;
    }
  }

  function seal(run_id, footer) {
    return locked(async () => {
      footer.replaceWith(receipt(await api('/run/seal', { run_id })));
      await ctx.refresh();
    });
  }

  async function run(input, card) {
    clearInterval(timer);
    output.replaceChildren();
    review.replaceChildren(el('p', 'muted', ['运行中…', 'Running…']));
    try {
      const result = await api('/run/commit', { ...input, preview_id: card.preview_id, confirm: true });
      renderRun(output, result, seal);
      output.scrollIntoView({ block: 'nearest' });
    } finally {
      invalidate();
      await ctx.refresh();
    }
  }

  async function preview() {
    const seats = selectors.filter(s => !s.label.hidden).map(s => ({ route: s.select.value }));
    const input = { seats, prompt: prompt.value, transcript: transcript.checked };
    const card = await api('/run/preview', input);
    const clock = el('span', '');
    const commit = action(['确认并运行', 'Confirm and run'],
      () => locked(() => run(input, card)), 'primary', 'play');
    const cancel = action(['取消', 'Cancel'], invalidate, 'quiet');
    review.replaceChildren(confirmation(card, input.prompt, clock, commit, cancel));
    const update = () => {
      const seconds = Math.ceil((Date.parse(card.expires_at) - Date.now()) / 1000);
      if (seconds > 0) return clock.textContent = seconds + ' s';
      invalidate();
      review.append(el('p', 'warn', ['确认已过期，请重新预览。', 'Confirmation expired. Preview again.']));
    };
    timer = setInterval(update, 1000);
    update();
  }

  async function inspect() {
    const result = await api('/redact', { text: prompt.value });
    review.replaceChildren(cleanView(result, () => {
      prompt.value = result.redacted;
      invalidate();
      prompt.focus();
    }));
  }

  function start(operation) {
    invalidate();
    if (!prompt.value.trim()) {
      prompt.focus();
      throw new Error(t('请输入任务。', 'Enter a task.'));
    }
    return locked(async () => {
      await operation();
      review.scrollIntoView({ block: 'nearest' });
    });
  }

  addActions(routes, controls, start, preview, inspect);
  root.append(el('h1', '', ['你要验证或审查什么任务？', 'What are you working on?']), editor, review, output);
}
