import { api } from '../api.js';
import { closeOverlay, el, icon, notify, openModal } from '../dom.js';
import { t } from '../i18n.js';

const TAB_WORKTREE_KEY = 'tongtou.tab_worktree';

export function createAutonomousController(store) {
  let reqSeq = 0;

  function readActiveWorktree() {
    if (store.state.workspace?.path) return store.state.workspace.path;
    try {
      const saved = sessionStorage.getItem(TAB_WORKTREE_KEY) || '';
      if (saved.trim()) return saved.trim();
    } catch {}
    return '';
  }

  async function refresh() {
    const seq = ++reqSeq;
    const wt = readActiveWorktree();
    if (!wt) {
      store.state.autonomous.known = true;
      store.state.autonomous.enabled = false;
      store.state.autonomous.worktree = '';
      store.emit('autonomous');
      return;
    }
    try {
      const data = await api('/autonomous?worktree=' + encodeURIComponent(wt));
      if (seq !== reqSeq) return;
      store.state.autonomous.known = true;
      store.state.autonomous.enabled = Boolean(data.enabled);
      store.state.autonomous.worktree = data.worktree || wt;
      if (data.guardrails) store.state.autonomous.guardrails = data.guardrails;
    } catch {
      if (seq !== reqSeq) return;
      store.state.autonomous.known = false;
      store.state.autonomous.enabled = false;
    }
    store.emit('autonomous');
  }

  async function submitToggle(enabled, confirmed) {
    const seq = ++reqSeq;
    const wt = readActiveWorktree();
    if (!wt) {
      notify(['请先绑定一个项目目录', 'Bind a project folder first'], true);
      return;
    }
    store.state.autonomous.busy = true;
    store.emit('autonomous');
    try {
      const data = await api('/autonomous', { worktree: wt, enabled, confirmed });
      if (seq !== reqSeq) return;
      store.state.autonomous.known = true;
      store.state.autonomous.enabled = Boolean(data.enabled);
      store.state.autonomous.worktree = data.worktree || wt;
      if (data.guardrails) store.state.autonomous.guardrails = data.guardrails;
      notify(enabled
        ? ['已为当前目录开启受控自主模式', 'Autonomous mode enabled for this workspace']
        : ['已关闭受控自主模式', 'Autonomous mode disabled']);
    } catch (err) {
      notify(err.translations || err.message, true);
    } finally {
      if (seq === reqSeq) {
        store.state.autonomous.busy = false;
        store.emit('autonomous');
      }
    }
  }

  function promptToggle() {
    const a = store.state.autonomous;
    if (a.busy) return;
    if (a.enabled) {
      submitToggle(false, false);
      return;
    }
    const wt = readActiveWorktree();
    if (!wt) {
      notify(['请先绑定一个项目目录后再开启受控自主模式', 'Bind a project folder first'], true);
      return;
    }
    const g = a.guardrails;
    const body = el('div', 'stack-sm',
      el('p', 'text-sm no-margin', [
        `仅对当前目录生效：${wt}`,
        `Scoped strictly to: ${wt}`
      ]),
      el('p', 'text-sm text-secondary no-margin', [
        `开启后看门狗仅对单次只读/单测确认放行（Claude: ${g.claude_key}，Codex: ${g.codex_key}），崩溃每席最多重启 ${g.max_restarts} 次。`,
        `Watchdog only confirms single read-only/test prompts (Claude: ${g.claude_key}, Codex: ${g.codex_key}), max ${g.max_restarts} restarts per seat.`
      ]),
      el('div', 'card stack-xs',
        el('strong', 'text-xs text-muted', ['以下高危操作始终 0 发键等你确认', 'Always blocked (manual approval required)']),
        el('div', 'row-xs wrap', ...(g.deny_summary || []).map(d => el('code', 'badge badge-bad mono', d)))));

    const cancelBtn = Object.assign(el('button', 'btn btn-ghost btn-sm', ['取消', 'Cancel']), {
      type: 'button', onclick: closeOverlay
    });
    const confirmBtn = Object.assign(el('button', 'btn btn-primary btn-sm', icon('shield', 'icon-sm'), ['确认开启', 'Enable']), {
      type: 'button', onclick: () => { closeOverlay(); submitToggle(true, true); }
    });
    openModal({
      title: ['开启受控自主模式', 'Enable Autonomous Mode'],
      body,
      footer: el('div', 'row-sm', cancelBtn, confirmBtn)
    });
  }

  window.addEventListener('tongtou:worktree-changed', () => refresh());
  return { refresh, promptToggle };
}
