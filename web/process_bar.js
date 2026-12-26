import { action, api, el, icon, localize, notify } from './api.js';

const marks = {
  running: ['', ['运行中', 'Running']],
  done: ['✓', ['已完成', 'Completed']],
  error: ['×', ['失败', 'Failed']],
  unknown: ['?', ['结果未知', 'Outcome unknown']]
};

function drawMark(node, status) {
  const [symbol, label] = marks[status];
  node.dataset.status = status;
  node.textContent = symbol;
  node.setAttribute('role', 'img');
  localize(node, 'aria-label', label);
  localize(node, 'title', label);
}

function processRow() {
  const mark = el('span', 'process-mark');
  const title = el('code', 'process-title');
  const exit = el('span', 'process-exit');
  const time = el('span', 'process-duration');
  const output = el('pre');
  const raw = el('details', 'process-raw',
    el('summary', '', ['原始输出（已脱敏）', 'Raw output (redacted)']), output);
  const root = el('div', 'process-step', el('div', 'process-line', mark, title, exit, time), raw);
  // Render only requested text. Never parse command output as Markdown or HTML.
  let text = '';
  raw.ontoggle = () => { output.textContent = raw.open ? text : ''; };
  function update(step) {
    const status = Object.hasOwn(marks, step.status) ? step.status : 'unknown';
    root.dataset.status = status;
    drawMark(mark, status);
    title.textContent = step.title || '…';
    exit.hidden = !Number.isInteger(step.exit_code);
    if (!exit.hidden) localize(exit, '', [`退出 ${step.exit_code}`, `Exit ${step.exit_code}`]);
    const ms = step.duration_ms;
    time.textContent = Number.isFinite(ms) && ms >= 0 && (ms || status !== 'running')
      ? (ms < 1000 ? ms + ' ms' : (ms / 1000).toFixed(1) + ' s') : '';
    text = typeof step.raw === 'string' ? step.raw : '';
    raw.hidden = !text;
    if (raw.open) output.textContent = text;
  }
  return { root, update, mark };
}

// One disclosure per execution. Live snapshots replace individual rows in
// place, preserving focus and the user's open/closed choices.
export function createProcessSummary(anchor) {
  const mark = el('span', 'process-mark');
  const label = el('span');
  const more = el('span', 'process-more', ['仅显示部分步骤', 'Some steps omitted']);
  more.hidden = true;
  const header = el('summary', '', mark, label, icon('chevronRight'));
  const list = el('div', 'process-steps');
  const details = el('details', 'process-summary', header, list, more);
  anchor.before(details);
  const rows = new Map();
  let finished = false, hasTools = false;
  function refresh() {
    const states = new Set(Array.from(rows.values(), row => row.root.dataset.status));
    if (!more.hidden) states.add('unknown');
    drawMark(mark, ['running', 'error', 'unknown'].find(s => states.has(s)) || 'done');
  }
  function update(step) {
    if (finished) return;
    if (step.truncated) more.hidden = false;
    let row = rows.get(step.id);
    if (!row) {
      if (rows.size >= 64) { more.hidden = false; return; }
      row = processRow();
      rows.set(step.id, row);
      list.append(row.root);
    }
    row.update(step);
    const n = Number.isSafeInteger(step.count) ? Math.max(step.count, rows.size) : rows.size;
    const count = n + (more.hidden ? '' : '+');
    hasTools ||= step.kind === 'tool' || Boolean(step.truncated);
    const suffix = count === '1' ? '' : 's';
    localize(label, '', hasTools
      ? [`共 ${count} 个步骤`, `${count} step${suffix}`]
      : [`已运行 ${count} 条命令`, `Ran ${count} command${suffix}`]);
    refresh();
  }
  function finish() {
    if (finished) return;
    finished = true;
    for (const row of rows.values()) {
      if (row.root.dataset.status !== 'running') continue;
      row.root.dataset.status = 'unknown';
      drawMark(row.mark, 'unknown');
    }
    refresh();
  }
  return { update, finish, expanded: () => details.open };
}

function binding(ctx) {
  const worktree = ctx.workspace?.path_id;
  if (!worktree || ctx.isThreadPending() || ctx.workspace.unavailable || ctx.getLockedWorktree() || ctx.isWorkspaceSwitching()) return '';
  const query = new URLSearchParams({ worktree });
  const thread = ctx.getActiveThreadId();
  if (thread) query.set('thread_id', thread);
  return '?' + query.toString();
}

function evidenceLabel(ev) {
  let status = ev.verification_status;
  if ((status === 'PASS' || status === 'STATIC_PASS') && !ev.tree_unchanged) status = 'STALE';
  if (status === 'PASS' && (ev.has_skips || ev.evidence_kind === 'static_check' || ev.passed === false)) status = 'EVIDENCE_GAP';
  switch (status) {
    case 'PASS': return el('strong', 'good', ['✓ 测试通过', '✓ Tests passed']);
    case 'STATIC_PASS': return el('strong', 'test-static', ['静态检查通过', 'Static check passed']);
    case 'STALE': return el('strong', 'test-warning', ['△ 证据已过期', '△ Stale evidence']);
    case 'FAIL': return el('strong', 'bad', ['✕ 执行失败', '✕ Execution failed']);
    default: return el('strong', 'test-warning', ['⚠ 证据缺口', '⚠ Evidence gap']);
  }
}

function badge(ev) {
  if (!ev) return el('span', 'truncate', ['本地测试证据 · 待授权运行', 'Local tests · Awaiting authorization']);
  const text = [ev.preset, ev.head_sha.slice(0, 7),
    'diff:' + ev.diff_sha256.slice(0, 8), 'sha:' + ev.sealed_sha16.slice(0, 8)];
  return el('span', 'test-ev-badge truncate', evidenceLabel(ev), ' · ', text.join(' · '));
}

function evidenceCard(ev) {
  const card = el('section', 'drawer-card test-ev-card',
    el('div', 'row spread', el('strong', '', ['本地实测', 'Local execution']),
      el('span', 'mono-sm', ev.preset, ' · ', evidenceLabel(ev))),
    el('div', 'row-sm', ['退出码', 'Exit code'], ev.exit_code, ' · ', ev.duration_ms, ' ms'),
    el('code', '', 'Commit ' + ev.head_sha), el('code', '', 'Diff ' + ev.diff_sha256));
  if (ev.go_test) {
    const g = ev.go_test;
    card.append(el('div', 'mono-sm', ['执行 / 通过 / 失败 / 跳过', 'Run / pass / fail / skip'],
      ' · ', [g.run, g.pass, g.fail, g.skip].join(' / '),
      [' · 无测试包 / 缓存包', ' · Empty / cached packages'], ' · ', g.empty_packages, ' / ', g.cached_packages));
  }
  if (!ev.tree_unchanged) {
    card.append(el('strong', 'bad', ['工作树有变更或无法复核', 'Worktree changed or could not be verified']));
    if (ev.post_head_sha) card.append(el('code', '', '→ Commit ' + ev.post_head_sha));
    if (ev.post_diff_sha256) card.append(el('code', '', '→ Diff ' + ev.post_diff_sha256));
  }
  card.append(el('code', '', 'sha256_16 ' + ev.sealed_sha16),
    el('span', '', ['脱敏日志尾段', 'Redacted output tail']), el('pre', 'code-mini', ev.output_tail || '—'));
  return card;
}

const labels = {
  active_progress: ['有进展', 'Progress'],
  heartbeat_only: ['仅心跳', 'Heartbeat only'],
  stalled_unknown: ['等待信号', 'No signal'],
  cancelling: ['取消中', 'Cancelling'],
  cancelled: ['已取消', 'Cancelled']
};

function publish(proc) {
  window.dispatchEvent(new CustomEvent('tongtou:process', { detail: proc }));
}

export async function cancelProcess(proc) {
  const request = proc.exec_id
    ? api('/stream/stop', { run_id: proc.run_id, role: proc.role, exec_id: proc.exec_id })
    : api('/processes/kill', { id: proc.id });
  try {
    const result = await request;
    publish({ ...proc, ...result });
  } finally {
    window.dispatchEvent(new Event('tongtou:process-refresh'));
  }
}

function runningPill(initial) {
  const label = el('span', 'truncate', initial.command_summary);
  const status = el('span', 'proc-state');
  status.setAttribute('role', 'status');
  const clock = el('span', 'proc-time');
  const kill = el('button', 'pill-btn proc-stop', ['取消', 'Cancel']);
  kill.type = 'button';
  localize(kill, 'aria-label', ['取消 ', 'Cancel '].map(s => s + initial.command_summary));
  const pill = el('div', 'proc-pill', label, status, clock, kill);
  pill.dataset.id = initial.id;
  let current, requested = false, uncertain = false, received = 0;

  function tick() {
    const age = current.progress_age_ms;
    clock.textContent = age == null ? '—' : Math.floor((age + (current.reap_confirmed ? 0 : performance.now() - received)) / 1000) + 's';
  }

  function draw() {
    const state = current.progress_state;
    pill.dataset.state = state;
    const unconfirmed = uncertain || current.cleanup_state === 'cleanup_unconfirmed';
    const remote = current.kind === 'http' && state === 'cancelled';
    localize(status, '', unconfirmed ? ['取消未确认', 'Stop unconfirmed']
      : remote ? ['本地已取消 · 远端未知', 'Cancelled locally · Remote unknown'] : labels[state]);
    kill.hidden = state === 'cancelled' || (state === 'cancelling' && !uncertain);
    kill.disabled = requested && !uncertain;
    localize(clock, 'title', ['距上次有效进展', 'Since last progress']);
    tick();
  }

  function update(proc) {
    if (!labels[proc.progress_state] || current?.reap_confirmed || proc.revision < current?.revision) return;
    if (proc.progress_state === 'cancelled' && !proc.reap_confirmed) return;
    if (requested && !uncertain && !['cancelling', 'cancelled'].includes(proc.progress_state)) return;
    received = performance.now();
    current = proc;
    requested = proc.progress_state === 'cancelling';
    uncertain = false;
    draw();
  }

  function lost() {
    if (requested && !current.reap_confirmed) {
      uncertain = true;
      draw();
    }
  }

  kill.onclick = async () => {
    if (kill.disabled || current.reap_confirmed) return;
    update({ ...current, progress_state: 'cancelling' });
    publish(current);
    try { await cancelProcess(current); }
    catch { lost(); }
  };
  update(initial);
  return { pill, update, tick, lost };
}

class ProcessBar {
  bar = document.getElementById('process-bar');
  live = el('div', 'proc-live');
  idle = el('div', 'proc-idle truncate');
  path = el('code', 'mono-sm');
  preset = el('select', 'select-sm');
  confirm = el('input');
  run = el('button', 'btn-primary btn-sm', ['运行', 'Run']);
  status = el('span', 'proc-status');
  results = el('div', 'stack-sm');
  pills = new Map();
  disabled = true;
  unavailable = true;
  busy = false;
  starting = false;
  stopping = false;

  constructor(ctx) {
    this.ctx = ctx;
    localize(this.preset, 'aria-label', ['测试预置', 'Test preset']);
    this.confirm.type = 'checkbox';
    this.status.setAttribute('role', 'status');
    this.close = action('', () => this.show(false), 'icon-btn', 'x');
    localize(this.close, 'aria-label', ['关闭', 'Close']);
    this.panel = el('section', 'proc-panel stack',
      el('div', 'row spread', el('strong', '', ['本地测试证据', 'Local test evidence']), this.close),
      this.path, el('div', 'row-sm', this.preset, this.run),
      el('label', 'row-sm', this.confirm, ['明确授权在当前 Worktree 运行本地测试',
        'I authorize running local tests in this worktree']), this.status, this.results);
    this.panel.id = 'test-evidence-panel';
    this.panel.hidden = true;
    this.toggle = action(['运行测试证据', 'Run local tests'], () => this.show(this.panel.hidden), 'pill-btn', 'play');
    this.toggle.setAttribute('aria-controls', this.panel.id);
    this.toggle.setAttribute('aria-expanded', 'false');
    const stop = action(['一键停特权', 'Disable privileges'], () => this.stopAll(), 'pill-btn proc-stop');
    this.bar.replaceChildren(this.live, this.idle, this.toggle, stop, this.panel);
    this.bar.hidden = false;
  }

  mount() {
    window.addEventListener('tongtou:process-refresh', () => this.refresh());
    window.addEventListener('tongtou:process', e => {
      const { detail } = /** @type {CustomEvent} */ (e);
      if (!detail.id) return;
      const item = this.pills.get(detail.id);
      item?.update(detail);
    });
    setInterval(() => this.pills.forEach(p => p.tick()), 1000);
    this.run.onclick = () => this.submit();
    this.confirm.onchange = () => this.syncControls();
    this.preset.onchange = () => {
      this.confirm.checked = false;
      this.syncControls();
    };
    window.addEventListener('tongtou:worktree-changed', () => this.refresh(true));
    document.addEventListener('visibilitychange', () => { if (!document.hidden) this.refresh(true); });
    document.addEventListener('pointerdown', e => {
      if (!this.panel.hidden && !this.bar.contains(/** @type {Node} */ (e.target))) this.show(false);
    });
    document.addEventListener('keydown', e => {
      if (e.key === 'Escape' && !this.panel.hidden) {
        this.show(false);
        this.toggle.focus();
      }
    });
    this.refresh();
  }

  show(open) {
    if (open) {
      const next = binding(this.ctx);
      if (this.scope !== next) this.rebind(next, true);
    }
    this.confirm.checked = false;
    this.panel.hidden = !open;
    this.toggle.setAttribute('aria-expanded', String(open));
    this.syncControls();
    if (open) {
      this.refresh(true);
      this.close.focus();
    }
  }

  syncControls() {
    let message;
    if (!this.scope) message = ['请先绑定可用的工作区', 'Bind an available workspace first'];
    else if (this.unavailable) message = ['测试服务不可用', 'Local tests unavailable'];
    else if (this.disabled || this.stopping) message = ['特权已停用', 'Privileges disabled'];
    else if (this.busy || this.starting) message = ['本地测试运行中', 'Local tests running'];
    this.preset.disabled = this.confirm.disabled = Boolean(message);
    if (message) this.confirm.checked = false;
    this.run.disabled = !this.confirm.checked || !this.preset.value;
    if (this.message === message?.[0]) return;
    this.message = message?.[0];
    this.status.replaceChildren(el('span', '', message));
    this.status.hidden = !message;
  }

  async stopAll() {
    this.stopping = true;
    this.syncControls();
    notify(['正在停用所有工作区特权…', 'Disabling all privileges…']);
    try {
      const reply = await api('/autonomous/kill-all', {});
      if (!reply.privileged_disabled || reply.enabled) throw Error('kill_all_unconfirmed');
      this.disabled = true;
      notify(['所有工作区特权已停用，已请求终止受控进程。', 'Privileges disabled. Stop requested for all managed processes.']);
    } finally {
      this.stopping = false;
      // Refresh both this bar and the toolbar's watchdog status.
      const detail = { worktree: this.ctx.workspace?.path_id };
      window.dispatchEvent(new CustomEvent('tongtou:worktree-changed', { detail }));
    }
  }

  async submit() {
    this.syncControls();
    if (this.run.disabled || this.panel.hidden || binding(this.ctx) !== this.scope) return;
    this.starting = true;
    this.syncControls();
    try {
      await api('/tests/run' + this.scope, { preset: this.preset.value, confirmed: true });
    } catch (err) {
      notify(err.translations || err.message, true);
    } finally {
      this.starting = false;
      this.refresh(true);
    }
  }

  renderProcesses(processes) {
    const here = p => p.kind === 'test_evidence' && p.worktree === this.ctx.workspace?.path_id;
    this.busy = processes.some(p => here(p) && (p.state === 'running' || p.evidence_pending || p.cleanup_state));
    const shown = new Set();
    for (const proc of processes) {
      if (proc.exec_id && (proc.progress_state === 'cancelled' || proc.progress_state === 'cancelling')) publish(proc);
      if (!labels[proc.progress_state]) continue;
      if (proc.reap_confirmed && Date.now() - Date.parse(proc.ended_at) > 10000) continue;
      shown.add(proc.id);
      const existing = this.pills.get(proc.id);
      if (existing) existing.update(proc);
      else {
        const item = runningPill(proc);
        this.pills.set(proc.id, item);
        this.live.append(item.pill);
      }
    }
    for (const [id, item] of this.pills) {
      if (!shown.has(id)) {
        item.pill.remove();
        this.pills.delete(id);
      }
    }
    this.live.hidden = !this.pills.size;
    this.idle.hidden = !this.live.hidden;
    return processes.filter(here);
  }

  renderEvidence(data) {
    const selected = this.preset.value;
    const options = data.presets.map(p => {
      const opt = el('option', '', p.command_summary, p.recommended && [' · 推荐', ' · Recommended']);
      opt.value = p.preset;
      return opt;
    });
    this.preset.replaceChildren(...options);
    this.preset.value = selected || data.presets.find(p => p.recommended)?.preset || options[0]?.value;
    const ev = data.evidence?.[0];
    this.idle.replaceChildren(badge(ev));
    if (!ev && this.disabled) {
      this.idle.replaceChildren(el('span', '', ['本地测试证据 · 特权已停用', 'Local tests · Privileges disabled']));
    }
    if (ev?.id === this.latest) return;
    this.latest = ev?.id;
    this.results.replaceChildren(...(ev ? [evidenceCard(ev)] : []));
  }

  rebind(next, keepOpen = false) {
    this.scope = next;
    this.latest = this.lastResult = undefined;
    this.unavailable = true;
    if (!keepOpen) this.show(false);
    this.results.replaceChildren();
    this.preset.replaceChildren();
    this.path.textContent = this.ctx.workspace?.path_id || '';
    this.idle.replaceChildren(badge());
  }

  async refresh(force = false) {
    clearTimeout(this.timer);
    this.pending?.abort();
    this.pending = new AbortController();
    const { signal } = this.pending;
    const next = binding(this.ctx);
    if (this.scope !== next) this.rebind(next);
    try {
      const data = await api('/processes?path_ids=1', undefined, { signal });
      if (signal.aborted || this.scope !== binding(this.ctx)) return;
      const disabled = data.privileged_disabled || data.privileged_disabled_env;
      const gateChanged = disabled !== this.disabled;
      this.disabled = disabled;
      const local = this.renderProcesses(data.processes);
      this.syncControls();
      // Evidence can contain several large log tails. Only refetch on changes.
      const key = local.map(p => [p.id, p.state, p.evidence_pending, p.evidence_id, p.evidence_error].join(':')).join(',');
      if (this.scope && (force || gateChanged || this.unavailable || key !== this.lastResult)) {
        const detail = await api('/tests/evidence' + this.scope, undefined, { signal });
        if (signal.aborted || this.scope !== binding(this.ctx)) return;
        if (detail.worktree !== this.ctx.workspace.path_id) throw Error('worktree_changed');
        this.renderEvidence(detail);
        this.lastResult = key;
        this.unavailable = false;
        if (local.find(p => p.state !== 'running')?.evidence_error) {
          this.idle.replaceChildren(el('span', 'bad', ['测试证据保存失败', 'Evidence could not be saved']));
          this.results.replaceChildren(el('strong', 'bad', ['最新实测未生成证据', 'No evidence for the latest run']));
          this.latest = undefined;
        }
      }
    } catch {
      if (signal.aborted) return;
      this.unavailable = true;
      this.pills.forEach(p => p.lost());
      this.idle.replaceChildren(el('span', '', ['测试状态不可用', 'Test status unavailable']));
    } finally {
      if (!signal.aborted) {
        this.syncControls();
        const delay = this.scope !== binding(this.ctx) ? 0 : 1000;
        this.timer = setTimeout(() => this.refresh(), delay);
      }
    }
  }
}

export function initProcessBar(ctx) {
  new ProcessBar(ctx).mount();
}
