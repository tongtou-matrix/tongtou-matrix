import { action, api, buildNewTabHref, el, icon, localize, notify, t } from './api.js';

function openParallelTab(pathID) {
  // api.js removes the query when consuming the capability fragment. Seed the
  // new session before app.js boots, without accepting paths from inbound links.
  const mode = document.querySelector('.stage')?.dataset.mode;
  const target = new URL(buildNewTabHref(mode), location.href);
  const tab = window.open('about:blank', '_blank');
  if (!tab) throw Error(t('请允许本地工作台打开新标签。', 'Allow pop-ups for this workbench.'));
  try {
    tab.opener = null;
    tab.sessionStorage.setItem('tongtou.tab_worktree_id', pathID);
    tab.sessionStorage.setItem('tongtou.tab_thread', '');
    tab.sessionStorage.removeItem('tongtou.tab_title');
    tab.location.replace(target.href);
  } catch {
    tab.close();
    throw Error(t('新标签无法保存工作区。', 'Cannot save the workspace in a new tab.'));
  }
}

function worktreeRow(tree, disabled, operations) {
  const { path_id: pathID, branch, head, is_current, is_protected, is_dirty, busy_writer } = tree;
  const title = el('strong', 'mono-sm truncate', branch || 'HEAD');
  title.title = branch || 'HEAD';
  const folder = el('span', 'truncate', pathID);
  const bind = action(['本标签切换', 'Switch here'], () => operations.bind(pathID), 'btn-ghost btn-sm');
  bind.disabled = is_current;
  const open = action(['新标签并行', 'New tab'], () => openParallelTab(pathID), 'btn-ghost btn-sm', 'external');
  const remove = action(['删除', 'Delete'], () => operations.remove(tree), 'btn-ghost btn-sm danger-text');
  remove.disabled = is_dirty || disabled || !tree.is_managed || is_protected || tree.is_main ||
    is_current || tree.is_bound || busy_writer;

  return el('div', 'worktree-row stack-xs' + (is_current ? ' is-current' : ''),
    el('div', 'row-sm wrap',
      icon('git'), title,
      is_current && el('span', 'badge-pill good', ['当前', 'Current']),
      is_protected && el('span', 'badge-pill', ['主分支受保护', 'Main protected']),
      is_dirty && el('span', 'worktree-dot', ['有改动', 'Modified']),
      tree.conflicts?.length > 0 && el('span', 'badge-pill', ['本地文件风险，仅报告', 'Local files at risk · report only']),
      busy_writer && el('span', 'worktree-dot busy', ['写锁', 'Writing'])),
    el('div', 'row-sm spread wrap',
      el('div', 'row-sm worktree-path', el('code', '', head?.slice(0, 9)), folder),
      el('div', 'row-sm wrap', bind, open, remove)));
}

function confirmRemoval({ branch, is_dirty }) {
  if (is_dirty) return false;
  return window.confirm(t(
    `确认删除 ${branch} 的工作树？合并状态与本地 PR 回执核验通过后才会删除。`,
    `Remove the worktree for ${branch}? Removal requires a merged branch and a valid local PR receipt.`));
}

function operationError(err) {
  const messages = {
    invalid_worktree_input: ['请检查 Worktree 名称。', 'Check the worktree name.'],
    invalid_base_ref: ['请先确认当前分支已有提交。', 'Check that the current branch has a commit.'],
    worktree_unavailable: ['当前工作区不可用。', 'Workspace unavailable.'],
    worktree_list_failed: ['读取 Worktree 失败，请刷新。', 'Cannot load worktrees. Refresh to retry.'],
    worktree_refresh_failed: ['操作后刷新失败，请检查列表。', 'Refresh failed after the operation. Check the list.'],
    worktree_add_failed: ['新建失败，请检查分支名是否已占用。', 'Creation failed. Check for an existing branch.'],
    worktree_remove_failed: ['删除失败，请检查 Git 状态。', 'Removal failed. Check Git status.'],
    worktree_dirty: ['请先处理本地文件或改动。', 'Resolve local changes or files before removal.'],
    worktree_unmerged: ['分支尚未合并，已保留工作树。', 'Unmerged branch. Worktree kept.'],
    worktree_identity_changed: ['工作树已变化，请刷新列表。', 'Worktree changed. Refresh the list.'],
    inventory_unknown: ['无法核实文件清单，操作已停止。', 'Cannot verify the file inventory.'],
    pr_open: ['PR 仍开放，已保留工作树。', 'Open PR. Worktree kept.'],
    pr_unknown: ['缺少有效的本地 PR 核验回执。', 'A valid local PR receipt is required.'],
    pr_mismatch: ['PR 回执与当前分支或提交不符。', 'The PR receipt does not match this branch or commit.'],
    pr_expired: ['PR 回执已失效，请重新核验。', 'The PR receipt needs to be renewed.'],
    worktree_busy: ['写锁生效中，请稍后重试。', 'An active writer holds the lock. Retry later.'],
    protected_worktree: ['此工作区受保护。', 'This worktree is protected.'],
    unmanaged_worktree: ['目标目录已占用或不在托管范围内。', 'Target already exists or is outside the managed directory.'],
    privileged_disabled: ['特权已停用。', 'Privileges are disabled.']
  };
  try {
    const { error } = JSON.parse(err.message.replace(/^\d{3} · /, ''));
    if (Object.hasOwn(messages, error)) return messages[error];
  } catch {}
  return err.translations || err.message;
}

export function renderWorktrees(ctx, redraw) {
  const worktree = ctx.workspace.path_id;
  const thread = ctx.getActiveThreadId?.() || '';
  const query = '/worktrees?path_id=' + encodeURIComponent(worktree);
  const panel = el('section', 'drawer-card worktrees');
  const body = el('div', 'stack-sm', el('span', 'muted small', ['读取中…', 'Loading…']));
  const input = el('input', 'input-sm');
  input.maxLength = 49;
  localize(input, 'placeholder', ['名称', 'Name']);
  localize(input, 'aria-label', ['Worktree 名称', 'Worktree name']);
  const current = () => panel.isConnected && !panel.closest('#drawer')?.hidden &&
    !ctx.getLockedWorktree?.() && ctx.workspace?.path_id === worktree &&
    (ctx.getActiveThreadId?.() || '') === thread;

  async function bind(pathID) {
    if (!current()) return;
    // The mode switch is locked while this tab runs or restores a thread.
    if (document.querySelector('.mode-seg .seg-btn:disabled')) {
      notify(['当前会话运行中，请使用新标签并行。', 'This thread is running. Open a new tab instead.'], true);
      return;
    }
    const seq = ctx.nextWsSeq();
    const updated = await api('/workspace', { path_id: pathID, tab_only: true, thread_id: thread });
    if (!ctx.isCurrentWsSeq(seq) || (ctx.getActiveThreadId?.() || '') !== thread) return;
    if (updated?.path_id !== pathID) throw Error(t('工作区路径已变更。', 'Workspace path changed.'));
    const visible = current();
    ctx.updateWorkspace(updated, { explicitRebind: true });
    if (visible) redraw();
  }

  async function change(data, method, message) {
    try {
      const result = await api(method === 'DELETE' ? query : '/worktrees', data, { method });
      if (!current()) return;
      if (method === 'POST') input.value = '';
      display(result);
      notify(message);
    } catch (err) {
      if (!current()) return;
      notify(operationError(err), true);
      await load();
    }
  }

  function remove(tree) {
    if (!current() || !confirmRemoval(tree)) return;
    return change({ path_id: tree.path_id },
      'DELETE', ['Worktree 已删除。', 'Worktree removed.']);
  }

  function create() {
    const name = input.value;
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,48}$/.test(name) || name.includes('..') ||
        /^(main|master|HEAD)$/i.test(name) || name.endsWith('.') || name.endsWith('.lock')) {
      notify(['名称须以字母或数字开头，不能含空格、连续点或保留名。', 'Invalid or reserved worktree name.'], true);
      input.focus();
      return;
    }
    return change({ name, path_id: worktree }, 'POST', ['已新建并行 Worktree。', 'Parallel worktree created.']);
  }

  function display(result) {
    if (!result.is_git) {
      body.replaceChildren(el('span', 'muted small', ['Git 工作区已不可用。', 'Git workspace unavailable.']));
      return;
    }
    const disabled = result.privileged_disabled !== false;
    const add = action(['新建并行 Worktree', 'New Worktree'], () => run(create), 'btn-primary btn-sm', 'plus');
    input.disabled = add.disabled = disabled;
    input.onkeydown = e => { if (e.key === 'Enter' && !e.isComposing) add.click(); };
    const operations = { bind: pathID => run(() => bind(pathID)), remove: tree => run(() => remove(tree)) };
    body.replaceChildren(
      el('div', 'worktree-list', ...result.worktrees.map(tree => worktreeRow(tree, disabled, operations))),
      el('div', 'row-sm worktree-create', input, add));
    if (disabled) body.append(el('span', 'small worktree-notice',
      ['特权已停用，无法新建或删除。', 'Privileges disabled. Creation and deletion are unavailable.']));
  }

  async function load() {
    try {
      const result = await api(query);
      if (current()) display(result);
    } catch (err) {
      if (current()) body.replaceChildren(el('span', 'bad small', operationError(err)));
    }
  }

  async function run(operation) {
    if (panel.inert || !current()) return;
    panel.inert = true;
    try { await operation(); }
    finally { panel.inert = false; }
  }

  const refresh = action(['刷新', 'Refresh'], () => run(load), 'btn-ghost btn-sm', 'refresh');
  panel.append(el('div', 'row spread',
    el('strong', '', ['并行 Worktree（多席隔离）', 'Parallel Worktrees']), refresh), body);
  // The caller mounts the panel with replaceChildren before this first load.
  queueMicrotask(() => run(load));
  return panel;
}
