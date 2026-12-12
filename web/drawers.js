import { action, api, el, icon, localize, notify } from './api.js';
import { renderModelsDrawer } from './connect.js';
import { renderSealDrawer } from './evidence.js';
import { renderMCPDrawer } from './history.js';
import { renderGuideDrawer } from './palette.js';

function renderDiffView(diffText) {
  if (!diffText || !diffText.trim()) {
    return el('p', 'muted small', ['工作区当前干净，暂无未提交的代码改动。', 'Working tree is clean. No uncommitted changes.']);
  }
  const pre = el('div', 'diff-view');
  for (const line of diffText.split('\n')) {
    let cls = 'diff-line';
    if (line.startsWith('+++') || line.startsWith('---')) cls += ' is-file';
    else if (line.startsWith('@@')) cls += ' is-hunk';
    else if (line.startsWith('+')) cls += ' is-add';
    else if (line.startsWith('-')) cls += ' is-del';
    pre.append(el('div', cls, line || ' '));
  }
  return pre;
}

export function renderWorkspaceDrawer(container, ctx) {
  const ws = ctx.workspace || {};
  const pathInput = el('input', 'input-sm');
  pathInput.value = ws.path || '';
  localize(pathInput, 'placeholder', ['/path/to/your/project', '/path/to/your/project']);

  const applyBtn = action(['切换目录', 'Switch'], async () => {
    const updated = await api('/workspace', { path: pathInput.value.trim() });
    ctx.updateWorkspace(updated);
    notify(['项目工作目录已更新', 'Workspace updated']);
    renderWorkspaceDrawer(container, ctx);
  }, 'btn-primary btn-sm', 'folder');

  const refreshBtn = action(['刷新 Git', 'Refresh'], async () => {
    const updated = await api('/workspace');
    ctx.updateWorkspace(updated);
    renderWorkspaceDrawer(container, ctx);
  }, 'btn-ghost btn-sm', 'refresh');

  const files = ws.files || [];
  const fileList = el('div', 'stack-xs');
  if (!ws.path) {
    fileList.append(el('p', 'muted small', ['输入一个本机代码项目目录，即可实时查看 Git 分支与 Diff，并一键附带给三席评审。', 'Bind a local project folder to inspect Git branch & diffs and review them across 3 seats.']));
  } else if (!ws.is_git) {
    fileList.append(el('p', 'muted small', ['当前目录不是 Git 仓库，但本机 CLI 仍可在此目录下读写分析。', 'Not a Git repository. Local CLIs still run in this working directory.']));
  } else if (!files.length) {
    fileList.append(el('p', 'muted small', ['工作区暂无未提交变更。', 'No modified files.']));
  } else {
    for (const f of files) {
      fileList.append(el('div', 'diff-file-row',
        el('code', 'git-code', f.status || 'M'),
        el('span', 'mono-xs', f.path)));
    }
  }

  container.replaceChildren(
    el('div', 'drawer-card stack-sm',
      el('div', 'row spread',
        el('strong', '', ['当前项目目录', 'Active Workspace']),
        ws.is_git ? el('span', 'branch-pill', icon('git'), ws.branch || 'HEAD') : null),
      el('div', 'key-form', pathInput, applyBtn, refreshBtn)),
    ws.is_git ? el('div', 'drawer-section stack-xs',
      el('h3', '', [`变更文件 (${files.length})`, `Changed Files (${files.length})`]),
      fileList) : null,
    ws.is_git ? el('div', 'drawer-section stack-xs',
      el('h3', '', ['实时 Diff 预览', 'Live Git Diff']),
      renderDiffView(ws.diff)) : null
  );
}

export function createDrawerController(ctx) {
  const drawer = document.getElementById('drawer');
  const backdrop = document.getElementById('drawer-backdrop');
  const title = document.getElementById('drawer-title');
  const body = document.getElementById('drawer-body');
  const closeBtn = document.getElementById('drawer-close');
  closeBtn.replaceChildren(icon('x'));

  const close = () => {
    drawer.hidden = true;
    backdrop.hidden = true;
  };
  closeBtn.onclick = close;
  backdrop.onclick = close;
  window.addEventListener('keydown', e => {
    if (e.key === 'Escape' && !drawer.hidden) close();
  });

  const open = async (kind, arg = '') => {
    drawer.hidden = false;
    backdrop.hidden = false;
    if (kind === 'models') {
      title.replaceChildren(el('span', '', ['模型与密钥中心', 'Models & Keys']));
      renderModelsDrawer(body, ctx, arg);
    } else if (kind === 'workspace') {
      title.replaceChildren(el('span', '', ['项目工作区与 Git Diff', 'Workspace & Git Diff']));
      const updated = await api('/workspace').catch(() => ctx.workspace);
      if (updated) ctx.updateWorkspace(updated);
      renderWorkspaceDrawer(body, ctx);
    } else if (kind === 'seal') {
      title.replaceChildren(el('span', '', ['防篡改封条与验真', 'Tamper-Evident Seal & Verify']));
      await ctx.refreshHistory().catch(() => {});
      renderSealDrawer(body, ctx);
    } else if (kind === 'mcp') {
      title.replaceChildren(el('span', '', ['MCP 接入与审计账本', 'MCP Connect & Audit Ledger']));
      await ctx.refreshHistory().catch(() => {});
      renderMCPDrawer(body, ctx);
    } else if (kind === 'guide') {
      title.replaceChildren(el('span', '', ['一窗三屏快速指南与快捷键', 'Quick Guide & Shortcuts']));
      renderGuideDrawer(body);
    }
  };

  return { open, close };
}
