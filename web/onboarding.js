import { api, el, icon, isExplicitNewTab, localize, notify, t } from './api.js';
import {
  cliStep, initialSeats, lineupCheck, lineupStep, modeStep, readyStep,
  safetyStep, terminalCommand, workspaceStep
} from './onboarding_steps.js';

const key = 'tongtou.onboarding.v1';
const label = ['入门向导', 'Setup wizard'];
const titles = [
  ['选择工作方式', 'Choose how to work'],
  ['本机官方 CLI', 'Local official CLIs'],
  ['三席 · 三家厂商', 'Three seats, three vendors'],
  ['协作与权限', 'Collaboration & permissions'],
  ['项目与 Git', 'Project & Git'],
  ['准备就绪', 'Ready to start']
];

function preference() {
  try { return localStorage.getItem(key); } catch { return null; }
}

export function installOnboarding(ctx, hooks) {
  const trigger = el('button', 'tool-btn', icon('play'));
  trigger.type = 'button';
  trigger.id = 'open-onboarding';
  localize(trigger, 'title', label);
  localize(trigger, 'aria-label', label);
  trigger.setAttribute('aria-haspopup', 'dialog');
  document.querySelector('.toolbar-right').append(trigger);
  trigger.onclick = () => new Onboarding(ctx, hooks).open();
  return () => {
    if (!isExplicitNewTab && !preference()) new Onboarding(ctx, hooks).open();
  };
}

function buildDialog() {
  const skip = el('button', 'icon-btn ob-skip', ['跳过', 'Skip']);
  const back = el('button', 'btn-ghost ob-back', ['上一步', 'Back']);
  const next = el('button', 'btn-primary ob-next');
  const progress = el('span', 'ob-progress');
  const title = el('h2');
  title.id = 'ob-title';
  title.tabIndex = -1;
  const body = el('div', 'ob-content');
  const warning = el('div', 'ob-warning');
  warning.setAttribute('role', 'alert');
  const dialog = el('dialog', 'ob-dialog',
    el('header', '', el('strong', '', label), progress, skip), title, body, warning,
    el('footer', '', back, next));
  dialog.id = 'onboarding';
  dialog.setAttribute('aria-labelledby', title.id);
  // Keep application shortcuts from changing context behind this native modal.
  dialog.onkeydown = event => event.stopPropagation();
  return { dialog, title, progress, skip, body, warning, back, next };
}

class Onboarding {
  constructor(ctx, hooks) {
    this.ctx = ctx;
    this.hooks = hooks;
    this.ui = buildDialog();
    this.request = new AbortController();
    this.step = 1;
    this.pending = false;
    this.wsSeq = ctx.curWsSeq();
    this.generation = hooks.state.threadGeneration;
    this.thread = hooks.state.currentThreadId;
    const terminal = preference() === 'terminal';
    const locked = Boolean(this.thread);
    this.draft = {
      terminal, locked, pure: hooks.state.pureCollab, workspace: ctx.workspace, unchecked: false,
      seats: initialSeats(ctx.models, hooks.state.seatConfig, terminal, locked)
    };
  }

  finish(complete = false) {
    const { draft } = this;
    const { dialog } = this.ui;
    if (complete || !preference()) {
      try { localStorage.setItem(key, complete ? (draft.terminal ? 'terminal' : 'web') : 'skipped'); } catch {}
    }
    this.request.abort();
    dialog.close();
    dialog.remove();
  }

  validate() {
    const { ctx, draft, step, pending } = this;
    const { body, warning, next } = this.ui;
    const check = lineupCheck(draft, ctx.models);
    const conflict = step >= 3 && !check.allowed;
    const unavailable = step >= 5 && (draft.unchecked || draft.workspace.unavailable ||
      (!draft.terminal && ctx.getLockedWorktree() && draft.workspace === ctx.workspace));
    next.disabled = Boolean(pending || conflict || unavailable);
    body.querySelectorAll('select[data-role]').forEach(select => {
      select.setAttribute('aria-invalid', String(check.conflictingRoles.has(select.dataset.role)));
    });
    warning.replaceChildren();
    if (conflict) warning.append(el('span', '', [check.reasonZH, check.reasonEN]));
    else if (unavailable) warning.append(el('span', '', ['请先检查项目目录。', 'Check the project folder first.']));
    return !conflict && !unavailable;
  }

  setPending(value) {
    const { body, back, next } = this.ui;
    this.pending = value;
    body.inert = value;
    back.disabled = value;
    next.setAttribute('aria-busy', String(value));
    this.validate();
  }

  async run(operation) {
    const { signal } = this.request;
    if (this.pending || signal.aborted) return;
    this.setPending(true);
    try {
      await operation.call(this, signal);
      if (!signal.aborted) {
        this.setPending(false);
        this.render();
      }
    } catch (err) {
      if (signal.aborted) return;
      this.setPending(false);
      this.ui.warning.replaceChildren(el('span', '', err.translations || err.message));
    }
  }

  choose(mode) {
    const { draft, ctx, hooks } = this;
    if (mode === draft.terminal) return;
    draft.terminal = mode;
    draft.workspace = ctx.workspace;
    draft.seats = initialSeats(ctx.models, hooks.state.seatConfig, mode, draft.locked);
    this.render();
    this.ui.body.querySelector('[aria-pressed="true"]')?.focus();
  }

  async rescan(signal) {
    const { ctx, draft, hooks } = this;
    const snapshot = await api('/models?rescan=1', undefined, {
      signal, headers: { 'X-Tongtou-User-Initiated': '1' }
    });
    if (signal.aborted) return;
    ctx.updateModels(snapshot.models);
    draft.seats = initialSeats(ctx.models, hooks.state.seatConfig, draft.terminal, draft.locked);
  }

  async inspect(path, signal) {
    const workspace = await api('/workspace?worktree=' + encodeURIComponent(path), undefined, { signal });
    if (!workspace.path_id) throw Error(t('目录不可用', 'Folder unavailable'));
    this.draft.workspace = workspace;
  }

  assertCurrent() {
    const { ctx, wsSeq, generation } = this;
    const { state, anySeatBusy } = this.hooks;
    const changed = this.draft.locked && this.draft.seats.some(({ role, route, model }) => {
      const current = state.seatConfig[role];
      return current.route !== route || current.model !== model;
    });
    if (!ctx.isCurrentWsSeq(wsSeq) || generation !== state.threadGeneration ||
        changed || state.currentThreadId !== this.thread || state.workspaceSwitching || anySeatBusy() || !this.validate()) {
      throw Error(t('会话忙或已变更，请重新打开向导。', 'Thread busy or changed. Reopen setup.'));
    }
  }

  async launch(signal) {
    const { ctx, draft } = this;
    const { locked } = draft;
    const { state, setPureCollab, applyMode, refreshModels, focusLeadInput } = this.hooks;
    if (draft.terminal) {
      const command = terminalCommand(draft.seats);
      if (!command) return;
      try { await navigator.clipboard.writeText(command); }
      catch { throw Error(t('请手动复制上方命令。', 'Copy the command above manually.')); }
      if (signal.aborted) return;
      this.finish(true);
      notify(['已复制启动命令，请在项目目录中运行。', 'Command copied. Run it from the project folder.']);
      return;
    }
    this.assertCurrent();
    if (!locked && draft.workspace !== ctx.workspace) {
      const path = draft.workspace.path_id;
      const updated = await api('/workspace', { path_id: path, tab_only: true }, { signal });
      if (signal.aborted) return;
      this.assertCurrent();
      if (updated.path_id !== path) throw Error(t('工作区已变更', 'Workspace changed'));
      ctx.nextWsSeq();
      ctx.updateWorkspace(updated, { explicitRebind: true });
    }
    // Existing conversations must use the normal /seat/swap handoff.
    if (!locked) {
      for (const { role, ...selection } of draft.seats) state.seatConfig[role] = selection;
    }
    state.permission = 'read_only';
    setPureCollab(draft.pure);
    applyMode('trio');
    refreshModels();
    this.finish(true);
    focusLeadInput();
  }

  render() {
    const { ctx, draft, step } = this;
    const { dialog, title, progress, body, back, next } = this.ui;
    const pages = [
      () => modeStep(draft, mode => this.choose(mode)),
      () => cliStep(ctx.models, () => this.run(this.rescan)),
      () => lineupStep(draft, ctx.models, () => this.validate()),
      () => safetyStep(draft),
      () => workspaceStep(draft, path => this.run(signal => this.inspect(path, signal)), () => this.validate()),
      () => readyStep(draft, ctx.models)
    ];
    draft.unchecked = false;
    dialog.dataset.step = String(step);
    progress.textContent = step + ' / ' + pages.length;
    title.replaceChildren(el('span', '', titles[step - 1]));
    body.replaceChildren(pages[step - 1]());
    back.hidden = step === 1;
    const launchLabel = draft.terminal ? ['复制启动命令', 'Copy launch command'] : ['进入工作台', 'Launch'];
    next.replaceChildren(el('span', '', step < pages.length ? ['下一步', 'Next'] : launchLabel));
    this.validate();
    if (dialog.open) title.focus();
  }

  open() {
    const { dialog, skip, back, next, title } = this.ui;
    dialog.oncancel = event => { event.preventDefault(); this.finish(); };
    skip.onclick = () => this.finish();
    back.onclick = () => { this.step--; this.render(); };
    next.onclick = () => {
      if (this.pending || !this.validate()) return;
      if (this.step === titles.length) return this.run(this.launch);
      this.step++;
      this.render();
    };
    this.render();
    document.getElementById('shell').append(dialog);
    dialog.showModal();
    title.focus();
  }
}
