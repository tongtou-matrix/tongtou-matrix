import { api } from './api.js';
import { notify } from './dom.js';
import { setLanguage } from './i18n.js';
import { loadCmdHistory, loadPaneFont, pushCmdHistory, savePaneFont } from './utils/export.js';
import {
  defaultVariantFor,
  deriveMode,
  getEnabledReadyModels,
  inferSeatsFromThread,
  nextAvailableRole
} from './utils/seats.js';

export const THEME_KEY = 'tongtou_theme_v1';
export const LOCALE_KEY = 'tongtou_locale_v1';
export const LAST_THREAD_KEY = 'tongtou_last_thread_v1';
export const TAB_THREAD_KEY = 'tongtou.tab_thread';
export const TAB_WORKTREE_KEY = 'tongtou.tab_worktree';

export const THEMES = [
  { id: 'light', icon: 'sun', name: ['极简亮色', 'Light'] },
  { id: 'dark', icon: 'moon', name: ['黑曜暗色', 'Dark'] },
  { id: 'morandi', icon: 'palette', name: ['莫兰迪', 'Morandi'] }
];

export function createStore() {
  const listeners = new Map();

  const state = {
    view: 'loading', // 'loading' | 'onboarding' | 'workbench'
    version: '0.7.0',
    theme: 'light',
    locale: 'zh-CN',
    sidebarCollapsed: false,
    prefs: { onboarded: false, enabled_routes: [], primary_seat: null, default_workspace: '', theme: 'light', locale: '' },
    models: [],
    lineup: {},
    keychainSupported: false,
    mcp: {},
    providerTemplates: null,
    customProviderSpecs: {},
    workspace: { path: '', is_git: false, files: [] },
    worktreeUnavailable: '',
    permission: 'read_only', // 'read_only' | 'workspace'
    threads: [],
    activeThreadId: '',
    activeThread: null,
    activeSeats: [], // [{ role, route, model, effort }]
    zoomedRole: '',
    splitPct: 50,
    sendMode: 'primary', // 'primary' | 'blind' | 'converge'
    quotas: {},
    lifecycle: null,
    history: { packs: [], audit: { count: 0, valid: true } },
    envelopes: [],
    lastRunId: '',
    busyRoles: new Map(), // role -> { runId, execId, abort, startedAt }
    attachments: {}, // role -> string[]
    cmdHistory: loadCmdHistory(),
    paneFont: loadPaneFont(),
    threadGen: 0,
    wsSeq: 0,
    autonomous: {
      known: false,
      enabled: false,
      worktree: '',
      busy: false,
      guardrails: {
        claude_key: '1',
        codex_key: 'y+Enter',
        max_restarts: 2,
        deny_summary: ['rm -rf', 'sudo', 'git push', 'git commit', 'trust folder', 'login/billing']
      }
    }
  };

  const emit = (event, detail) => {
    listeners.get(event)?.forEach(fn => fn(detail));
    listeners.get('*')?.forEach(fn => fn(event, detail));
  };

  const on = (event, fn) => {
    if (!listeners.has(event)) listeners.set(event, new Set());
    listeners.get(event).add(fn);
    return () => listeners.get(event)?.delete(fn);
  };

  const getModel = route => state.models.find(m => m.route === route);
  const anyBusy = () => state.busyRoles.size > 0;

  function applyTheme(themeId, persist = true) {
    const cur = THEMES.find(x => x.id === themeId) || THEMES[0];
    state.theme = cur.id;
    document.documentElement.dataset.theme = cur.id;
    try { localStorage.setItem(THEME_KEY, cur.id); } catch {}
    emit('theme', cur);
    if (persist && state.prefs.onboarded && state.prefs.theme !== cur.id) {
      savePrefs({ ...state.prefs, theme: cur.id }).catch(() => {});
    }
  }

  function cycleTheme() {
    const idx = THEMES.findIndex(x => x.id === state.theme);
    applyTheme(THEMES[(idx + 1) % THEMES.length].id, true);
  }

  function applyLocale(lang, persist = true) {
    const next = lang === 'en' ? 'en' : 'zh-CN';
    state.locale = next;
    setLanguage(next);
    try { localStorage.setItem(LOCALE_KEY, next); } catch {}
    emit('locale', next);
    if (persist && state.prefs.onboarded && state.prefs.locale !== next) {
      savePrefs({ ...state.prefs, locale: next }).catch(() => {});
    }
  }

  function setModels(nextModels, meta = {}) {
    state.models = Array.isArray(nextModels) ? nextModels : [];
    if (meta.lineup) state.lineup = meta.lineup;
    if (typeof meta.keychain_supported === 'boolean') state.keychainSupported = meta.keychain_supported;
    if (meta.mcp) state.mcp = meta.mcp;
    emit('models');
  }

  async function savePrefs(nextPrefs) {
    const payload = {
      onboarded: Boolean(nextPrefs.onboarded),
      enabled_routes: Array.isArray(nextPrefs.enabled_routes) ? nextPrefs.enabled_routes : [],
      primary_seat: nextPrefs.primary_seat?.route ? {
        route: nextPrefs.primary_seat.route,
        model: nextPrefs.primary_seat.model || '',
        effort: nextPrefs.primary_seat.effort || ''
      } : null,
      default_workspace: nextPrefs.default_workspace || '',
      theme: nextPrefs.theme || state.theme || 'light',
      locale: nextPrefs.locale || state.locale || 'zh-CN'
    };
    const saved = await api('/prefs', payload, { method: 'PUT' });
    state.prefs = saved;
    emit('prefs', saved);
    return saved;
  }

  function buildInitialPrimarySeat() {
    const ps = state.prefs?.primary_seat;
    if (ps?.route) {
      const m = getModel(ps.route);
      if (m && m.ready) return [{ role: 'lead', route: ps.route, model: ps.model || defaultVariantFor(m).model, effort: ps.effort || '' }];
    }
    const ready = getEnabledReadyModels(state.models, state.prefs);
    if (ready.length > 0) {
      const first = ready[0];
      return [{ role: 'lead', route: first.route, ...defaultVariantFor(first) }];
    }
    return [];
  }

  function setWorkspace(next, { explicitRebind = false } = {}) {
    const prevPath = state.workspace?.path || '';
    state.workspace = next || { path: '', is_git: false, files: [] };
    if (explicitRebind && state.workspace.path && !state.workspace.unavailable) {
      state.worktreeUnavailable = '';
    }
    if (state.workspace.unavailable) {
      state.worktreeUnavailable = state.workspace.path || 'unavailable';
    }
    try {
      if (state.workspace.path) sessionStorage.setItem(TAB_WORKTREE_KEY, state.workspace.path);
      else sessionStorage.removeItem(TAB_WORKTREE_KEY);
    } catch {}
    if ((!state.workspace.path || state.worktreeUnavailable) && state.permission === 'workspace') {
      state.permission = 'read_only';
    } else if (prevPath !== state.workspace.path && state.workspace.path && !state.worktreeUnavailable) {
      state.permission = 'workspace';
    }
    if (prevPath !== state.workspace.path) {
      state.attachments = {};
    }
    window.dispatchEvent(new CustomEvent('tongtou:worktree-changed', {
      detail: { worktree: state.workspace.path || '' }
    }));
    emit('workspace', state.workspace);
  }

  async function refreshThreads() {
    const res = await api('/threads').catch(() => ({ threads: [] }));
    state.threads = res.threads || [];
    emit('threads');
  }

  async function refreshHistory() {
    state.history = await api('/history').catch(() => state.history);
    emit('history');
  }

  async function refreshQuotas() {
    const ws = state.workspace?.path ? '?worktree=' + encodeURIComponent(state.workspace.path) : '';
    const res = await api('/quotas' + ws).catch(() => null);
    if (res?.quotas) {
      state.quotas = res.quotas;
      emit('quotas');
    }
  }

  async function persistThreadSeats() {
    if (!state.activeThreadId || !state.activeSeats.length) return;
    await api('/threads/seats', {
      thread_id: state.activeThreadId,
      seats: state.activeSeats
    }).catch(() => {});
  }

  async function addReviewerSeat(route, variant = null) {
    if (state.activeSeats.length >= 4) {
      notify(['最多同时打开 4 个席位', 'Maximum of 4 seats reached'], true);
      return false;
    }
    const role = nextAvailableRole(state.activeSeats);
    if (!role) return false;
    const m = getModel(route);
    if (!m || !m.ready) {
      notify(['所选模型尚未就绪，请先在配置页启用', 'Selected model is not ready'], true);
      return false;
    }
    const v = variant || defaultVariantFor(m);
    state.activeSeats = [...state.activeSeats, { role, route: m.route, model: v.model || '', effort: v.effort || '' }];
    emit('seats');
    await persistThreadSeats();
    return true;
  }

  async function removeSeat(role) {
    if (role === 'lead') return;
    if (state.busyRoles.has(role)) {
      notify(['该席位正在运行中，请先停止', 'Stop this seat before closing it'], true);
      return;
    }
    state.activeSeats = state.activeSeats.filter(s => s.role !== role);
    if (state.zoomedRole === role) state.zoomedRole = '';
    if (state.activeSeats.length <= 1) state.sendMode = 'primary';
    emit('seats');
    await persistThreadSeats();
  }

  async function updateSeat(role, nextCfg) {
    if (state.busyRoles.has(role)) {
      notify(['席位运行中已锁定，请先停止后再切换模型', 'Seat is locked while running; stop it first'], true);
      return false;
    }
    const idx = state.activeSeats.findIndex(s => s.role === role);
    const prev = idx >= 0 ? state.activeSeats[idx] : null;
    const updated = { role, route: nextCfg.route, model: nextCfg.model || '', effort: nextCfg.effort || '' };
    const nextList = idx >= 0
      ? state.activeSeats.map((s, i) => (i === idx ? updated : s))
      : [...state.activeSeats, updated];

    const hasHistory = Boolean(state.activeThreadId && state.activeThread?.turns?.length);
    if (prev && hasHistory && (prev.route !== updated.route || prev.model !== updated.model)) {
      try {
        const res = await api('/seat/swap', {
          thread_id: state.activeThreadId,
          role,
          from_route: prev.route,
          from_model: prev.model || '',
          to_route: updated.route,
          to_model: updated.model || '',
          to_effort: updated.effort || '',
          permission: state.permission,
          seats: nextList
        });
        if (res.envelope) state.envelopes.push(res.envelope);
        if (res.warning_zh) notify([res.warning_zh, res.warning_en], true);
      } catch (err) {
        notify(err.translations || err.message, true);
        return false;
      }
    }
    state.activeSeats = nextList;
    emit('seats');
    await persistThreadSeats();
    return true;
  }

  function startNewThread(customSeats = null) {
    state.threadGen++;
    state.activeThreadId = '';
    state.activeThread = null;
    state.envelopes = [];
    state.lifecycle = null;
    state.lastRunId = '';
    state.zoomedRole = '';
    state.sendMode = 'primary';
    state.attachments = {};
    state.activeSeats = customSeats ? customSeats.map(s => ({ ...s })) : buildInitialPrimarySeat();
    try {
      sessionStorage.setItem(TAB_THREAD_KEY, '');
      localStorage.setItem(LAST_THREAD_KEY, '');
    } catch {}
    emit('thread-loaded', null);
    emit('threads');
  }

  async function openThread(id) {
    const gen = ++state.threadGen;
    const th = await api('/threads/get?id=' + encodeURIComponent(id));
    if (gen !== state.threadGen) return;
    state.activeThreadId = th.id;
    state.activeThread = th;
    state.lifecycle = th.lifecycle || null;
    state.envelopes = [];
    for (const turn of (th.turns || [])) {
      if (Array.isArray(turn.envelopes)) state.envelopes.push(...turn.envelopes);
    }
    state.lastRunId = th.turns?.length ? (th.turns[th.turns.length - 1].run_id || '') : '';
    state.zoomedRole = '';
    state.attachments = {};
    state.activeSeats = inferSeatsFromThread(th, state.models, state.prefs.primary_seat);
    if (state.activeSeats.length <= 1) state.sendMode = 'primary';
    try {
      sessionStorage.setItem(TAB_THREAD_KEY, th.id);
      localStorage.setItem(LAST_THREAD_KEY, th.id);
    } catch {}
    if (th.worktree && th.worktree !== state.workspace?.path) {
      const ws = await api('/workspace', { path: th.worktree, tab_only: true, thread_id: th.id }).catch(() => null);
      if (ws && gen === state.threadGen) setWorkspace(ws, { explicitRebind: true });
    }
    emit('thread-loaded', th);
    emit('threads');
  }

  async function deleteThread(id) {
    const res = await api('/threads/delete', { id });
    state.threads = res.threads || [];
    if (state.activeThreadId === id) {
      startNewThread();
    } else {
      emit('threads');
    }
  }

  function recordCmd(text) {
    state.cmdHistory = pushCmdHistory(state.cmdHistory, text);
  }

  function adjustFont(delta) {
    state.paneFont = savePaneFont(state.paneFont + delta);
    document.documentElement.style.setProperty('--pane-font-size', `${state.paneFont}px`);
  }

  function setView(nextView) {
    state.view = nextView;
    emit('view', nextView);
  }

  function toggleSidebar() {
    state.sidebarCollapsed = !state.sidebarCollapsed;
    emit('sidebar', state.sidebarCollapsed);
  }

  function setZoomed(role) {
    state.zoomedRole = state.zoomedRole === role ? '' : role;
    emit('seats');
  }

  function currentMode() {
    return deriveMode(state.activeSeats.length);
  }

  return {
    state, on, emit, getModel, anyBusy,
    applyTheme, cycleTheme, applyLocale, setModels, savePrefs,
    buildInitialPrimarySeat, setWorkspace, refreshThreads, refreshHistory, refreshQuotas,
    addReviewerSeat, removeSeat, updateSeat, persistThreadSeats,
    startNewThread, openThread, deleteThread,
    recordCmd, adjustFont, setView, toggleSidebar, setZoomed, currentMode
  };
}
