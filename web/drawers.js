import { action, api, el, icon, localize, notify } from './api.js';
import { renderModelsDrawer } from './connect.js';
import { renderSealDrawer } from './evidence.js';
import { renderMCPDrawer } from './history.js';
import { renderBriefBridgeDrawer } from './brief_bridge.js';
import { renderGuideDrawer } from './palette.js';
import { renderWorktrees } from './worktrees.js';

function renderDiffView(diffText, hunkOnly = false) {
  if (!diffText || !diffText.trim()) {
    return el('p', 'muted small', ['工作区当前干净，暂无未提交的代码改动。', 'Working tree is clean. No uncommitted changes.']);
  }
  const pre = el('div', 'diff-view');
  for (const line of diffText.split('\n')) {
    let cls = 'diff-line';
    if (!hunkOnly && (line.startsWith('+++') || line.startsWith('---'))) cls += ' is-file';
    else if (line.startsWith('@@')) cls += ' is-hunk';
    else if (line.startsWith('+')) cls += ' is-add';
    else if (line.startsWith('-')) cls += ' is-del';
    pre.append(el('div', cls, line || ' '));
  }
  return pre;
}

function changedFilePath(file) {
  // Workspace inspection returns paths from Git porcelain, which can quote
  // filenames and combine a staged rename or copy into one display label.
  const rename = /[RC]/.test(file.status) && /^(?:"(?:\\.|[^"\\])*"|[^ ]+) -> (.+)$/.exec(file.path);
  const path = rename ? rename[1] : file.path;
  if (!path.startsWith('"')) return path;
  const escapes = { a: 7, b: 8, t: 9, n: 10, v: 11, f: 12, r: 13, '"': 34, '\\': 92 };
  const encoder = new TextEncoder();
  const bytes = [];
  for (const part of path.slice(1, -1).match(/\\[0-7]{3}|\\.|[^\\]+/g) || []) {
    if (!part.startsWith('\\')) bytes.push(...encoder.encode(part));
    else if (part.length === 4) bytes.push(parseInt(part.slice(1), 8));
    else bytes.push(escapes[part[1]]);
  }
  try {
    return new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(Uint8Array.from(bytes));
  } catch {
    return '';
  }
}

function diffActionError(err) {
  const detail = err.message?.replace(/^\d{3} · /, '');
  if (detail?.startsWith('{')) {
    try {
      const data = JSON.parse(detail);
      if (typeof data.error === 'string') return data.error;
    } catch {}
  }
  return err.translations || err.message;
}

function renderFileDiffActions(ctx, worktree, relPath, refresh, expanded) {
  const details = el('details', 'diff-file-actions');
  const summary = el('summary', 'small', ['未暂存区块与编辑器', 'Unstaged Hunks & Editor']);
  const output = el('div', 'stack-xs');
  const status = el('p', 'small no-margin');
  status.setAttribute('role', 'status');
  status.hidden = true;
  const seq = ctx.curWsSeq?.();
  const threadID = ctx.getActiveThreadId?.() || '';
  const query = new URLSearchParams({ worktree });
  if (threadID) query.set('thread_id', threadID);
  const active = () => details.isConnected && !details.closest('#drawer')?.hidden &&
    !ctx.getLockedWorktree?.() && ctx.workspace?.path_id === worktree &&
    (!ctx.isCurrentWsSeq || ctx.isCurrentWsSeq(seq)) && (ctx.getActiveThreadId?.() || '') === threadID;
  const report = (message, failure = false) => {
    status.hidden = false;
    status.classList.toggle('diff-action-error', failure);
    status.replaceChildren(el('span', '', message));
  };

  const editor = el('select', 'select-sm');
  localize(editor, 'aria-label', ['编辑器', 'Editor']);
  for (const [value, label] of [['code', 'VS Code'], ['cursor', 'Cursor'], ['zed', 'Zed']]) {
    const option = el('option', '', label);
    option.value = value;
    editor.append(option);
  }
  const open = action(['在编辑器中打开', 'Open in Editor'], async () => {
    if (!active()) return;
    try {
      await api('/studio/editor/open?' + query, { rel_path: relPath, editor: editor.value });
      if (active()) report(['编辑器启动请求已成功。', 'Editor launch succeeded.']);
    } catch (err) {
      if (active()) report(diffActionError(err), true);
    }
  }, 'btn-ghost btn-xs');

  let pending = false;
  let loadSeq = 0;
  async function load() {
    const request = ++loadSeq;
    output.replaceChildren(el('p', 'muted small no-margin', ['正在加载未暂存区块…', 'Loading unstaged hunks…']));
    const previewQuery = new URLSearchParams(query);
    previewQuery.set('rel_path', relPath);
    try {
      const snapshot = await api('/studio/git/hunks?' + previewQuery);
      if (request !== loadSeq || !active()) return;
      const hunks = snapshot.hunks || [];
      output.replaceChildren(...hunks.map(hunk => renderHunk(snapshot, hunk)));
      if (!hunks.length) {
        output.append(el('p', 'muted small no-margin', ['暂无未暂存区块。', 'No unstaged hunks.']));
      }
    } catch (err) {
      if (request !== loadSeq || !active()) return;
      output.replaceChildren(el('p', 'muted small no-margin', diffActionError(err)));
    }
  }

  function renderHunk(snapshot, hunk) {
    const label = ['撤销区块', 'Revert Hunk'];
    let armedUntil = 0;
    let timer;
    const reset = () => {
      armedUntil = 0;
      revert.classList.remove('is-armed');
      revert.replaceChildren(el('span', '', label));
    };
    const revert = action(label, async () => {
      if (pending || !active()) return;
      if (Date.now() >= armedUntil) {
        armedUntil = Date.now() + 4000;
        revert.classList.add('is-armed');
        revert.replaceChildren(el('span', '', ['确认撤销此区块？', 'Confirm Revert Hunk?']));
        timer = setTimeout(reset, 4000);
        return;
      }
      clearTimeout(timer);
      reset();
      pending = true;
      try {
        const { index_sha, preimage_sha256 } = snapshot;
        await api('/studio/git/hunk/revert?' + query, {
          rel_path: relPath, preimage_sha256, index_sha, hunk_id: hunk.hunk_id
        });
        if (!active()) return;
        notify(['已撤销此区块。', 'Hunk reverted.']);
        try {
          await refresh(active);
        } catch {
          if (!active()) return;
          report(['已撤销区块，但工作区 Diff 刷新失败。', 'Hunk reverted, but the workspace diff could not refresh.'], true);
          await load();
        }
      } catch (err) {
        if (!active()) return;
        report(diffActionError(err), true);
        if (err.status === 409) await load();
      } finally {
        pending = false;
      }
    }, 'btn-ghost btn-xs diff-revert-btn');
    const range = `@@ -${hunk.old_start},${hunk.old_count} +${hunk.new_start},${hunk.new_count} @@`;
    return el('div', 'stack-xs',
      el('div', 'row-sm spread', el('code', 'mono-xs', range), revert),
      renderDiffView(hunk.lines.join('\n'), true));
  }

  details.append(summary, el('div', 'stack-xs', el('div', 'row-sm', editor, open), status, output));
  details.ontoggle = () => { if (details.open && active() && !pending) load(); };
  details.open = expanded;
  return details;
}

function renderBusDrawer(container, envelopes) {
  const list = Array.isArray(envelopes) ? envelopes : [];
  if (!list.length) {
    container.replaceChildren(el('p', 'muted small', [
      '当前轮次暂无跨席信封记录。主写席发起跨席派发、发送多席任务或点面板内的“⇄ 转交他席”后，所有经 pkg/protocol.Envelope 校验的点对点与广播消息都会在此实时呈现。',
      'No cross-seat envelopes yet. Run a multi-seat turn, convergence, or seat-to-seat handoff to inspect protocol.Envelope traffic.'
    ]));
    return;
  }
  container.replaceChildren(
    el('p', 'drawer-lead', [
      `共记录 ${list.length} 条经 pkg/protocol (v1) 严格校验的多向通信信封（含广播 * 与席间点对点路由，均已通过 P3 禁出与控制字符门禁）：`,
      `${list.length} validated pkg/protocol (v1) multi-directional envelopes (broadcast & point-to-point):`
    ]),
    el('div', 'stack-sm', ...list.map(env => {
      const summaryText = String(env.summary || '');
      const summaryNode = summaryText.length > 260
        ? el('details', 'tech-details',
          el('summary', 'small', summaryText.slice(0, 260) + '…'),
          el('pre', 'code-mini', summaryText))
        : el('p', 'small no-margin', summaryText);
      return el('div', 'drawer-card stack-xs',
        el('div', 'row spread',
          el('div', 'row-sm',
            el('code', 'badge-pill good', env.kind),
            el('strong', 'mono-sm', `${env.from_seat} → ${env.to_seat}`)),
          el('code', 'muted xs', env.stage_id)),
        summaryNode,
        el('code', 'muted xs', `id=${env.envelope_id} · sha256=${(env.artifact_sha256 || '').slice(0, 16)}`));
    }))
  );
}

export function renderWorkspaceDrawer(container, ctx, expandedFile = '') {
  const ws = ctx.workspace || {};
  const lockedPath = (ctx.getLockedWorktree ? ctx.getLockedWorktree() : '') || (ws.unavailable ? (ws.path_id || 'unavailable') : '');
  const titleInput = el('input', 'input-sm');
  titleInput.value = ctx.windowTitle || '';
  localize(titleInput, 'placeholder', ['留空默认显示项目文件夹名，或填本窗专属任务名…', 'Optional custom name for this window/tab…']);
  const saveTitleBtn = action(['设置窗口名', 'Set Name'], async () => {
    ctx.setWindowTitle?.(titleInput.value);
    notify(titleInput.value.trim()
      ? [`本窗标题已设为：${titleInput.value.trim()}`, `Window title set to: ${titleInput.value.trim()}`]
      : ['已恢复显示本窗绑定的项目目录名', 'Restored default project folder title']);
  }, 'btn-ghost btn-sm', 'check');

  const pathInput = el('input', 'input-sm');
  localize(pathInput, 'placeholder', ['/path/to/your/project', '/path/to/your/project']);

  const applyBtn = action(['仅本窗切换目录', 'Bind This Tab'], async () => {
    const rawTarget = pathInput.value.trim();
    if (!rawTarget) {
      notify(['请输入或点选一个有效的项目文件夹路径', 'Enter or select a valid project folder path'], true);
      return;
    }
    const wSeq = ctx.nextWsSeq ? ctx.nextWsSeq() : 0;
    const tid = ctx.getActiveThreadId ? ctx.getActiveThreadId() : '';
    const updated = await api('/workspace', { path: rawTarget, tab_only: true, thread_id: tid });
    if (ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(wSeq)) return;
    if (!updated?.path_id) return;
    ctx.updateWorkspace(updated, { explicitRebind: true });
    notify(['本窗项目目录已独立绑定（不影响其他已开窗口）', 'Bound workspace for this tab independently']);
    renderWorkspaceDrawer(container, ctx);
  }, 'btn-primary btn-sm', 'folder');

  const refreshBtn = action(['刷新 Git', 'Refresh'], async () => {
    const snapSeq = ctx.curWsSeq ? ctx.curWsSeq() : 0;
    const curLocked = ctx.getLockedWorktree ? ctx.getLockedWorktree() : '';
    const snapPath = curLocked || ws.path_id || '';
    const q = snapPath ? '?path_id=' + encodeURIComponent(snapPath) : '';
    try {
      const updated = await api('/workspace' + q);
      if ((ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(snapSeq)) || ((ctx.getLockedWorktree?.() || ctx.workspace?.path_id || '') !== snapPath)) return;
      if (curLocked) return;
      if (snapPath && updated?.path_id !== snapPath) {
        ctx.markWorkspaceUnavailable?.(snapPath);
        return;
      }
      ctx.updateWorkspace(updated);
      renderWorkspaceDrawer(container, ctx);
    } catch (err) {
      if (ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(snapSeq)) return;
      if (snapPath) ctx.markWorkspaceUnavailable?.(snapPath);
      notify(['当前绑定目录不可用，已切只读并锁止发送；请重新绑定有效目录', 'Bound workspace unavailable; locked send until rebound'], true);
      renderWorkspaceDrawer(container, ctx);
    }
  }, 'btn-ghost btn-sm', 'refresh');

  const browserBox = el('div', 'folder-browser stack-xs',
    el('div', 'muted xs', ['正在读取本机项目目录…', 'Loading local folders…']));

  let browseSeq = 0;
  async function loadFolderBrowser(dir = '') {
    const bSeq = ++browseSeq;
    try {
      const q = dir ? '?dir=' + encodeURIComponent(dir) : (ws.path_id ? '?dir=' + encodeURIComponent(ws.path_id) : '');
      const res = await api('/workspace/browse' + q);
      if (bSeq !== browseSeq) return;
      const jumpRow = el('div', 'folder-jumps');
      if (res.parent) {
        const upBtn = el('button', 'btn-ghost btn-xs', ['⬆ 上级目录', '⬆ Up']);
        upBtn.type = 'button';
        upBtn.onclick = () => loadFolderBrowser(res.parent);
        jumpRow.append(upBtn);
      }
      for (const rt of res.roots || []) {
        const b = el('button', 'btn-ghost btn-xs', rt.label);
        b.type = 'button';
        b.onclick = () => loadFolderBrowser(rt.path);
        jumpRow.append(b);
      }
      const bindCurBtn = action(['✓ 绑定当前浏览目录', '✓ Bind Current Folder'], async () => {
        const wSeq = ctx.nextWsSeq ? ctx.nextWsSeq() : 0;
        const tid = ctx.getActiveThreadId ? ctx.getActiveThreadId() : '';
        const updated = await api('/workspace', { path: res.current, tab_only: true, thread_id: tid });
        if (ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(wSeq)) return;
        ctx.updateWorkspace(updated, { explicitRebind: true });
        notify([`本窗三席已同步进入：${updated.name || updated.path_id}`, `Bound workspace: ${updated.name || updated.path_id}`]);
        renderWorkspaceDrawer(container, ctx);
      }, 'btn-primary btn-xs', 'check');

      const curHeader = el('div', 'folder-cur-bar spread',
        el('code', 'mono-xs truncate', res.current),
        bindCurBtn);

      const listEl = el('div', 'folder-list');
      if (!(res.dirs || []).length) {
        listEl.append(el('div', 'muted xs pad-xs', ['此目录下无子文件夹，可直接点击右上“✓ 绑定当前浏览目录”', 'No subfolders here; click Bind Current Folder above']));
      } else {
        for (const d of res.dirs) {
          const openDirBtn = el('button', 'folder-open-btn',
            icon('folder'),
            el('span', 'folder-name truncate', d.name),
            d.is_git ? el('code', 'badge-pill good', 'Git') : null);
          openDirBtn.type = 'button';
          openDirBtn.onclick = () => loadFolderBrowser(d.path);

          const pickBtn = el('button', 'btn-ghost btn-xs folder-pick-btn', ['绑定', 'Select']);
          pickBtn.type = 'button';
          pickBtn.onclick = async () => {
            const wSeq = ctx.nextWsSeq ? ctx.nextWsSeq() : 0;
            const tid = ctx.getActiveThreadId ? ctx.getActiveThreadId() : '';
            const updated = await api('/workspace', { path: d.path, tab_only: true, thread_id: tid });
            if (ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(wSeq)) return;
            ctx.updateWorkspace(updated, { explicitRebind: true });
            notify([`本窗三席已同步进入：${updated.name || updated.path_id}`, `Bound workspace: ${updated.name || updated.path_id}`]);
            renderWorkspaceDrawer(container, ctx);
          };
          listEl.append(el('div', 'folder-row spread', openDirBtn, pickBtn));
        }
      }
      browserBox.replaceChildren(jumpRow, curHeader, listEl);
    } catch {
      if (bSeq === browseSeq) {
        browserBox.replaceChildren(el('div', 'muted xs', ['可在上方输入框直接填写项目目录路径。', 'Enter a folder path above to bind.']));
      }
    }
  }
  loadFolderBrowser();

  const files = lockedPath ? [] : (ws.files || []);
  const fileList = el('div', 'stack-xs');
  if (lockedPath) {
    fileList.append(el('p', 'muted small', [
      `原绑定项目目录 (${lockedPath}) 当前无法访问，已停用发送与文件撤销操作；请在上方重新选择有效目录。`,
      `Bound project folder (${lockedPath}) is unavailable; send & file discard actions are disabled until rebound.`
    ]));
  } else if (!ws.path_id) {
    fileList.append(el('p', 'muted small', ['输入一个本机代码项目目录，即可实时查看 Git 分支与 Diff，并一键附带给三席评审。', 'Bind a local project folder to inspect Git branch & diffs and review them across 3 seats.']));
  } else if (!ws.is_git) {
    fileList.append(el('p', 'muted small', ['当前目录不是 Git 仓库，但本机 CLI 仍可在此目录下读写分析。', 'Not a Git repository. Local CLIs still run in this working directory.']));
  } else if (!files.length) {
    fileList.append(el('p', 'muted small', ['工作区暂无未提交变更。', 'No modified files.']));
  } else {
    for (const f of files) {
      let armTimer = null;
      let armed = false;
      const revBtn = el('button', 'btn-ghost btn-xs diff-revert-btn', ['↩ 撤销修改', '↩ Discard']);
      revBtn.type = 'button';
      localize(revBtn, 'title', ['一键撤销该文件的未提交修改，恢复到上次提交原状', 'Discard uncommitted edits on this file and restore HEAD']);
      revBtn.onclick = async () => {
        if (!armed) {
          armed = true;
          revBtn.classList.add('is-armed');
          revBtn.replaceChildren(el('span', '', ['确认撤销?', 'Confirm?']));
          armTimer = setTimeout(() => {
            armed = false;
            revBtn.classList.remove('is-armed');
            revBtn.replaceChildren(el('span', '', ['↩ 撤销修改', '↩ Discard']));
          }, 3800);
          return;
        }
        clearTimeout(armTimer);
        revBtn.disabled = true;
        try {
          const snapSeq = ctx.curWsSeq ? ctx.curWsSeq() : 0;
          const snapPath = ws.path_id || '';
          const updated = await api('/workspace/revert', { worktree: snapPath, path: f.path });
          if ((ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(snapSeq)) || (ctx.workspace?.path_id || '') !== snapPath) return;
          ctx.updateWorkspace(updated);
          notify([`已撤销修改并恢复原状：${f.path}`, `Reverted changes on: ${f.path}`]);
          renderWorkspaceDrawer(container, ctx);
        } catch (err) {
          armed = false;
          revBtn.disabled = false;
          revBtn.classList.remove('is-armed');
          revBtn.replaceChildren(el('span', '', ['↩ 撤销修改', '↩ Discard']));
          notify(err.translations || err.message, true);
        }
      };
      const row = el('div', 'diff-file-row spread',
        el('div', 'row-sm min-zero',
          el('code', 'git-code', f.status || 'M'),
          el('span', 'mono-xs truncate', f.path)),
        revBtn);
      const relPath = changedFilePath(f);
      fileList.append(el('div', '', row, relPath
        ? renderFileDiffActions(ctx, ws.path_id, relPath, async active => {
          const updated = await api('/workspace?path_id=' + encodeURIComponent(ws.path_id));
          if (!active()) return;
          if (updated?.path_id !== ws.path_id) throw Error('Workspace changed');
          ctx.updateWorkspace(updated);
          renderWorkspaceDrawer(container, ctx, relPath);
        }, relPath === expandedFile)
        : null));
    }
  }

  container.replaceChildren(
    ...(!lockedPath && ws.path_id && ws.is_git
      ? [renderWorktrees(ctx, () => renderWorkspaceDrawer(container, ctx))] : []),
    el('div', 'drawer-card stack-sm',
      el('strong', '', ['本窗专属标题（多窗并行独立命名）', 'This Window’s Custom Title (Per-Tab Isolated)']),
      el('div', 'key-form', titleInput, saveTitleBtn)),
    el('div', 'drawer-card stack-sm',
      el('div', 'row spread',
        el('strong', '', ['本窗绑定项目目录（点选即让三席同步进入）', 'This Window’s Bound Project Folder']),
        ws.is_git ? el('span', 'branch-pill', icon('git'), ws.branch || 'HEAD') : null),
      el('div', 'key-form', pathInput, applyBtn, refreshBtn),
      browserBox),
    lockedPath ? el('div', 'drawer-section stack-xs', fileList) : (ws.is_git ? el('div', 'drawer-section stack-xs',
      el('h3', '', [`变更文件 (${files.length})`, `Changed Files (${files.length})`]),
      fileList) : null),
    (!lockedPath && ws.is_git) ? el('div', 'drawer-section stack-xs',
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

  let openSequence = 0;
  let disposeBriefs;
  const close = () => {
    openSequence++;
    disposeBriefs?.();
    disposeBriefs = undefined;
    drawer.hidden = true;
    backdrop.hidden = true;
  };
  closeBtn.onclick = close;
  backdrop.onclick = close;
  window.addEventListener('keydown', e => {
    if (e.key === 'Escape' && !drawer.hidden) close();
  });

  const open = async (kind, arg = '') => {
    const sequence = ++openSequence;
    disposeBriefs?.();
    disposeBriefs = undefined;
    drawer.hidden = false;
    backdrop.hidden = false;
    if (kind === 'models') {
      title.replaceChildren(el('span', '', ['模型与密钥中心', 'Models & Keys']));
      renderModelsDrawer(body, ctx, arg);
    } else if (kind === 'workspace') {
      title.replaceChildren(el('span', '', ['本窗项目目录与 Git Diff（每窗独立）', 'Per-Window Workspace & Git Diff']));
      const snapSeq = ctx.curWsSeq ? ctx.curWsSeq() : 0;
      const curLocked = ctx.getLockedWorktree ? ctx.getLockedWorktree() : '';
      const snapPath = curLocked || ctx.workspace?.path_id || '';
      const q = snapPath ? '?path_id=' + encodeURIComponent(snapPath) : '';
      let fetchFailed = false;
      const updated = await api('/workspace' + q).catch(() => { fetchFailed = true; return null; });
      if (sequence !== openSequence) return;
      if ((ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(snapSeq)) || ((ctx.getLockedWorktree?.() || ctx.workspace?.path_id || '') !== snapPath)) return;
      if (fetchFailed && snapPath) {
        ctx.markWorkspaceUnavailable?.(snapPath);
      } else if (!curLocked && updated && (!snapPath || updated.path_id === snapPath)) {
        ctx.updateWorkspace(updated);
      }
      if (!drawer.hidden) renderWorkspaceDrawer(body, ctx);
    } else if (kind === 'seal') {
      title.replaceChildren(el('span', '', ['防篡改封条与验真', 'Tamper-Evident Seal & Verify']));
      await ctx.refreshHistory().catch(() => {});
      if (sequence === openSequence) renderSealDrawer(body, ctx);
    } else if (kind === 'mcp') {
      title.replaceChildren(el('span', '', ['MCP 接入与审计账本', 'MCP Connect & Audit Ledger']));
      await ctx.refreshHistory().catch(() => {});
      if (sequence === openSequence) renderMCPDrawer(body, ctx);
    } else if (kind === 'briefs') {
      title.replaceChildren(el('span', '', ['简报桥', 'Brief Bridge']));
      disposeBriefs = renderBriefBridgeDrawer(body, ctx);
    } else if (kind === 'guide') {
      title.replaceChildren(el('span', '', ['一窗三屏快速指南与快捷键', 'Quick Guide & Shortcuts']));
      renderGuideDrawer(body, ctx);
    } else if (kind === 'bus') {
      title.replaceChildren(el('span', '', ['多人多向通信信封总线 (pkg/protocol v1)', 'Multi-Directional Envelope Bus (protocol v1)']));
      renderBusDrawer(body, arg);
    }
  };

  return { open, close };
}
