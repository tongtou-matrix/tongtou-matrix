import { installationActions } from './connect.js';
import { el, icon, localize } from './api.js';
import { canSubmitModel, pickDefaults, defaultVariantFor, evaluateClientHeterogeneity, modelBadge } from './pane_helpers.js';
import { SEAT_SPECS } from './welcome.js';

const trio = SEAT_SPECS.slice(0, 3);
// Keep the command entirely independent of editable labels, paths and model IDs.
// These are the seven CLIs accepted by trioSeatCommand in cmd_trio.go.
const terminalRoutes = new Set(['agy', 'grok', 'codex', 'claude', 'gemini', 'qwen', 'kimi'].map(cli => 'cli:' + cli));

// Match noReadOnlyCLI: these CLIs require a writable session.
const requiresWrite = new Set(['cli:gemini', 'cli:kimi', 'cli:qwen']);

function choices(models, terminal) {
  return models.filter(m => m.group !== 'simulated' && canSubmitModel(m) &&
    (terminal ? m.group === 'cli' && terminalRoutes.has(m.route) : !requiresWrite.has(m.route)));
}

function config(model, terminal) {
  const route = model?.route || '';
  // Terminal Trio pins AGY to Gemini, independently of the Web variant.
  if (terminal) return { route, model: route === 'cli:agy' ? 'gemini-4-neon' : '' };
  return { route, ...defaultVariantFor(model) };
}

export function initialSeats(models, seatConfig, terminal, locked) {
  const defaults = pickDefaults(models);
  return trio.map(({role}) => {
    const current = seatConfig[role] || defaults[role];
    return {role, ...(terminal ? config(current, true) : current)};
  });
}

export function soloChoices(models) {
  return choices(models, false).filter(m => m.group === 'cli' && m.route !== 'cli:agy-claude' && m.provider_trust !== 'unverified_relay');
}

export function lineupCheck(draft, models) {
  const { seats, terminal } = draft;
  const available = choices(models, terminal);
  if (!terminal && seats.some(s => requiresWrite.has(s.route))) {
    return { allowed: false, conflictingRoles: new Set(seats.filter(s => requiresWrite.has(s.route)).map(s => s.role)),
      reasonZH: '只读模式不支持该 CLI，请选择其他通道。', reasonEN: 'Choose a route that supports read-only mode.' };
  }
  const missing = seats.filter(s => !available.some(m => m.route === s.route));
  if (missing.length || seats.length !== trio.length || !trio.every(role => seats.some(s => s.role === role.role))) {
    return { allowed: false, conflictingRoles: new Set(missing.map(s => s.role)),
      reasonZH: '请选择三个可用的不同厂商通道。', reasonEN: 'Select three available routes from distinct vendors.' };
  }
  const result = evaluateClientHeterogeneity(seats, models);
  return { ...result, allowed: result.allowed && result.grade === 'cross_vendor_independent' };
}

export function terminalCommand(seats) {
  if (seats.length !== 3 || !seats.every(s => terminalRoutes.has(s.route))) return '';
  const [lead, a, b] = seats.map(s => s.route.slice(4));
  return `tongtou trio --lead ${lead} --deputy-a ${a} --deputy-b ${b}`;
}

export function modeStep(draft, choose) {
  function option(terminal, glyph, title, caption) {
    const button = el('button', 'ob-mode', icon(glyph),
      el('span', '', el('strong', '', title), el('small', '', caption)), icon('check'));
    button.type = 'button';
    button.dataset.mode = terminal ? 'terminal' : 'web';
    button.setAttribute('aria-pressed', String(draft.terminal === terminal));
    button.onclick = () => choose(terminal);
    return button;
  }
  return el('div', 'ob-stack',
    option(false, 'columns', ['Web 工作台', 'Web Workbench'], ['在浏览器中并排协作', 'Work side by side in this browser']),
    option(true, 'box', ['终端三席', 'Terminal Trio'], ['生成本地启动命令', 'Prepare a local launch command']));
}

export function cliStep(models, rescan) {
  const clis = models.filter(m => m.group === 'cli');
  const rows = clis.map(m => {
    const badge = modelBadge(m);
    return el('div', 'stack-xs', el('div', 'ob-line', el('strong', '', m.label || m.route),
      el('span', 'ob-health is-' + badge.state, badge.mark + ' ', badge.text)), installationActions(m, rescan));
  });
  const button = el('button', 'btn-ghost btn-sm ob-rescan', icon('refresh'), ['重新检测 CLI', 'Re-scan CLIs']);
  button.type = 'button';
  button.onclick = rescan;
  return el('div', 'ob-stack', rows.length ? el('div', 'ob-list', ...rows) :
    el('span', '', ['未发现官方 CLI', 'No official CLIs found']),
    el('div', 'ob-line', el('span', '', ['仅检查本机安装', 'Local installation check only']), button));
}

export function lineupStep(draft, models, validate, startSolo) {
  const locked = draft.locked && !draft.terminal;
  const available = choices(models, draft.terminal);
  const rows = draft.seats.map((seat, index) => {
    const select = el('select', 'select-sm');
    select.dataset.role = seat.role;
    select.disabled = locked;
    const options = available.map(m => Object.assign(el('option', '', m.label || m.route), { value: m.route }));
    if (!available.some(m => m.route === seat.route)) {
      options.unshift(Object.assign(el('option', '', seat.route || ['选择通道', 'Select route']), { value: seat.route, disabled: true }));
    }
    select.append(...options);
    select.value = seat.route;
    select.onchange = () => {
      const model = available.find(m => m.route === select.value);
      draft.seats[index] = { role: seat.role, ...config(model, draft.terminal) };
      validate();
    };
    return el('label', 'ob-seat', el('span', '', trio[index].short), select);
  });
  const buttons = locked || draft.terminal ? [] : soloChoices(models).map(m => {
    const button = el('button', 'btn-primary ob-solo', m.label, ' · ', ['单席直聊', 'Solo chat']);
    button.dataset.route = m.route;
    button.type = 'button';
    button.onclick = () => startSolo(config(m, false));
    return button;
  });
  return el('div', 'ob-stack', buttons.length > 0 && el('small', '',
    ['单席直聊只读，不计独立评审票。', 'Read-only solo chat casts no independent review vote.']),
    ...buttons, ...rows, locked && el('small', '',
    ['当前会话沿用原阵容。可在席位标题栏换席。', 'Current thread lineup. Switch seats in the pane headers.']));
}

export function safetyStep(draft) {
  if (draft.terminal) {
    return el('div', 'ob-stack', el('strong', 'ob-note', icon('shield'), ['保留 CLI 审批', 'Keep CLI approvals']),
      el('span', '', ['Web 纯净协作和只读设置不随命令传递。请在终端核对各席权限。',
        'Web-only Pure Collaboration and read-only settings stay here. Check permissions in each CLI.']));
  }
  const pure = el('input');
  pure.type = 'checkbox';
  pure.id = 'ob-pure';
  pure.checked = draft.pure;
  pure.onchange = () => { draft.pure = pure.checked; };
  return el('div', 'ob-stack',
    el('strong', 'ob-note', icon('lock'), ['以只读模式开始', 'Start in read-only mode']),
    el('label', 'ob-note', pure, ['纯净协作', 'Pure Collaboration']),
    el('small', '', ['仅影响本会话后续 CLI 请求。无法隔离本地人设时，仅附加中性提示。',
      'Applies to future CLI requests in this thread. Where isolation is unavailable, only a neutral prompt is added.']));
}

function workspaceInfo(ws) {
  if (ws.unavailable) return el('span', 'bad', ['目录不可用', 'Folder unavailable']);
  if (!ws.path_id) return el('span', '', ['未绑定目录', 'No folder selected']);
  return el('div', 'ob-note', icon(ws.is_git ? 'git' : 'folder'),
    el('strong', '', ws.name || ws.path_id),
    el('span', '', ws.is_git ? 'Git · ' + (ws.branch || 'HEAD') : ['未检测到 Git', 'Git not detected']));
}

export function workspaceStep(draft, inspect, validate) {
  const path = el('input', 'input-sm ob-path');
  path.autocomplete = 'off';
  path.spellcheck = false;
  localize(path, 'placeholder', ['项目目录路径', 'Project folder path']);
  localize(path, 'aria-label', ['项目目录路径', 'Project folder path']);
  const check = el('button', 'btn-ghost ob-check', icon('git'), ['检查', 'Check']);
  check.type = 'button';
  check.disabled = true;
  path.oninput = () => {
    draft.unchecked = Boolean(path.value.trim());
    check.disabled = !draft.unchecked;
    validate();
  };
  check.onclick = () => inspect(path.value.trim());
  path.onkeydown = e => { if (e.key === 'Enter' && !e.isComposing) check.click(); };
  return el('div', 'ob-stack', workspaceInfo(draft.workspace),
    !(draft.locked && !draft.terminal) && el('div', 'ob-path-row', path, check));
}

export function readyStep(draft, models) {
  const labels = draft.seats.map(s => models.find(m => m.route === s.route)?.label || s.route);
  const mode = draft.terminal ? ['终端三席', 'Terminal Trio'] : ['Web 工作台 · 只读', 'Web Workbench · Read-only'];
  return el('div', 'ob-stack', el('strong', '', mode),
    el('span', '', labels.join('  ·  ')), workspaceInfo(draft.workspace),
    !draft.terminal && draft.pure && el('div', 'ob-note', icon('sparkles'), ['纯净协作', 'Pure Collaboration']),
    draft.terminal && el('small', '', ['在项目目录中运行（需要 tmux）', 'Run in the project folder with tmux installed']),
    draft.terminal && el('code', 'ob-command', terminalCommand(draft.seats)));
}
