import { draftsRestored, ensurePaired, resumeDrafts } from './auth.js';
import { api, el, icon, isExplicitNewTab, localize, notify, setLanguage, t } from './api.js';
import { createDrawerController } from './drawers.js';
import { createCommandPalette } from './palette.js';
import { mergeModelHealth, modelBadge, modelHealth } from './pane_helpers.js';
import { syncCLIHealth } from './connect.js';
import { initProcessBar } from './process_bar.js';
import { createWorkbench } from './workbench.js';
import { heroSrcForTheme } from './welcome.js';
import { installThreadRestore } from './thread_restore.js';
import { threadDots } from './seat_status.js';

const find = id => document.getElementById(id);

const THEMES = [
  { id: 'dark', icon: 'moon', name: ['黑曜暗色', 'Obsidian'] },
  { id: 'light', icon: 'sun', name: ['极简亮色', 'Daylight'] },
  { id: 'morandi', icon: 'palette', name: ['护眼莫兰迪', 'Morandi'] }
];

const THEME_KEY = 'tongtou_theme_v1';
const LAST_THREAD_KEY = 'tongtou_last_thread_v1';
const TAB_THREAD_KEY = 'tongtou.tab_thread';
const TAB_WORKTREE_KEY = 'tongtou.tab_worktree_id';
const TAB_TITLE_KEY = 'tongtou.tab_title';
let currentThemeIdx = 0;
let syncToolbarTheme = null;

function applyTheme(themeId) {
  const idx = THEMES.findIndex(x => x.id === themeId);
  currentThemeIdx = idx >= 0 ? idx : 0;
  const cur = THEMES[currentThemeIdx];
  document.documentElement.dataset.theme = cur.id;
  document.querySelectorAll('.hero-prism').forEach(img => { /** @type {HTMLImageElement} */ (img).src = heroSrcForTheme(cur.id); });
  try { localStorage.setItem(THEME_KEY, cur.id); } catch {}
  const button = find('theme');
  localize(button, 'title', ['点击切换主题（黑曜 / 亮色 / 莫兰迪）', 'Cycle theme (Obsidian / Daylight / Morandi)']);
  button.replaceChildren(icon(cur.icon), el('span', '', cur.name));
  button.onclick = () => cycleTheme();
  syncToolbarTheme?.(cur);
}

function cycleTheme() {
  applyTheme(THEMES[(currentThemeIdx + 1) % THEMES.length].id);
}

function renderThreadList(threads, activeId, onSelect, onDelete) {
  const list = find('thread-list');
  if (!threads.length) {
    list.replaceChildren(el('p', 'rail-empty', ['暂无会话记录，在右侧开始第一轮协作', 'No threads yet. Start on the right.']));
    return;
  }
  list.replaceChildren(...threads.map(th => {
    const del = el('button', 'thread-del', icon('trash'));
    del.type = 'button';
    localize(del, 'title', ['删除会话', 'Delete thread']);
    del.onclick = e => {
      e.stopPropagation();
      onDelete(th.id);
    };
    const item = el('div', 'thread-item' + (th.id === activeId ? ' is-active' : ''),
      el('span', 'thread-mode-tag', th.mode === 'solo' ? '1P' : th.mode === 'dual' ? '2P' : th.mode === 'quad' ? '4P' : '3P'),
      el('span', 'thread-title', th.title), threadDots(th),
      del);
    item.dataset.id = th.id;
    item.onclick = () => onSelect(th.id);
    return item;
  }));
}

const briefFields = () => document.querySelectorAll('textarea.brief-text:not([readonly])');

function collectTabDrafts(ctx) {
  const panes = ctx.collectPaneDrafts();
  const briefs = Array.from(briefFields(), field => /** @type {HTMLTextAreaElement} */ (field).value);
  if (!Object.keys(panes).length && !briefs.some(Boolean)) return;
  const mode = document.querySelector('.stage')?.getAttribute('data-mode');
  return { panes, briefs, thread: ctx.getActiveThreadId(), mode };
}

function restoreTabDrafts(ctx, wb, drafts) {
  if (['solo', 'dual', 'trio', 'quad'].includes(drafts.mode)) wb.applyMode(drafts.mode);
  const fill = (input, value) => {
    if (input && typeof value === 'string' && value) {
      input.value = input.value ? value + '\n\n' + input.value : value;
      input.dispatchEvent(new Event('input', { bubbles: true }));
    }
  };
  document.querySelectorAll('.pane[data-role]').forEach(pane => {
    fill(pane.querySelector('.pane-direct-input'), drafts.panes?.[pane.getAttribute('data-role')]);
  });
  if (Array.isArray(drafts.briefs) && drafts.briefs.some(Boolean)) {
    ctx.drawer.open('briefs');
    briefFields().forEach((input, i) => fill(input, drafts.briefs[i]));
  }
  notify(['已恢复本标签页的草稿，请核对后发送。', 'Drafts restored. Review before sending.']);
}

async function start() {
  const shell = find('shell');
  const narrow = window.matchMedia('(max-width: 960px)');
  const fitRail = () => shell.classList.toggle('rail-collapsed', narrow.matches);
  fitRail();
  narrow.addEventListener('change', fitRail);
  const railToggle = find('rail-toggle');
  railToggle.replaceChildren(icon('panelLeft'));
  localize(railToggle, 'title', ['折叠左侧边栏 (⌘B)', 'Collapse sidebar (⌘B)']);
  railToggle.onclick = () => shell.classList.toggle('rail-collapsed');
  let drawerCtrl = null;
  window.addEventListener('keydown', e => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'b') {
      e.preventDefault();
      shell.classList.toggle('rail-collapsed');
    } else if ((e.metaKey || e.ctrlKey) && e.key === '/') {
      e.preventDefault();
      drawerCtrl?.open('guide');
    }
  });

  let savedTheme = 'dark';
  try { savedTheme = localStorage.getItem(THEME_KEY) || 'dark'; } catch {}
  applyTheme(savedTheme);
  await ensurePaired();
  await import('./autonomous.js');
  await import('./pane_activity.js');
  localize(find('locale'), 'aria-label', ['切换语言', 'Switch language']);
  find('locale').onclick = () => {
    const next = t('en', 'zh-CN');
    try { localStorage.setItem('tongtou_locale_v1', next); } catch {}
    setLanguage(next);
    wb?.refreshModels();
  };

  let savedTabWorktree = '';
  let savedTabTitle = '';
  try {
    sessionStorage.removeItem('tongtou.tab_worktree');
    savedTabWorktree = sessionStorage.getItem(TAB_WORKTREE_KEY) || '';
    savedTabTitle = sessionStorage.getItem(TAB_TITLE_KEY) || '';
  } catch {}
  const wsBootPath = savedTabWorktree ? '/workspace?path_id=' + encodeURIComponent(savedTabWorktree) : '/workspace';

  const [modelsResp, wsResp, threadsResp, historyResp, snapResp] = await Promise.all([
    api('/models'),
    api(wsBootPath).catch(() => savedTabWorktree
      ? { path_id: savedTabWorktree, unavailable: true, is_git: false, files: [] }
      : { path_id: '', is_git: false, files: [] }),
    api('/threads').catch(() => ({ threads: [] })),
    api('/history').catch(() => ({ packs: [], audit: { count: 0, valid: true } })),
    api('/snapshot').catch(() => ({ locale: 'zh-CN', version: '' }))
  ]);

  let activeThreadId = '';
  let wb = null;
  let palette = null;
  let navSeq = 0;
  let wsReqSeq = 0;
  let listSeq = 0;
  const restore = installThreadRestore(openThread, () => wb.isBusy() || wb.isWorkspaceSwitching());
  const removing = new Set();

  const ctx = {
    models: modelsResp.models || [],
    lineup: modelsResp.lineup || {},
    keychainSupported: Boolean(modelsResp.keychain_supported),
    guidance: Array.isArray(modelsResp.guidance) ? modelsResp.guidance : [],
    mcp: modelsResp.mcp || {},
    workspace: wsResp,
    windowTitle: savedTabTitle,
    setWindowTitle: title => {
      ctx.windowTitle = (title || '').trim();
      try {
        if (ctx.windowTitle) sessionStorage.setItem(TAB_TITLE_KEY, ctx.windowTitle);
        else sessionStorage.removeItem(TAB_TITLE_KEY);
      } catch {}
      wb?.syncProjectTitle?.();
    },
    history: historyResp,
    drawer: null,
    cycleTheme,
    getCurrentTheme: () => THEMES[currentThemeIdx],
    onThemeSync: fn => { syncToolbarTheme = fn; fn(THEMES[currentThemeIdx]); },
    openPalette: () => palette?.open(),
    isPaletteOpen: () => palette?.isOpen(),
    nextWsSeq: () => ++wsReqSeq,
    curWsSeq: () => wsReqSeq,
    isCurrentWsSeq: s => s === wsReqSeq,
    getActiveThreadId: () => wb?.getCurrentThreadId?.() || activeThreadId,
    isThreadPending: () => wb?.isThreadPending?.(),
    getLockedWorktree: () => wb?.getLockedWorktree?.() || '',
    isWorkspaceSwitching: () => wb?.isWorkspaceSwitching?.(),
    markWorkspaceUnavailable: badPath => wb?.markWorkspaceUnavailable?.(badPath),
    invalidateNav: () => {
      restore.leave(activeThreadId);
      document.querySelector('.thread-item.is-active')?.classList.remove('is-active');
      navSeq++;
      wsReqSeq++;
      activeThreadId = '';
      try {
        sessionStorage.setItem(TAB_THREAD_KEY, '');
        localStorage.setItem(LAST_THREAD_KEY, '');
      } catch {}
    },
    updateModels: next => {
      ctx.models = mergeModelHealth(ctx.models, next);
      syncCLIHealth(ctx.models);
      updateRailBadges();
      wb?.refreshModels();
    },
    updateWorkspace: (next, opts = {}) => {
      const prevPath = ctx.workspace?.path_id || '';
      ctx.workspace = next;
      try {
        if (next?.path_id) sessionStorage.setItem(TAB_WORKTREE_KEY, next.path_id);
        else sessionStorage.removeItem(TAB_WORKTREE_KEY);
      } catch {}
      wb?.onWorkspaceChanged?.(prevPath, next?.path_id || '', Boolean(opts.explicitRebind));
      window.dispatchEvent(new CustomEvent('tongtou:worktree-changed', { detail: { worktree: next?.path_id || '' } }));
      wb?.syncProjectTitle?.();
    },
    refreshHistory: async () => {
      ctx.history = await api('/history').catch(() => ctx.history);
    },
    refreshThreads: async selectId => {
      if (selectId !== undefined) {
        activeThreadId = selectId;
        try {
          sessionStorage.setItem(TAB_THREAD_KEY, selectId || '');
          localStorage.setItem(LAST_THREAD_KEY, selectId || '');
        } catch {}
      }
      const seq = ++listSeq;
      const res = await api('/threads').catch(() => null);
      if (!res || seq !== listSeq) return;
      renderThreadList(res.threads || [], activeThreadId, openThread, deleteThread);
      wb.refreshSeatDots();
    }
  };

  ctx.drawer = createDrawerController(ctx);
  drawerCtrl = ctx.drawer;

  function updateRailBadges() {
    const clis = ctx.models.filter(m => m.group === 'cli');
    const cliReady = clis.filter(m => modelHealth(m) === 'ready').length;
    const pending = clis.filter(m => {
      const health = modelHealth(m);
      return health === 'needs_auth' || health === 'api_env_present';
    }).length;
    const missing = clis.filter(m => modelHealth(m) === 'missing').length;
    const attention = clis.length - cliReady - pending - missing;
    const total = ctx.models.filter(m => m.group !== 'simulated').length;
    const badge = el('span', 'rail-count', `CLI ●${cliReady} ▲${pending + attention} ○${missing}`);
    localize(badge, 'title', [
      `${cliReady} 就绪 · ${pending} 已安装（登录未核实） · ${attention} 待处理 · ${missing} 未安装（共 ${total} 个模型通道）`,
      `${cliReady} ready · ${pending} installed, login unverified · ${attention} need attention · ${missing} not installed (${total} model channels)`
    ]);
    find('open-models').replaceChildren(
      icon('sliders'),
      el('span', 'rail-link-text', ['模型与密钥', 'Models & Keys']),
      badge);
  }

  find('new-thread').replaceChildren(icon('plus'), el('span', '', ['新建协作会话', 'New Thread']));
  const pendingDots = el('span', 'thread-dots');
  pendingDots.id = 'pending-dots';
  pendingDots.hidden = true;
  find('threads-heading').replaceChildren(el('span', '', ['最近会话', 'Recent Threads']), pendingDots, restore.button);
  find('open-seal').replaceChildren(icon('shield'), el('span', 'rail-link-text', ['防篡改封条', 'Seal & Verify']));
  find('open-mcp').replaceChildren(icon('plug'), el('span', 'rail-link-text', ['MCP 连接', 'MCP & Audit']));
  find('open-briefs').replaceChildren(icon('file'), el('span', 'rail-link-text', ['简报桥', 'Brief Bridge']));
  find('open-guide').replaceChildren(icon('help'), el('span', 'rail-link-text', ['快速指南与快捷键', 'Quick Guide']));

  find('open-models').onclick = () => ctx.drawer.open('models');
  find('open-seal').onclick = () => ctx.drawer.open('seal');
  find('open-mcp').onclick = () => ctx.drawer.open('mcp');
  find('open-briefs').onclick = () => ctx.drawer.open('briefs');
  find('open-guide').onclick = () => ctx.drawer.open('guide');
  updateRailBadges();

  find('version').textContent = snapResp.version || '1.1.1';

  wb = createWorkbench(ctx);
  if (ctx.workspace?.unavailable) {
    wb.markWorkspaceUnavailable?.(ctx.workspace.path_id);
  }
  ctx.runDemo = () => wb.runDemo();
  ctx.fillLeadInput = text => wb.fillLeadInput?.(text);

  palette = createCommandPalette(() => [
    { icon: 'plus', label: ['新建协作会话', 'New Thread'], keywords: 'new reset clear', badge: 'Thread', run: () => find('new-thread').click() },
    { icon: 'columns', label: ['切换到 双席 1+1（1 名独立审席）', 'Switch to 2-Seat 1+1 (Single Reviewer)'], keywords: 'dual 2 seat pair side by side', badge: 'Layout', run: () => wb.applyMode('dual') },
    { icon: 'columns', label: ['切换到 一窗三屏 (Trio)', 'Switch to 1-Window 3-Pane (Trio)'], keywords: 'trio 3 pane multi', badge: 'Layout', run: () => wb.applyMode('trio') },
    { icon: 'layers', label: ['开启 +1 左下扩展屏（规划与独立终审 · 2×2 分屏）', 'Enable +1 Left-Bottom Extension (Planning & Audit · 2×2 Split)'], keywords: 'quad 4th blade extension claude', badge: 'Layout', run: () => wb.applyMode('quad') },
    { icon: 'solo', label: ['切换到 单屏专注模式 (Solo)', 'Switch to Solo Focus Mode'], keywords: 'solo 1 pane single', badge: 'Layout', run: () => wb.applyMode('solo') },
    { icon: 'play', label: ['立即运行五步协同离线演示', 'Run 5-Step Offline Convergence Demo'], keywords: 'demo simulate converge test', badge: 'Action', run: () => wb.runDemo() },
    { icon: 'shield', label: ['给当前结论加盖 Ed25519 防篡改封条', 'Seal Current Run with Ed25519'], keywords: 'seal pack proof sign', badge: 'Security', run: () => wb.runSeal() },
    { icon: 'download', label: ['导出当前会话为 Markdown 报告', 'Export Thread as Markdown Report'], keywords: 'export markdown download md', badge: 'Export', run: () => wb.exportMarkdown() },
    { icon: 'sliders', label: ['打开 模型与密钥中心（15+ 国内外模型）', 'Open Models & Keys (15+ Models)'], keywords: 'models keys api cli deepseek qwen kimi glm', badge: 'Drawer', run: () => ctx.drawer.open('models') },
    { icon: 'git', label: ['打开 项目工作区与实时 Git Diff', 'Open Workspace & Live Git Diff'], keywords: 'git diff workspace folder branch', badge: 'Drawer', run: () => ctx.drawer.open('workspace') },
    { icon: 'box', label: ['打开 防篡改封条与离线验真', 'Open Seal & Verify Center'], keywords: 'verify evidence tamper ed25519', badge: 'Drawer', run: () => ctx.drawer.open('seal') },
    { icon: 'plug', label: ['打开 MCP 接入配置与审计账本', 'Open MCP Connect & Audit Ledger'], keywords: 'mcp claude codex cursor audit', badge: 'Drawer', run: () => ctx.drawer.open('mcp') },
    { icon: 'help', label: ['打开 一窗三屏快速指南与快捷键', 'Open Quick Guide & Shortcuts'], keywords: 'help guide learn tutorial shortcuts', badge: 'Help', run: () => ctx.drawer.open('guide') },
    { icon: 'moon', label: ['主题：黑曜暗色 (Obsidian Dark)', 'Theme: Obsidian Dark'], keywords: 'theme dark obsidian', badge: 'Theme', run: () => applyTheme('dark') },
    { icon: 'sun', label: ['主题：极简亮色 (Daylight Porcelain)', 'Theme: Daylight Porcelain'], keywords: 'theme light white', badge: 'Theme', run: () => applyTheme('light') },
    { icon: 'palette', label: ['主题：护眼莫兰迪 (Morandi Studio)', 'Theme: Morandi Studio'], keywords: 'theme morandi warm paper', badge: 'Theme', run: () => applyTheme('morandi') },
    ...ctx.models.map(m => ({
      icon: m.group === 'cli' ? 'zap' : 'key',
      label: [`左席主写切换为：${m.label}`, `Set Lead Seat to: ${m.label}`],
      keywords: `model lead ${m.name} ${m.vendor} ${m.route}`,
      badge: modelBadge(m).text,
      run: () => wb.setLeadRoute(m.route)
    }))
  ]);

  find('new-thread').onclick = () => {
    wb.newThread();
    ctx.refreshThreads('');
  };

  async function openThread(id, reopening = false) {
    if (id === activeThreadId || removing.has(id)) return;
    const seq = ++navSeq;
    try {
      const th = await api('/threads/get?id=' + encodeURIComponent(id));
      if (seq !== navSeq || removing.has(id) || th.id !== id || !find('shell')) return;
      if (reopening && (wb.isBusy() || wb.isWorkspaceSwitching())) return;
      if (!reopening) restore.leave(activeThreadId);
      restore.forget(id);
      activeThreadId = id;
      try {
        sessionStorage.setItem(TAB_THREAD_KEY, id);
        localStorage.setItem(LAST_THREAD_KEY, id);
      } catch {}
      await wb.loadThread(th);
      if (seq !== navSeq) return;
      ctx.refreshThreads(id);
    } catch (err) {
      if (err.status === 404) restore.forget(id);
      if (seq === navSeq) notify(err.translations || err.message, true);
    }
  }

  async function deleteThread(id) {
    if (removing.has(id)) return;
    removing.add(id);
    try {
      const res = await api('/threads/delete', { id });
      restore.forget(id);
      if (activeThreadId === id) {
        activeThreadId = '';
        try {
          sessionStorage.setItem(TAB_THREAD_KEY, '');
          localStorage.setItem(LAST_THREAD_KEY, '');
        } catch {}
        wb.newThread();
      }
      ++listSeq;
      renderThreadList(res.threads || [], activeThreadId, openThread, deleteThread);
      wb.refreshSeatDots();
    } catch (err) {
      notify(err.translations || err.message, true);
    } finally {
      removing.delete(id);
    }
  }

  const initialThreads = threadsResp.threads || [];
  renderThreadList(initialThreads, activeThreadId, openThread, deleteThread);
  let savedLocale = '';
  try { savedLocale = localStorage.getItem('tongtou_locale_v1') || ''; } catch {}
  const browserLocale = (navigator.language || '').toLowerCase().startsWith('zh') ? 'zh-CN' : 'en';
  setLanguage(savedLocale || snapResp.locale || browserLocale);
  wb.refreshModels();
  initProcessBar(ctx);

  const drafts = resumeDrafts(() => collectTabDrafts(ctx));
  if (!isExplicitNewTab && initialThreads.length > 0) {
    let savedId = null;
    try {
      const tabId = sessionStorage.getItem(TAB_THREAD_KEY);
      savedId = tabId !== null ? tabId : localStorage.getItem(LAST_THREAD_KEY);
    } catch {}
    savedId = drafts?.thread ?? savedId;
    const targetId = savedId === null
      ? initialThreads[0].id
      : (savedId && initialThreads.some(x => x.id === savedId) ? savedId : '');
    if (targetId) {
      await openThread(targetId);
    }
  }
  if (drafts && document.getElementById('shell')) {
    restoreTabDrafts(ctx, wb, drafts);
    draftsRestored();
  }
  if (!drafts && find('shell')) wb.showOnboarding();
}

start().catch(error => {
  const box = find('error');
  if (!box) return;
  box.replaceChildren(el('span', '', error.translations || error.message));
  box.hidden = false;
});
