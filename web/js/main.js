import { api, buildNewTabHref, isExplicitNewTab } from './api.js';
import { el, notify } from './dom.js';
import { createStore, LAST_THREAD_KEY, LOCALE_KEY, TAB_THREAD_KEY, TAB_WORKTREE_KEY, THEME_KEY } from './store.js';
import { createAutonomousController } from './views/autonomous.js';
import { createDrawerController } from './views/drawers.js';
import { renderOnboarding } from './views/onboarding.js';
import { openCommandPalette } from './views/palette.js';
import { createSidebar } from './views/sidebar.js';
import { createStreamController } from './views/stream.js';
import { createToolbar } from './views/toolbar.js';
import { createWorkspaceGrid } from './views/workspace_grid.js';

async function boot() {
  const app = document.getElementById('app');
  const store = createStore();

  let savedTheme = '';
  let savedLocale = '';
  let savedTabWorktree = '';
  try {
    savedTheme = localStorage.getItem(THEME_KEY) || '';
    savedLocale = localStorage.getItem(LOCALE_KEY) || '';
    savedTabWorktree = sessionStorage.getItem(TAB_WORKTREE_KEY) || '';
  } catch {}
  store.applyTheme(savedTheme || 'light', false);
  const browserLocale = (navigator.language || '').toLowerCase().startsWith('zh') ? 'zh-CN' : 'en';
  store.applyLocale(savedLocale || browserLocale, false);
  document.documentElement.style.setProperty('--pane-font-size', `${store.state.paneFont}px`);

  const wsBootPath = savedTabWorktree ? '/workspace?worktree=' + encodeURIComponent(savedTabWorktree) : '/workspace';

  const [prefsResp, modelsResp, wsResp, threadsResp, historyResp, snapResp] = await Promise.all([
    api('/prefs').catch(() => ({ onboarded: false, enabled_routes: [] })),
    api('/models'),
    api(wsBootPath).catch(() => savedTabWorktree
      ? { path: savedTabWorktree, unavailable: true, is_git: false, files: [] }
      : { path: '', is_git: false, files: [] }),
    api('/threads').catch(() => ({ threads: [] })),
    api('/history').catch(() => ({ packs: [], audit: { count: 0, valid: true } })),
    api('/snapshot').catch(() => ({ locale: 'zh-CN', version: '0.7.0' }))
  ]);

  store.state.version = snapResp.version || '0.7.0';
  store.state.prefs = prefsResp;
  if (prefsResp.theme && !savedTheme) store.applyTheme(prefsResp.theme, false);
  if (prefsResp.locale) store.applyLocale(prefsResp.locale, false);
  else if (!savedLocale && snapResp.locale) store.applyLocale(snapResp.locale, false);

  store.setModels(modelsResp.models || [], modelsResp);
  store.setWorkspace(wsResp);
  store.state.threads = threadsResp.threads || [];
  store.state.history = historyResp;

  const autoCtrl = createAutonomousController(store);
  let grid = null;
  let drawers = null;

  const streamCtrl = createStreamController(store, {
    getPane: role => grid?.getPane(role),
    onOpenSeal: receiptNode => drawers?.open('trust', receiptNode)
  });

  drawers = createDrawerController(store, { streamCtrl });

  const openPalette = () => openCommandPalette(store, {
    streamCtrl, autoCtrl, onOpenDrawer: kind => drawers.open(kind)
  });

  const sidebar = createSidebar(store, {
    onNewThread: () => store.startNewThread(),
    onOpenThread: id => store.openThread(id).catch(err => notify(err.translations || err.message, true)),
    onDeleteThread: id => store.deleteThread(id).catch(err => notify(err.translations || err.message, true)),
    onOpenDrawer: kind => drawers.open(kind)
  });

  const toolbar = createToolbar(store, {
    autoCtrl,
    streamCtrl,
    onOpenDrawer: kind => drawers.open(kind),
    onOpenPalette: openPalette,
    onOpenLineup: () => drawers.openLineupModal()
  });

  grid = createWorkspaceGrid(store, {
    streamCtrl,
    onOpenModels: () => drawers.open('models'),
    onOpenWorkspace: () => drawers.open('workspace')
  });

  const shell = el('div', 'shell',
    sidebar.el,
    el('div', 'main-col', toolbar.el, grid.el));

  store.on('sidebar', collapsed => shell.classList.toggle('sidebar-collapsed', collapsed));
  store.on('threads', () => sidebar.renderThreads());
  store.on('models', () => { sidebar.syncMeta(); toolbar.sync(); grid.syncAll(); });
  store.on('prefs', () => { sidebar.syncMeta(); toolbar.sync(); grid.syncAll(); });
  store.on('theme', () => sidebar.syncMeta());
  store.on('locale', () => { sidebar.syncMeta(); sidebar.renderThreads(); toolbar.sync(); grid.syncAll(); });
  store.on('workspace', () => { toolbar.sync(); grid.syncAll(); });
  store.on('autonomous', () => toolbar.sync());
  store.on('busy', () => { toolbar.sync(); grid.syncAll(); });
  store.on('quotas', () => grid.syncAll());
  store.on('seats', () => { toolbar.sync(); grid.layout(); });
  store.on('thread-loaded', th => { toolbar.sync(); grid.reloadThread(th); });

  const renderView = view => {
    if (view === 'onboarding') {
      drawers.close();
      renderOnboarding(app, store, {
        onFinish: () => store.setView('workbench'),
        onStartDemo: () => {
          store.setView('workbench');
          streamCtrl.runOfflineDemo();
        }
      });
    } else {
      app.replaceChildren(shell);
      toolbar.sync();
      grid.layout();
      autoCtrl.refresh();
      store.refreshQuotas();
    }
  };
  store.on('view', renderView);

  window.addEventListener('keydown', e => {
    if (store.state.view !== 'workbench') return;
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'b') {
      e.preventDefault();
      store.toggleSidebar();
    } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      openPalette();
    } else if (e.ctrlKey && !e.metaKey && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 't') {
      e.preventDefault();
      window.open(buildNewTabHref(), '_blank', 'noopener');
    } else if ((e.metaKey || e.ctrlKey) && (e.key === '=' || e.key === '+')) {
      e.preventDefault();
      store.adjustFont(1);
    } else if ((e.metaKey || e.ctrlKey) && e.key === '-') {
      e.preventDefault();
      store.adjustFont(-1);
    }
  });

  if (!prefsResp.onboarded) {
    store.setView('onboarding');
    return;
  }

  store.state.activeSeats = store.buildInitialPrimarySeat();
  store.setView('workbench');

  if (!isExplicitNewTab && store.state.threads.length > 0) {
    let savedId = null;
    try {
      const tabId = sessionStorage.getItem(TAB_THREAD_KEY);
      savedId = tabId !== null ? tabId : localStorage.getItem(LAST_THREAD_KEY);
    } catch {}
    const targetId = savedId === null
      ? store.state.threads[0].id
      : (savedId && store.state.threads.some(x => x.id === savedId) ? savedId : '');
    if (targetId) {
      await store.openThread(targetId).catch(() => {});
    }
  }
}

boot().catch(err => {
  const app = document.getElementById('app');
  if (app) {
    app.replaceChildren(el('div', 'fatal-banner', err?.translations || err?.message || String(err)));
  }
});
