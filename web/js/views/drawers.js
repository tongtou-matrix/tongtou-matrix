import { api } from '../api.js';
import { action, copy, el, icon, notify, openModal, roleLabel, sealReceipt } from '../dom.js';
import { localize, t } from '../i18n.js';
import { defaultVariantFor, getEnabledReadyModels } from '../utils/seats.js';
import { createProvidersManager, openSecurityAuditModal } from './onboarding.js';

export function createDrawerController(store, { streamCtrl }) {
  const backdrop = document.getElementById('drawer-backdrop');
  const drawer = document.getElementById('drawer');
  const titleEl = document.getElementById('drawer-title');
  const actionsEl = document.getElementById('drawer-actions');
  const bodyEl = document.getElementById('drawer-body');
  const closeBtn = document.getElementById('drawer-close');
  closeBtn.replaceChildren(icon('x'));

  let activeKind = '';

  function close() {
    activeKind = '';
    backdrop.hidden = true;
    drawer.hidden = true;
    drawer.classList.remove('is-wide');
  }

  backdrop.onclick = close;
  closeBtn.onclick = close;
  window.addEventListener('keydown', e => {
    if (e.key === 'Escape' && activeKind) close();
  });

  function renderModelsManage() {
    drawer.classList.add('is-wide');
    const enabledSet = new Set(store.state.prefs.enabled_routes || []);
    const persist = () => {
      const ready = getEnabledReadyModels(store.state.models, { enabled_routes: [...enabledSet] });
      let primary = store.state.prefs.primary_seat;
      if (!primary || !ready.some(m => m.route === primary.route)) {
        primary = ready[0] ? { route: ready[0].route, ...defaultVariantFor(ready[0]) } : null;
      }
      store.savePrefs({ ...store.state.prefs, onboarded: true, enabled_routes: [...enabledSet], primary_seat: primary }).then(() => {
        if (!store.state.activeSeats.length && primary) {
          store.startNewThread();
        }
      }).catch(err => notify(err.translations || err.message, true));
    };

    const auditBtn = Object.assign(el('button', 'btn btn-ghost btn-sm', icon('shield', 'icon-sm'), ['安全自检', 'Audit']), {
      type: 'button',
      onclick: () => openSecurityAuditModal(store, () => renderModelsManage())
    });
    actionsEl.replaceChildren(auditBtn);

    const mgr = createProvidersManager(store, { enabledSet, onChange: persist });
    const ready = getEnabledReadyModels(store.state.models, { enabled_routes: [...enabledSet] });
    const primarySel = el('select', 'select select-sm',
      ...ready.map(m => Object.assign(el('option', '', m.label), {
        value: m.route,
        selected: store.state.prefs.primary_seat?.route === m.route
      })));
    primarySel.onchange = () => {
      const m = store.getModel(primarySel.value);
      if (!m) return;
      store.savePrefs({
        ...store.state.prefs,
        primary_seat: { route: m.route, ...defaultVariantFor(m) }
      }).catch(() => {});
    };

    const primaryBar = ready.length ? el('div', 'card spread wrap',
      el('div', 'stack-xs',
        el('strong', 'text-sm', ['新建对话默认主模型', 'Default primary model']),
        el('span', 'text-xs text-muted', ['每次新建对话时默认打开此模型。', 'Used automatically when starting a new conversation.'])),
      el('div', 'min-zero', primarySel)) : null;

    bodyEl.replaceChildren(el('div', 'stack', primaryBar, mgr.el));
  }

  function renderWorkspace() {
    const ws = store.state.workspace || {};
    const pathIn = Object.assign(el('input', 'input input-sm mono'), { value: ws.path || '' });
    localize(pathIn, 'placeholder', ['输入项目目录路径…', 'Enter project folder path…']);

    const bindPath = async target => {
      const seq = ++store.state.wsSeq;
      const updated = await api('/workspace', {
        path: target, tab_only: true, thread_id: store.state.activeThreadId || ''
      });
      if (seq !== store.state.wsSeq) return;
      store.setWorkspace(updated, { explicitRebind: true });
      notify([`已绑定目录：${updated.name || updated.path}`, `Bound: ${updated.name || updated.path}`]);
      renderWorkspace();
    };

    const bindBtn = action(['绑定', 'Bind'], () => bindPath(pathIn.value.trim()), 'btn btn-primary btn-sm');
    const refreshBtn = action(['刷新', 'Refresh'], async () => {
      const q = ws.path ? '?worktree=' + encodeURIComponent(ws.path) : '';
      const updated = await api('/workspace' + q);
      store.setWorkspace(updated);
      renderWorkspace();
    }, 'btn btn-ghost btn-sm', 'refresh');

    const browser = el('div', 'folder-browser stack-xs', el('span', 'text-xs text-muted', ['加载目录中…', 'Loading…']));
    let bSeq = 0;
    async function loadDir(dir = '') {
      const seq = ++bSeq;
      try {
        const q = dir ? '?dir=' + encodeURIComponent(dir) : (ws.path ? '?dir=' + encodeURIComponent(ws.path) : '');
        const res = await api('/workspace/browse' + q);
        if (seq !== bSeq) return;
        const jumps = el('div', 'folder-jumps');
        if (res.parent) {
          jumps.append(Object.assign(el('button', 'btn btn-ghost btn-xs', ['上级', 'Up']), {
            type: 'button', onclick: () => loadDir(res.parent)
          }));
        }
        for (const rt of (res.roots || [])) {
          jumps.append(Object.assign(el('button', 'btn btn-ghost btn-xs', rt.label), {
            type: 'button', onclick: () => loadDir(rt.path)
          }));
        }
        const curBar = el('div', 'spread',
          el('code', 'text-xs mono truncate', res.current),
          action(['绑定当前目录', 'Bind here'], () => bindPath(res.current), 'btn btn-primary btn-xs', 'check'));
        const list = el('div', 'folder-list');
        for (const d of (res.dirs || [])) {
          const openBtn = Object.assign(el('button', 'folder-open-btn',
            icon('folder', 'icon-sm'),
            el('span', 'truncate', d.name),
            d.is_git ? el('span', 'badge badge-good', 'Git') : null), {
            type: 'button', onclick: () => loadDir(d.path)
          });
          const pickBtn = action(['选择', 'Select'], () => bindPath(d.path), 'btn btn-ghost btn-xs');
          list.append(el('div', 'folder-row', openBtn, pickBtn));
        }
        browser.replaceChildren(jumps, curBar, list);
      } catch {
        if (seq === bSeq) browser.replaceChildren(el('span', 'text-xs text-muted', ['请直接在上方输入路径绑定。', 'Enter a folder path above.']));
      }
    }
    loadDir();

    const filesHost = el('div', 'stack-xs');
    const files = store.state.worktreeUnavailable ? [] : (ws.files || []);
    if (store.state.worktreeUnavailable) {
      filesHost.append(el('p', 'text-sm text-muted', ['原绑定目录不可用，请重新选择。', 'Bound directory unavailable.']));
    } else if (!ws.path) {
      filesHost.append(el('p', 'text-sm text-muted', ['未绑定目录。', 'No folder bound.']));
    } else if (!ws.is_git) {
      filesHost.append(el('p', 'text-sm text-muted', ['当前目录不是 Git 仓库。', 'Not a Git repository.']));
    } else if (!files.length) {
      filesHost.append(el('p', 'text-sm text-muted', ['暂无未提交变更。', 'Working tree clean.']));
    } else {
      for (const f of files) {
        let armed = false;
        let timer = null;
        const rev = Object.assign(el('button', 'btn btn-ghost btn-xs', ['撤销', 'Discard']), { type: 'button' });
        rev.onclick = async () => {
          if (!armed) {
            armed = true;
            rev.textContent = t('确认撤销?', 'Confirm?');
            timer = setTimeout(() => { armed = false; rev.textContent = t('撤销', 'Discard'); }, 3500);
            return;
          }
          clearTimeout(timer);
          try {
            const updated = await api('/workspace/revert', { worktree: ws.path, path: f.path });
            store.setWorkspace(updated);
            notify([`已撤销 ${f.path}`, `Reverted ${f.path}`]);
            renderWorkspace();
          } catch (err) {
            notify(err.translations || err.message, true);
          }
        };
        filesHost.append(el('div', 'spread',
          el('div', 'row-sm min-zero', el('code', 'git-code', f.status || 'M'), el('span', 'text-xs mono truncate', f.path)),
          rev));
      }
    }

    bodyEl.replaceChildren(el('div', 'stack',
      el('div', 'row-sm', pathIn, bindBtn, refreshBtn),
      browser,
      el('div', 'stack-xs',
        el('strong', 'text-sm', ws.branch ? [`Git 变更 · ${ws.branch}`, `Git changes · ${ws.branch}`] : ['Git 变更', 'Git changes']),
        filesHost),
      ws.diff ? el('details', 'fold',
        el('summary', '', ['查看实时 Diff', 'View live diff']),
        el('pre', 'code-box', ws.diff)) : null));
  }

  function renderTrustDrawer(initialReceipt = null) {
    let tab = 'seal';
    const host = el('div', 'stack');
    const resultBox = el('div', 'stack-sm');
    if (initialReceipt) resultBox.append(initialReceipt);

    const draw = () => {
      const tabs = el('div', 'tabs',
        ...[
          ['seal', ['防篡改封条', 'Seal & Verify']],
          ['mcp', ['MCP 接入', 'MCP']],
          ['audit', ['审计与记录', 'Audit']]
        ].map(([id, lbl]) => {
          const b = Object.assign(el('button', 'tab-btn' + (tab === id ? ' is-active' : ''), lbl), {
            type: 'button', onclick: () => { tab = id; draw(); }
          });
          return b;
        }));

      const content = el('div', 'stack');
      if (tab === 'seal') {
        const sealIn = Object.assign(el('input', 'hidden-input'), { type: 'file' });
        sealIn.onchange = async () => {
          const f = sealIn.files?.[0];
          sealIn.value = '';
          if (!f) return;
          const form = new FormData();
          form.append('file', f, f.name);
          const pack = await api('/pack', form);
          resultBox.replaceChildren(sealReceipt(pack));
          await store.refreshHistory();
          draw();
        };
        const verifyIn = Object.assign(el('input', 'hidden-input'), { type: 'file', multiple: true });
        verifyIn.onchange = async () => {
          const files = [...(verifyIn.files || [])];
          verifyIn.value = '';
          if (!files.length) return;
          const form = new FormData();
          files.forEach(f => form.append('file', f, f.name));
          const rep = await api('/verify', form);
          resultBox.replaceChildren(el('div', 'card stack-xs',
            el('span', rep.status === 'LOCAL_PASS' ? 'badge badge-good' : 'badge badge-bad',
              rep.status === 'LOCAL_PASS' ? ['验证通过', 'Verified'] : [`验真失败 (${rep.status})`, `Rejected (${rep.status})`])));
        };
        const tamperBtn = action(['1 字节篡改演示', '1-byte tamper test'], async () => {
          const res = await api('/demo/tamper', { tamper: true });
          resultBox.replaceChildren(el('div', 'card stack-xs',
            el('span', 'badge badge-bad', ['篡改 1 字节 → 立即拦截', '1 byte changed → Rejected']),
            el('code', 'text-xs mono', `Before: ${res.original_sha256}`),
            el('code', 'text-xs mono', `After:  ${res.tampered_sha256}`)));
        }, 'btn btn-ghost btn-sm', 'zap');

        const packs = store.state.history?.packs || [];
        const packList = el('div', 'stack-xs', ...(packs.length
          ? packs.slice(0, 12).map(id => el('div', 'spread card',
              el('code', 'text-xs mono truncate', id),
              action(['验真', 'Verify'], async () => {
                const rep = await api('/verify', { pack_id: id });
                resultBox.replaceChildren(el('div', 'card',
                  el('span', rep.status === 'LOCAL_PASS' ? 'badge badge-good' : 'badge badge-bad', rep.status)));
              }, 'btn btn-ghost btn-xs')))
          : [el('p', 'text-sm text-muted', ['暂无已保存的封条。', 'No saved seals yet.'])]));

        content.append(
          el('div', 'row-sm wrap',
            action(['封存本机文件', 'Seal file'], () => sealIn.click(), 'btn btn-primary btn-sm', 'upload'),
            action(['上传封条验真', 'Verify pack'], () => verifyIn.click(), 'btn btn-sm', 'shield'),
            tamperBtn, sealIn, verifyIn),
          resultBox,
          el('strong', 'text-sm', ['已保存封条', 'Saved seals']),
          packList);
      } else if (tab === 'mcp') {
        const mcp = store.state.mcp || {};
        const checkOut = el('div', '');
        const checkBtn = action(['测试 MCP 连通性', 'Run MCP self-check'], async () => {
          const res = await api('/mcp/selfcheck', {});
          checkOut.replaceChildren(el('div', 'card',
            el('span', 'badge badge-good', `OK · ${(res.tools || []).join(', ')}`)));
        }, 'btn btn-primary btn-sm', 'play');
        content.append(checkBtn, checkOut);
        if (mcp.claude) {
          const txt = JSON.stringify(mcp.claude, null, 2);
          content.append(el('div', 'card stack-xs',
            el('div', 'spread', el('strong', 'text-sm', 'Claude Code / Cursor (JSON)'), copy(txt)),
            el('pre', 'code-box', txt)));
        }
        if (mcp.codex_toml) {
          content.append(el('div', 'card stack-xs',
            el('div', 'spread', el('strong', 'text-sm', 'Codex CLI (config.toml)'), copy(mcp.codex_toml)),
            el('pre', 'code-box', mcp.codex_toml)));
        }
      } else {
        const audit = store.state.history?.audit || { count: 0, valid: true };
        const tr = store.state.history?.transcript || { session_count: 0 };
        content.append(el('div', 'card stack-sm',
          el('div', 'spread',
            el('span', 'text-sm', ['SHA-256 审计链', 'Audit hash chain']),
            el('span', audit.valid ? 'badge badge-good' : 'badge badge-bad',
              audit.valid ? [`完整 · ${audit.count} 条`, `Valid · ${audit.count}`] : ['校验异常', 'Broken'])),
          el('div', 'spread',
            el('span', 'text-sm text-muted', [`加密会话：${tr.session_count || 0} 条`, `Encrypted sessions: ${tr.session_count || 0}`]),
            el('div', 'row-xs',
              action(['导出备份', 'Export'], async () => {
                const res = await api('/transcript/export', { scope: 'latest' });
                const url = URL.createObjectURL(new Blob([JSON.stringify(res, null, 2)], { type: 'application/json' }));
                Object.assign(document.createElement('a'), { href: url, download: 'tongtou-transcript.json' }).click();
                setTimeout(() => URL.revokeObjectURL(url), 1000);
              }, 'btn btn-ghost btn-xs', 'download'),
              action(['清空', 'Purge'], async () => {
                await api('/transcript/purge', { confirm: true });
                await store.refreshHistory();
                notify(['已清空加密会话', 'Transcripts purged']);
                draw();
              }, 'btn btn-danger btn-xs', 'trash')))));
      }
      host.replaceChildren(tabs, content);
    };
    draw();
    bodyEl.replaceChildren(host);
  }

  function renderGuide() {
    const shortcuts = [
      ['⌘B / Ctrl+B', ['折叠 / 展开左侧栏', 'Toggle sidebar']],
      ['⌘K / Ctrl+K', ['打开命令面板', 'Command palette']],
      ['Ctrl+T', ['新开独立标签页', 'Open new parallel tab']],
      ['Enter', ['发送消息', 'Send message']],
      ['Shift+Enter', ['换行', 'New line']],
      ['@', ['引用工作区文件', 'Attach workspace file']],
      ['/clear', ['清空当前席位上下文', 'Clear seat context']],
      ['⌘+ / ⌘-', ['调整对话字号', 'Adjust font size']]
    ];
    const demoBtn = Object.assign(el('button', 'btn btn-primary btn-sm', icon('play', 'icon-sm'), ['运行 2 席离线演示', 'Run offline demo']), {
      type: 'button',
      onclick: () => { close(); streamCtrl.runOfflineDemo(); }
    });
    bodyEl.replaceChildren(el('div', 'stack',
      el('div', 'card stack-sm',
        el('strong', 'text-sm', ['快速上手', 'Quick start']),
        el('p', 'text-sm text-secondary no-margin', [
          '1. 在「模型与订阅」启用你已有的订阅或 API。\n2. 主工作台默认只开 1 个主对话；需要第二意见时点「+ 新增审席」展开第 2–4 席。\n3. 多席时可各聊各的，也可在主对话输入框切到「并发盲审」或「交叉定盘」。',
          '1. Enable your subscriptions or APIs in Models & Keys.\n2. The workbench opens with 1 primary seat. Click "+ Add reviewer" to add up to 3 reviewers.\n3. Chat with seats individually, or switch Primary to parallel blind / cross-review.'
        ]),
        el('div', 'row-sm', demoBtn)),
      el('div', 'stack-xs',
        el('strong', 'text-sm', ['快捷键', 'Shortcuts']),
        ...shortcuts.map(([k, desc]) => el('div', 'spread card', el('span', 'text-sm', desc), el('kbd', 'kbd', k))))));
  }

  function open(kind, payload = null) {
    activeKind = kind;
    actionsEl.replaceChildren();
    drawer.classList.remove('is-wide');
    const titles = {
      models: ['模型与订阅', 'Models & Keys'],
      workspace: ['项目目录与 Git', 'Workspace & Git'],
      trust: ['防篡改与审计', 'Trust & Audit'],
      guide: ['帮助与快捷键', 'Help & Shortcuts']
    };
    titleEl.replaceChildren(el('span', '', titles[kind] || ['设置', 'Settings']));
    if (kind === 'models') renderModelsManage();
    else if (kind === 'workspace') renderWorkspace();
    else if (kind === 'trust') renderTrustDrawer(payload);
    else if (kind === 'guide') renderGuide();
    backdrop.hidden = false;
    drawer.hidden = false;
  }

  function openLineupModal() {
    const seats = store.state.activeSeats;
    const rows = seats.map(s => {
      const m = store.getModel(s.route);
      return el('div', 'card spread',
        el('div', 'row-sm', el('span', `role-dot role-${s.role}`), el('strong', 'text-sm', roleLabel(s.role))),
        el('span', 'text-sm text-secondary mono', `${m?.label || s.route}${s.model ? ' · ' + s.model : ''}`));
    });
    openModal({
      title: ['当前席位与切换规则', 'Active Seats & Rules'],
      body: el('div', 'stack-sm',
        ...rows,
        el('p', 'text-xs text-muted no-margin', [
          '• 运行中席位自动锁定，需先停止再切换模型。\n• 同厂切换自动延续上下文；跨厂切换自动注入交接简报并记入审计链。\n• 交叉定盘仅在所有参与复核的审席均返回 ACCEPT 且 blockers=0 时标记通过。',
          '• Active seats are locked while streaming.\n• Same-vendor swaps preserve context; cross-vendor swaps log a handoff brief.\n• Cross-review converges only when all active reviewers vote ACCEPT with 0 blockers.'
        ]))
    });
  }

  return { open, close, openLineupModal };
}
