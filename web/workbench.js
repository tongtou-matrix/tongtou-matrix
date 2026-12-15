import { api, apiStream, buildNewTabHref, el, icon, initialLaunchMode, localize, notify, receipt, t } from './api.js';
import { createLifecycleController } from './lifecycle.js';
import { createLineupController, roleFitBadge } from './lineup.js';
import { renderMarkdown, renderReasonTrace } from './markdown.js';

const SEAT_SPECS = [
  { role: 'lead', accent: 'lead', short: ['主写席', 'Lead'], title: ['主写席 · Lead', 'Lead'], hint: ['牵头设计、多向辩论与口径 A 归零综合', 'Primary plan, debate & Caliber-A synthesis'] },
  { role: 'deputy_a', accent: 'deputy-a', short: ['审席 A', 'Deputy A'], title: ['审席 A · 架构边界', 'Deputy A · Arch'], hint: ['独立盲审 + 全员多向质询 + 指纹表决', 'Blind review + cross-exam + sha256_16 vote'] },
  { role: 'deputy_b', accent: 'deputy-b', short: ['审席 B', 'Deputy B'], title: ['审席 B · 安全落地', 'Deputy B · Risk'], hint: ['独立盲审 + 安全回滚挑刺 + 指纹表决', 'Blind review + risk audit + sha256_16 vote'] },
  { role: 'blade', accent: 'blade', short: ['第 4 屏', '4th Blade'], title: ['第 4 刀刃 · 冷眼专席', '4th Blade'], hint: ['左侧下分屏专席，直击高难架构与安全前提', 'Left-bottom specialist blade for critical tasks'] }
];

const SOLO_CARDS = [
  {
    icon: 'zap',
    title: ['快速代码实现与模块化重构', 'Fast Code Implementation & Refactor'],
    prompt: ['请直接针对以下需求给出高内聚低耦合、清晰可直接落地的实现方案与代码：', 'Provide a modular, production-ready implementation for the following requirement:']
  },
  {
    icon: 'search',
    title: ['本地工程快速检索与排障', 'Fast Local Codebase Search & Debug'],
    prompt: ['请在当前绑定的项目目录中快速定位相关模块，梳理解释核心逻辑并排查潜在缺陷：', 'Locate the relevant module in this workspace, trace its core flow, and identify potential bugs:']
  },
  {
    icon: 'shield',
    title: ['单兵技术方案与边界自检', 'Focused Design & Edge-Case Check'],
    prompt: ['请审视我接下来的技术思路，直接指出性能瓶颈、异常边界遗漏与更优解法：', 'Review my design approach below and surface performance bottlenecks, missed edge cases, and cleaner alternatives:']
  }
];

const WORKFLOW_CARDS = [
  {
    icon: 'zap',
    title: ['五步全自动闭环（规划 → 互审 → 定盘 → 验真 → 封存）', '5-Step Auto Convergence (Plan → Review → Build → Verify → Close)'],
    prompt: ['请对当前项目的核心架构与上线前风险执行完整多向互审定盘：独立规划、全员交叉挑刺、口径 A 定盘稿与全席 blockers=0 验真签批。', 'Run full convergence: blind proposals, all-to-all cross-exam, Caliber-A synthesis, and blockers=0 verification.'],
    diff: false,
    converge: true
  },
  {
    icon: 'git',
    title: ['当前 Git 改动跨厂盲审', 'Blind-Review Live Git Diff'],
    prompt: ['请联合盲审我当前工作区的 Git Diff 代码改动：查逻辑缺陷、边界漏判、安全隐患与可维护性。', 'Blind-review my workspace Git Diff for logic bugs, missed edge cases, security risks, and maintainability.'],
    diff: true,
    converge: false
  },
  {
    icon: 'shield',
    title: ['上线前安全红队挑刺', 'Pre-Launch Security Red Team'],
    prompt: ['请对本项目的认证鉴权、命令执行、密钥零落盘、路径越界与防篡改边界做一次上线前红队安全排查。', 'Run a pre-launch security red-team audit across auth, command execution, secret handling, and path confinement.'],
    diff: false,
    converge: false
  }
];

const HISTORY_KEY = 'tongtou.cmd_history.v1';
const FONT_KEY = 'tongtou.pane_fonts.v1';

function loadCmdHistory() {
  try {
    const arr = JSON.parse(localStorage.getItem(HISTORY_KEY) || '[]');
    return Array.isArray(arr) ? arr.filter(x => typeof x === 'string' && x.trim()).slice(-100) : [];
  } catch {
    return [];
  }
}

function saveCmdHistory(list) {
  try { localStorage.setItem(HISTORY_KEY, JSON.stringify(list.slice(-100))); } catch {}
}

function loadPaneFonts() {
  try {
    const obj = JSON.parse(localStorage.getItem(FONT_KEY) || '{}');
    return obj && typeof obj === 'object' ? obj : {};
  } catch {
    return {};
  }
}

function savePaneFonts(map) {
  try { localStorage.setItem(FONT_KEY, JSON.stringify(map)); } catch {}
}

function defaultVariantFor(modelObj) {
  const vs = modelObj?.variants || [];
  const def = vs.find(v => v.default) || vs[0];
  return {
    model: def?.id || modelObj?.active_model || 'default',
    effort: def?.default_effort || modelObj?.default_effort || ''
  };
}

function pickDefaults(models) {
  const ready = route => models.find(m => m.route === route && m.ready);
  const firstReady = (excludeProviders = []) =>
    models.find(m => m.ready && m.group !== 'simulated' && !excludeProviders.includes(m.provider));

  const chosen = {};
  const usedProviders = [];
  const assign = (role, preferred) => {
    for (const r of preferred) {
      const m = ready(r);
      if (m && !usedProviders.includes(m.provider)) {
        chosen[role] = { route: m.route, ...defaultVariantFor(m) };
        usedProviders.push(m.provider);
        return;
      }
    }
    const fb = firstReady(usedProviders) || firstReady([]);
    if (fb) {
      chosen[role] = { route: fb.route, ...defaultVariantFor(fb) };
      usedProviders.push(fb.provider);
      return;
    }
    chosen[role] = { route: 'sim:offline', model: 'offline', effort: '' };
  };

  assign('lead', ['cli:agy', 'cli:claude', 'cli:codex', 'api:deepseek', 'api:openai', 'local:ollama']);
  assign('deputy_a', ['cli:grok', 'cli:claude', 'api:qwen', 'api:kimi', 'api:grok', 'local:ollama']);
  assign('deputy_b', ['cli:codex', 'cli:claude', 'cli:gemini', 'api:glm', 'api:openai', 'local:ollama']);
  // 4th Blade defaults to AGY's built-in Claude quota first, falling back to standalone official Claude CLI
  assign('blade', ['cli:agy-claude', 'cli:claude', 'api:deepseek', 'api:gemini', 'cli:gemini']);
  return chosen;
}

function effectiveClientProvider(m, selectedModel = '') {
  const mdl = (selectedModel || '').toLowerCase();
  if (mdl.startsWith('claude') || mdl === 'sonnet' || mdl === 'opus' || mdl === 'haiku') {
    return 'anthropic';
  }
  return m?.provider || 'unknown';
}

function effectiveClientVendor(m, selectedModel = '') {
  const mdl = (selectedModel || '').toLowerCase();
  if (m?.route === 'cli:agy' && mdl.startsWith('claude')) return 'Anthropic · AGY';
  return m?.vendor || '';
}

function gradeMeta(grade, activeSeats, models) {
  const byRoute = Object.fromEntries(models.map(m => [m.route, m]));
  const vendors = [...new Set(activeSeats.map(s => effectiveClientVendor(byRoute[s.route], s.model)).filter(Boolean))];
  if (grade === 'solo' || activeSeats.length <= 1) {
    return { cls: 'is-solo', text: ['单屏专注', 'Solo Focus'] };
  }
  if (grade === 'simulated' || grade === 'mixed_demo') {
    return { cls: 'is-demo', text: ['离线演示', 'Offline Demo'] };
  }
  if (grade === 'cross_vendor_independent') {
    const tip = vendors.length ? `${activeSeats.length} 厂独立盲审 · ${vendors.join(' / ')}` : `${activeSeats.length} 厂独立盲审`;
    const tipEN = vendors.length ? `${activeSeats.length} Vendors Independent · ${vendors.join(' / ')}` : `${activeSeats.length} Vendors Independent`;
    return { cls: 'is-good', text: [`${activeSeats.length} 厂独立`, `${activeSeats.length} Vendors`], tip: [tip, tipEN] };
  }
  if (grade === 'same_vendor_warning') {
    return { cls: 'is-warn', text: ['同厂告警', 'Same Vendor'], tip: ['同厂复核 · 建议切换不同厂商防自审', 'Same Vendor · Mix providers to avoid self-review'] };
  }
  return { cls: 'is-warn', text: ['多席辅助', 'Assisted Multi-Seat'] };
}

function computeClientGrade(activeSeats, models) {
  if (activeSeats.length <= 1) return 'solo';
  const byRoute = Object.fromEntries(models.map(m => [m.route, m]));
  const provs = activeSeats.map(s => effectiveClientProvider(byRoute[s.route], s.model));
  if (provs.every(p => p === 'simulated')) return 'simulated';
  if (provs.includes('simulated')) return 'mixed_demo';
  if (provs.slice(1).includes(provs[0])) return 'same_vendor_warning';
  if (new Set(provs).size === provs.length) return 'cross_vendor_independent';
  return 'assisted_review';
}

export function createWorkbench(ctx) {
  const toolbarEl = document.getElementById('toolbar');
  const rootEl = document.getElementById('workbench');

  let mode = 'trio';
  let zoomedRole = '';
  let focusedRole = 'lead';
  let targetRole = 'all';
  let splitRatio = 52;
  let speedPreset = ''; // '' | 'low' | 'medium' | 'high'
  let autoConverge = true;
  let permission = 'read_only';
  let redactOn = true;
  let attachDiff = false;
  let attachedFiles = [];
  let currentThreadId = '';
  let currentThreadObj = null;
  let currentEnvelopes = [];
  let lastRunId = '';
  let lastSealPackId = '';
  let masterStreaming = false;
  let masterAbortCtrl = null;
  let seatConfig = pickDefaults(ctx.models);
  let quotaMap = {};
  let leadCtxPct = 0;

  function anySeatBusy() {
    return masterStreaming || SEAT_SPECS.some(s => Boolean(paneUI[s.role]?.busy));
  }
  function ensureThreadId() {
    if (!currentThreadId) {
      const rnd = Math.random().toString(36).replace(/[^a-z0-9]/g, '').slice(0, 8);
      currentThreadId = 'th-' + rnd + Date.now().toString(36).slice(-5);
    }
    return currentThreadId;
  }

  // Command history state (ArrowUp / ArrowDown)
  let cmdHistory = loadCmdHistory();
  let historyIdx = -1;
  let draftBeforeHistory = '';

  // Per-pane font sizes (⌘+ / ⌘- / ⌘0)
  const paneFonts = loadPaneFonts();
  const paneUI = {};

  function activeRoles() {
    if (mode === 'solo') return ['lead'];
    if (mode === 'quad') return ['lead', 'deputy_a', 'deputy_b', 'blade'];
    return ['lead', 'deputy_a', 'deputy_b'];
  }

  function activeSeatPayload() {
    const roles = targetRole === 'all' || !activeRoles().includes(targetRole)
      ? activeRoles()
      : [targetRole];
    return roles.map(role => ({
      role,
      route: seatConfig[role].route,
      model: seatConfig[role].model || '',
      effort: seatConfig[role].effort || ''
    }));
  }

  // --- Toolbar ---
  const railExpandBtn = el('button', 'tool-btn rail-expand-btn', icon('panelLeft'), el('span', '', ['侧栏', 'Sidebar']));
  railExpandBtn.type = 'button';
  localize(railExpandBtn, 'title', ['展开左侧边栏 (⌘B)', 'Expand left sidebar (⌘B)']);
  railExpandBtn.onclick = () => document.getElementById('shell').classList.toggle('rail-collapsed');

  const projTopText = el('span', 'proj-top-name');
  const btnProjTop = el('button', 'tool-btn proj-top-btn', icon('folder'), projTopText);
  btnProjTop.type = 'button';
  localize(btnProjTop, 'title', ['当前绑定项目目录（点击切换目录或查看 Git 改动）', 'Active project folder (click to switch or inspect Git diff)']);
  btnProjTop.onclick = () => ctx.drawer.open('workspace');

  function syncProjectTitle() {
    const wsName = ctx.workspace?.name || (ctx.workspace?.path ? ctx.workspace.path.split('/').pop() : '');
    const customName = (ctx.windowTitle || '').trim();
    const displayLabel = customName ? (wsName ? `${customName} (${wsName})` : customName) : wsName;
    projTopText.textContent = displayLabel || t('未绑项目', 'No Folder');
    const modeTag = mode === 'solo' ? t('单屏', 'Solo') : (mode === 'quad' ? t('四席', '4-Pane') : t('三席', '3-Pane'));
    const runPrefix = anySeatBusy() ? t('● 运行中 · ', '● Running · ') : '';
    const projPart = displayLabel ? `${displayLabel} · ${modeTag}` : modeTag;
    document.title = `${runPrefix}${projPart} — Tongtou Matrix`;
  }

  const lampDot = el('span', 'lamp-dot');
  const lampText = el('span', 'lamp-text');
  const lampPill = el('div', 'lamp-pill', lampDot, lampText);

  const phaseStep1 = el('span', 'phase-step', ['① 规划', '① Plan']);
  const phaseStep2 = el('span', 'phase-step', ['② 互审', '② Review']);
  const phaseStep3 = el('span', 'phase-step', ['③ 定盘', '③ Converge']);
  const phaseStep4 = el('span', 'phase-step', ['④ 验真', '④ Verify']);
  const phaseStep5 = el('span', 'phase-step', ['⑤ 封存', '⑤ Seal']);
  const phaseBar = el('div', 'phase-stepper',
    phaseStep1, el('span', 'phase-sep', '›'),
    phaseStep2, el('span', 'phase-sep', '›'),
    phaseStep3, el('span', 'phase-sep', '›'),
    phaseStep4, el('span', 'phase-sep', '›'),
    phaseStep5);
  phaseBar.hidden = true;

  function setPhaseStep(step) {
    if (!step) {
      phaseBar.hidden = true;
      return;
    }
    phaseBar.hidden = false;
    [phaseStep1, phaseStep2, phaseStep3, phaseStep4, phaseStep5].forEach((node, idx) => {
      node.classList.toggle('is-active', idx + 1 === step);
      node.classList.toggle('is-done', idx + 1 < step);
    });
  }

  const btnSolo = el('button', 'seg-btn', icon('solo'), el('span', '', ['单屏', 'Solo']));
  btnSolo.type = 'button';
  const btnTrio = el('button', 'seg-btn', icon('columns'), el('span', '', ['一窗三屏', '3-Pane Trio']));
  btnTrio.type = 'button';
  const btnBlade = el('button', 'seg-btn blade-toggle', icon('layers'), el('span', '', ['+1 第4屏', '+1 Blade']));
  btnBlade.type = 'button';

  const btnNewWin = el('a', 'tool-btn new-win-btn', icon('external'), el('span', '', ['新开窗', 'New Tab']), el('kbd', 'kbd-inline', 'control+T'));
  btnNewWin.target = '_blank';
  btnNewWin.rel = 'noopener';
  btnNewWin.href = buildNewTabHref('trio');
  localize(btnNewWin, 'title', [
    '在浏览器新标签页打开独立并行窗口（继承当前单屏/三屏模式，快捷键 Control+T / ⌃T）',
    'Open an independent parallel workbench tab (inherits Solo/Trio mode, Control+T / ⌃T)'
  ]);
  window.addEventListener('keydown', e => {
    if (e.ctrlKey && !e.metaKey && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 't') {
      e.preventDefault();
      window.open(buildNewTabHref(mode), '_blank', 'noopener');
    }
  });

  function syncBusToCtx() {
    ctx.envelopes = currentEnvelopes;
  }

  const btnCross = el('button', 'tool-btn is-accent', icon('zap'), el('span', '', ['互审定盘', 'Converge']));
  btnCross.type = 'button';
  btnCross.hidden = true;
  localize(btnCross, 'title', ['让各席互相挑刺分歧、合成一致结论并完成全员验真签批', 'Run all-to-all cross-examination, synthesis, and sign-off vote']);

  const btnSynth = el('button', 'tool-btn', icon('sparkles'), el('span', '', ['仅合并', 'Quick Merge']));
  btnSynth.type = 'button';
  btnSynth.hidden = true;
  localize(btnSynth, 'title', ['跳过互审辩论，直接由主写席快速汇总各方要点', 'Skip debate and merge current drafts directly']);

  const btnSeal = el('button', 'tool-btn', icon('shield'), el('span', '', ['封存证明', 'Seal Proof']));
  btnSeal.type = 'button';
  btnSeal.hidden = true;
  localize(btnSeal, 'title', ['第⑤步：加盖本机 Ed25519 数字封条（改 1 个字节即验真失败）', 'Step 5: Stamp local Ed25519 tamper-evident seal']);

  const btnExport = el('button', 'tool-btn', icon('download'), el('span', '', ['导出 .md', 'Export .md']));
  btnExport.type = 'button';
  btnExport.hidden = true;
  localize(btnExport, 'title', ['导出完整多席发言、互审记录与定盘决议 Markdown', 'Export full session as Markdown']);

  const btnGit = el('button', 'tool-btn', icon('git'), el('span', '', ['Git 改动', 'Git Diff']));
  btnGit.type = 'button';
  localize(btnGit, 'title', ['查看或切换当前项目目录与未提交 Git 代码差异', 'Inspect active workspace and uncommitted Git diff']);
  btnGit.onclick = () => ctx.drawer.open('workspace');

  const btnCmdK = el('button', 'tool-btn cmdk-btn', icon('search'), el('kbd', 'kbd-inline', '⌘K'));
  btnCmdK.type = 'button';
  localize(btnCmdK, 'title', ['全局命令面板 (⌘K)', 'Command Palette (⌘K)']);
  btnCmdK.onclick = () => ctx.openPalette?.();

  const btnHelp = el('button', 'tool-btn', icon('help'));
  btnHelp.type = 'button';
  localize(btnHelp, 'title', ['快速指南、按钮说明与快捷键 (⌘/)', 'Quick Guide, Buttons & Shortcuts (⌘/)']);
  btnHelp.onclick = () => ctx.drawer.open('guide');

  const lifecycle = createLifecycleController({
    getThreadId: () => currentThreadId,
    setThreadId: id => { currentThreadId = id; },
    isStreaming: () => anySeatBusy(),
    getInputText: () => inputEl.value,
    getLeadSeat: () => seatConfig.lead,
    onRunStep: stepPrompt => startStream(stepPrompt, undefined, autoConverge ? 'converge' : 'blind'),
    onRefreshThreads: id => ctx.refreshThreads(id)
  });

  const lineup = createLineupController(ctx, {
    getSeatConfig: () => seatConfig,
    applyPreset: async seats => {
      if (anySeatBusy()) return;
      const hasHistory = Boolean(currentThreadId && currentThreadObj?.turns?.length);
      for (const st of seats) {
        if (!seatConfig[st.role]) continue;
        const prevCfg = { ...seatConfig[st.role] };
        const nextCfg = { route: st.route, model: st.model || '', effort: st.effort || '' };
        seatConfig[st.role] = nextCfg;
        paneUI[st.role]?.syncControls();
        if (hasHistory && prevCfg.route !== nextCfg.route) {
          await lineup.handleSwap({
            role: st.role, prevCfg, nextCfg: seatConfig[st.role],
            threadId: currentThreadId, hasHistory, isBusy: false,
            permission, activeSeats: activeSeatPayload(),
            onRevert: old => { seatConfig[st.role] = old; paneUI[st.role]?.syncControls(); },
            onEnvelope: env => { currentEnvelopes.push(env); syncBusToCtx(); }
          });
        }
      }
      lineup.syncButtonLabel();
      updateLamp();
      if (!currentThreadId && paneUI.lead?.stream.querySelector('.lead-welcome')) renderPaneEmpty('lead');
    }
  });

  function syncSeatLockStates() {
    const anyBusy = anySeatBusy();
    lineup.setLocked(anyBusy);
    btnSolo.disabled = masterStreaming;
    btnTrio.disabled = masterStreaming;
    btnBlade.disabled = masterStreaming;
    for (const spec of SEAT_SPECS) {
      const ui = paneUI[spec.role];
      if (!ui) continue;
      const lockPane = masterStreaming || ui.busy;
      ui.routeSel.disabled = lockPane;
      ui.modelSel.disabled = lockPane;
      ui.effortSel.disabled = lockPane;
    }
    syncProjectTitle();
  }

  toolbarEl.replaceChildren(
    el('div', 'toolbar-left',
      railExpandBtn,
      btnProjTop,
      el('div', 'mode-seg', btnSolo, btnTrio),
      btnBlade,
      btnNewWin,
      lineup.button,
      lampPill,
      phaseBar),
    el('div', 'toolbar-right', btnCross, btnSeal, btnExport, btnGit, btnCmdK, btnHelp)
  );

  function updateLamp(gradeOverride = '') {
    const allActive = activeRoles().map(role => ({ role, route: seatConfig[role].route, model: seatConfig[role].model }));
    const g = gradeOverride || computeClientGrade(allActive, ctx.models);
    const info = gradeMeta(g, allActive, ctx.models);
    lampPill.className = 'lamp-pill ' + info.cls;
    lampText.replaceChildren(el('span', '', info.text));
    if (info.tip) localize(lampPill, 'title', info.tip);
  }

  // --- Stage & Draggable Resizer ---
  const stage = el('div', 'stage');
  const splitter = el('div', 'stage-splitter');
  localize(splitter, 'title', ['拖拽调整左右分屏宽度（双击复位）', 'Drag to resize split (double-click to reset)']);

  function syncGridColumns() {
    if (zoomedRole || mode === 'solo') {
      stage.style.removeProperty('--left-fr');
      stage.style.removeProperty('--right-fr');
      splitter.hidden = true;
      return;
    }
    splitter.hidden = false;
    stage.style.setProperty('--left-fr', `${splitRatio}fr`);
    stage.style.setProperty('--right-fr', `${100 - splitRatio}fr`);
    splitter.style.left = `calc(${splitRatio}% - 3px)`;
  }

  splitter.ondblclick = () => { splitRatio = 52; syncGridColumns(); };
  splitter.onmousedown = e => {
    e.preventDefault();
    splitter.classList.add('is-dragging');
    const onMove = ev => {
      const rect = stage.getBoundingClientRect();
      if (rect.width < 400) return;
      const pct = ((ev.clientX - rect.left) / rect.width) * 100;
      splitRatio = Math.max(34, Math.min(68, Math.round(pct)));
      syncGridColumns();
    };
    const onUp = () => {
      splitter.classList.remove('is-dragging');
      window.removeEventListener('mousemove', onMove);
      window.removeEventListener('mouseup', onUp);
    };
    window.addEventListener('mousemove', onMove);
    window.addEventListener('mouseup', onUp);
  };

  function toggleZoom(role) {
    zoomedRole = zoomedRole === role ? '' : role;
    stage.dataset.zoom = zoomedRole ? 'single' : '';
    for (const spec of SEAT_SPECS) {
      const ui = paneUI[spec.role];
      const inMode = activeRoles().includes(spec.role);
      ui.el.hidden = zoomedRole ? spec.role !== zoomedRole : !inMode;
      ui.zoomBtn.replaceChildren(icon(zoomedRole === spec.role ? 'minimize' : 'maximize'));
    }
    syncGridColumns();
  }

  // --- Per-pane independent font zoom (⌘+ / ⌘- / ⌘0) ---
  function setFocusedPane(role) {
    focusedRole = role;
    for (const spec of SEAT_SPECS) {
      paneUI[spec.role]?.el.classList.toggle('is-focused-pane', spec.role === role);
    }
  }

  function applyPaneFont(role, px, announce = false) {
    const ui = paneUI[role];
    if (!ui) return;
    const clamped = Math.max(11, Math.min(28, Number(px) || 13.5));
    paneFonts[role] = clamped;
    ui.el.style.setProperty('--pane-font', clamped + 'px');
    if (role === 'lead') rootEl.style.setProperty('--lead-font', clamped + 'px');
    ui.fontBadge.textContent = clamped === 13.5 ? '' : `${Math.round(clamped)}px`;
    ui.fontBadge.hidden = clamped === 13.5;
    savePaneFonts(paneFonts);
    if (announce) {
      const spec = SEAT_SPECS.find(s => s.role === role);
      notify([`${spec.short[0]} 字体：${clamped}px（⌘0 复位）`, `${spec.short[1]} font: ${clamped}px (⌘0 reset)`]);
    }
  }

  window.addEventListener('keydown', e => {
    if (e.key === 'Escape' && zoomedRole && document.getElementById('drawer').hidden && !ctx.isPaletteOpen?.()) {
      toggleZoom('');
      return;
    }
    if ((e.metaKey || e.ctrlKey) && !e.altKey) {
      const targetRoleForZoom = activeRoles().includes(focusedRole) ? focusedRole : 'lead';
      const cur = Number(paneFonts[targetRoleForZoom]) || 13.5;
      if (e.key === '=' || e.key === '+') {
        e.preventDefault();
        applyPaneFont(targetRoleForZoom, Math.round(cur) + 1, true);
      } else if (e.key === '-' || e.key === '_') {
        e.preventDefault();
        applyPaneFont(targetRoleForZoom, Math.round(cur) - 1, true);
      } else if (e.key === '0') {
        e.preventDefault();
        applyPaneFont(targetRoleForZoom, 13.5, true);
      }
    }
  });

  // Target seat routing + attached files bar
  const targetBar = el('div', 'target-bar');
  const attachedBar = el('div', 'attached-bar');
  attachedBar.hidden = true;

  function renderAttachedChips() {
    if (!attachedFiles.length) {
      attachedBar.hidden = true;
      attachedBar.replaceChildren();
      return;
    }
    attachedBar.hidden = false;
    attachedBar.replaceChildren(...attachedFiles.map(rel => {
      const rm = el('button', 'attach-rm', '×');
      rm.type = 'button';
      rm.onclick = () => {
        attachedFiles = attachedFiles.filter(f => f !== rel);
        renderAttachedChips();
      };
      return el('span', 'attach-chip', icon('file'), el('code', '', rel), rm);
    }));
  }

  // Global speed switcher (● 各席默认 '' | ⚡ 极速 low | ⚖ 标准 medium | 🧠 深思 high)
  function setGlobalEffortGear(gear) {
    speedPreset = gear;
    for (const role of activeRoles()) {
      const m = ctx.models.find(x => x.route === seatConfig[role].route);
      const v = (m?.variants || []).find(x => x.id === seatConfig[role].model) || m?.variants?.[0];
      if (!v?.efforts?.length) continue;
      if (!speedPreset) {
        seatConfig[role].effort = v.default_effort || v.efforts[0].id;
      } else if (v.efforts.some(e => e.id === speedPreset)) {
        seatConfig[role].effort = speedPreset;
      }
      paneUI[role].syncControls();
    }
    renderTargetPills();
    const names = {
      '': ['● 各席最佳默认档', '● Per-Seat Defaults'],
      low: ['⚡ 极速 Low', '⚡ Fast Low'],
      medium: ['⚖ 标准 Medium', '⚖ Balanced Medium'],
      high: ['🧠 深思 High', '🧠 Deep High']
    };
    if (names[speedPreset]) {
      notify([`速度档已切至：${names[speedPreset][0]}`, `Speed preset: ${names[speedPreset][1]}`]);
    }
  }

  function renderTargetPills() {
    const roles = activeRoles();
    const gears = [
      { id: '', label: ['● 默认', '● Default'], tip: ['各席自动使用官方最佳默认档（AGY Neon 深思 · Grok 4.6 标准 · Codex Astra 深思），无需每次手选', 'Use each seat’s recommended default tier automatically'] },
      { id: 'low', label: ['⚡ 极速', '⚡ Fast'], tip: ['一键将当前所有席位统一切为 Low 极速档', 'Switch all active seats to Low fast tier'] },
      { id: 'medium', label: ['⚖ 标准', '⚖ Med'], tip: ['一键将当前所有席位统一切为 Medium 标准档', 'Switch all active seats to Medium balanced tier'] },
      { id: 'high', label: ['🧠 深思', '🧠 Deep'], tip: ['一键将当前所有席位统一切为 High 深思档', 'Switch all active seats to High deep-reasoning tier'] }
    ];
    const gearGroup = el('div', 'speed-gears',
      el('span', 'target-hint', ['速度档：', 'Speed:']),
      ...gears.map(g => {
        const b = el('button', 'target-pill' + (speedPreset === g.id ? ' is-active' : ''), el('span', '', g.label));
        b.type = 'button';
        localize(b, 'title', g.tip);
        b.onclick = () => setGlobalEffortGear(g.id);
        return b;
      })
    );

    if (roles.length <= 1) {
      targetRole = 'all';
      targetBar.replaceChildren(el('div', 'row-sm'), gearGroup);
      return;
    }
    if (targetRole !== 'all' && !roles.includes(targetRole)) targetRole = 'all';
    const items = [
      { key: 'all', label: [`@全员齐发 (${roles.length})`, `@Broadcast All (${roles.length})`] },
      ...roles.map(r => {
        const spec = SEAT_SPECS.find(s => s.role === r);
        return { key: r, label: [`@${spec.short[0]}`, `@${spec.short[1]}`] };
      })
    ];
    const routeGroup = el('div', 'row-sm wrap',
      el('span', 'target-hint', ['总控广播：', 'Broadcast:']),
      ...items.map(it => {
        const b = el('button', 'target-pill' + (targetRole === it.key ? ' is-active' : ''), el('span', '', it.label));
        b.type = 'button';
        b.onclick = () => { targetRole = it.key; renderTargetPills(); };
        return b;
      })
    );
    targetBar.replaceChildren(routeGroup, gearGroup);
  }

  function applyMode(nextMode) {
    mode = nextMode;
    zoomedRole = '';
    stage.dataset.mode = mode;
    stage.dataset.zoom = '';
    btnSolo.classList.toggle('active', mode === 'solo');
    btnTrio.classList.toggle('active', mode === 'trio' || mode === 'quad');
    btnBlade.classList.toggle('active', mode === 'quad');
    btnBlade.hidden = mode === 'solo';
    lineup.button.hidden = mode === 'solo';
    convergeBtn.hidden = mode === 'solo';
    btnNewWin.href = buildNewTabHref(mode);
    for (const spec of SEAT_SPECS) {
      paneUI[spec.role].el.hidden = !activeRoles().includes(spec.role);
      if (paneUI[spec.role].paneFoot) paneUI[spec.role].paneFoot.hidden = mode === 'solo';
      paneUI[spec.role].zoomBtn.replaceChildren(icon('maximize'));
      paneUI[spec.role].zoomBtn.hidden = mode === 'solo';
    }
    if (!activeRoles().includes(focusedRole)) setFocusedPane('lead');
    if (!currentThreadId && paneUI.lead?.stream && (paneUI.lead.stream.querySelector('.lead-welcome') || paneUI.lead.stream.querySelector('.solo-welcome'))) {
      renderPaneEmpty('lead');
    }
    syncGridColumns();
    renderTargetPills();
    updateLamp();
    syncProjectTitle();
  }

  btnSolo.onclick = () => applyMode('solo');
  btnTrio.onclick = () => applyMode(mode === 'quad' ? 'quad' : 'trio');
  btnBlade.onclick = () => applyMode(mode === 'quad' ? 'trio' : 'quad');

  function populateSelect(selectEl, currentRoute, role = '') {
    selectEl.replaceChildren();
    const groups = [
      ['cli', ['⚡ 本机官方 CLI（免配 Key · 直接复用登录订阅）', '⚡ Official Local CLIs (Zero API Key)']],
      ['subscription', ['💎 国内官方包月编程订阅（5 家 Coding / M Plan）', '💎 Official Monthly Coding Subscriptions (5 Plans)']],
      ['api', ['🌐 国内外按量付费 API（9 家标准按量接口）', '🌐 Pay-As-You-Go APIs (9 Providers)']],
      ['local', ['💻 本地零 Key 推理', '💻 Local Zero-Key']],
      ['simulated', ['✨ 离线快速演示', '✨ Offline Demo']]
    ];
    for (const [gKey, gLabel] of groups) {
      const items = ctx.models.filter(m => m.group === gKey);
      if (!items.length) continue;
      const og = document.createElement('optgroup');
      localize(og, 'label', gLabel);
      for (const m of items) {
        const opt = document.createElement('option');
        opt.value = m.route;
        const mark = m.ready ? '● ' : '○ ';
        const fit = roleFitBadge(m, role);
        const note = m.ready
          ? ''
          : (m.group === 'cli'
            ? t(' (未安装)', ' (install)')
            : (m.group === 'subscription' ? t(' (填包月订阅Key)', ' (sub key)') : t(' (填按量Key)', ' (API key)')));
        opt.textContent = `${mark}${m.label}${fit}${note}`;
        if (m.route === currentRoute) opt.selected = true;
        og.append(opt);
      }
      selectEl.append(og);
    }
  }

  function populateVariantsAndEfforts(modelEl, effortEl, route, curModel, curEffort) {
    modelEl.replaceChildren();
    effortEl.replaceChildren();
    const m = ctx.models.find(x => x.route === route);
    const variants = m?.variants || [];
    if (!variants.length || route === 'sim:offline') {
      modelEl.hidden = true;
      effortEl.hidden = true;
      return { model: 'offline', effort: '' };
    }
    modelEl.hidden = false;
    let activeVar = variants.find(v => v.id === curModel) || variants.find(v => v.default) || variants[0];
    for (const v of variants) {
      const opt = document.createElement('option');
      opt.value = v.id;
      const defTag = v.default ? t(' (默认)', ' (Default)') : '';
      opt.textContent = `${v.label}${defTag}`;
      if (v.id === activeVar.id) opt.selected = true;
      modelEl.append(opt);
    }
    const efforts = activeVar.efforts || [];
    if (!efforts.length) {
      effortEl.hidden = true;
      return { model: activeVar.id, effort: '' };
    }
    effortEl.hidden = false;
    let activeEff = efforts.find(e => e.id === curEffort) || efforts.find(e => e.default) || efforts[0];
    for (const ef of efforts) {
      const opt = document.createElement('option');
      opt.value = ef.id;
      const baseLabel = t(ef.label_zh, ef.label_en);
      const defTag = ef.default ? t(' (默认)', ' (Default)') : '';
      opt.textContent = `${baseLabel}${defTag}`;
      if (ef.id === activeEff.id) opt.selected = true;
      effortEl.append(opt);
    }
    return { model: activeVar.id, effort: activeEff.id };
  }

  function renderPaneEmpty(role) {
    const spec = SEAT_SPECS.find(s => s.role === role);
    if (role !== 'lead') {
      paneUI[role].stream.replaceChildren(
        el('div', 'pane-empty is-compact',
          el('span', 'role-dot role-' + spec.accent),
          el('div', 'pane-empty-title', spec.title),
          el('p', 'pane-empty-hint', spec.hint)));
      return;
    }
    const cliCount = ctx.models.filter(m => m.group === 'cli' && m.ready).length;
    const totalCount = ctx.models.filter(m => m.group !== 'simulated').length;
    if (mode === 'solo') {
      const curM = ctx.models.find(x => x.route === seatConfig.lead.route);
      const curLabel = curM ? `${curM.label}${seatConfig.lead.model ? ' · ' + seatConfig.lead.model : ''}` : seatConfig.lead.route;
      const soloCards = el('div', 'quick-chips');
      for (const sc of SOLO_CARDS) {
        const chip = el('button', 'quick-chip',
          icon(sc.icon),
          el('div', 'quick-chip-body',
            el('strong', 'quick-chip-title', sc.title),
            el('span', 'quick-chip-desc', sc.prompt)));
        chip.type = 'button';
        chip.onclick = () => {
          inputEl.value = t(...sc.prompt);
          autoGrow();
          inputEl.focus();
        };
        soloCards.append(chip);
      }
      paneUI.lead.stream.replaceChildren(
        el('div', 'solo-welcome',
          el('div', 'welcome-pill',
            icon('solo'),
            el('span', '', [
              `单屏专注模式 · 当前模型：${curLabel} · ⌘+/- 字号缩放 · ↑ 历史指令`,
              `Solo Focus Mode · Active Model: ${curLabel} · ⌘+/- Zoom · ↑ History`
            ])),
          el('h2', 'welcome-heading', ['单屏专注工作台 · 快速问答与单兵编码', 'Solo Focus Workbench · Fast Q&A & Coding']),
          el('p', 'pane-empty-hint', [
            '直连单一模型极速响应，零多席开销；需要跨厂交叉盲审与五步定盘时，点击顶部「⊞ 一窗三屏」即可无缝切换。',
            'Direct single-model low-latency stream; switch to "⊞ 3-Pane Trio" anytime for cross-vendor blind review & convergence.'
          ]),
          soloCards));
      return;
    }
    const heroImg = Object.assign(el('img', 'hero-prism'), { src: '/hero.jpg', alt: '' });
    const cards = el('div', 'quick-chips');
    for (const wf of WORKFLOW_CARDS) {
      const chip = el('button', 'quick-chip',
        icon(wf.icon),
        el('div', 'quick-chip-body',
          el('strong', 'quick-chip-title', wf.title),
          el('span', 'quick-chip-desc', wf.prompt)));
      chip.type = 'button';
      chip.onclick = () => {
        if (wf.diff && !attachDiff) {
          attachDiff = true;
          diffBtn.classList.add('is-on');
        }
        if (wf.converge && !autoConverge) {
          autoConverge = true;
          convergeBtn.classList.add('is-converge');
        }
        inputEl.value = t(...wf.prompt);
        autoGrow();
        inputEl.focus();
      };
      cards.append(chip);
    }
    paneUI.lead.stream.replaceChildren(
      el('div', 'lead-welcome',
        el('div', 'hero-frame', heroImg),
        el('div', 'welcome-pill',
          icon('shield'),
          el('span', '', [
            `${cliCount} 个本机 CLI 已就绪 · ${totalCount} 款国内外模型 · ⌘+/- 单屏缩放 · ↑ 历史指令`,
            `${cliCount} Local CLIs Ready · ${totalCount} Models · ⌘+/- Pane Zoom · ↑ History`
          ])),
        el('h2', 'welcome-heading', ['一窗三屏 · 多人多向通信与交叉盲审工作台', '1-Window 3-Pane · Multi-Directional & Cross-Vendor Blind-Review IDE']),
        el('p', 'welcome-manifesto', [
          '沟通透彻，逻辑通透 —— 以系统性协同弥补单一大模型能力短板；多模型盲审交叉验证，层层抑制幻觉、动态校准方向不跑偏，高自动化归零闭环，大幅减少返工与额度浪费。',
          'Thorough communication, transparent logic — system-level orchestration that overcomes single-model blind spots; cross-vendor blind review suppresses hallucinations and dynamically keeps execution on course, cutting rework and token waste.'
        ]),
        lineup.renderDivisionStrip(),
        cards));
  }

  for (const spec of SEAT_SPECS) {
    const routeSel = el('select', 'pane-select');
    const modelSel = el('select', 'pane-model-select');
    const effortSel = el('select', 'pane-effort-select');
    const setupBtn = el('button', 'btn-setup-key', icon('key'), el('span', '', ['安装/配Key', 'Setup']));
    setupBtn.type = 'button';
    setupBtn.hidden = true;

    const fontBadge = el('span', 'pane-font-badge');
    fontBadge.hidden = true;
    localize(fontBadge, 'title', ['点击复位本屏字号 (⌘0)', 'Click to reset pane font size (⌘0)']);
    fontBadge.onclick = () => applyPaneFont(spec.role, 13.5, true);

    const statusBadge = el('span', 'pane-timer');
    const stopSeatBtn = el('button', 'btn-stop-seat', icon('stop'));
    stopSeatBtn.type = 'button';
    stopSeatBtn.hidden = true;
    localize(stopSeatBtn, 'title', ['仅停止本席位运行', 'Stop only this seat']);

    const copyPaneBtn = el('button', 'icon-btn btn-xs', icon('copy'));
    copyPaneBtn.type = 'button';
    localize(copyPaneBtn, 'title', ['复制本席最新回复', 'Copy latest reply']);

    const zoomBtn = el('button', 'icon-btn btn-xs', icon('maximize'));
    zoomBtn.type = 'button';
    localize(zoomBtn, 'title', ['放大/还原当前席位 (Esc)', 'Zoom / Restore pane (Esc)']);
    zoomBtn.onclick = () => toggleZoom(spec.role);

    const streamBox = el('div', 'pane-stream');

    const paneStatusDot = el('span', 'pane-status-dot', '●');
    const paneQuota = el('span', 'pane-quota-pill');
    const paneModeTag = el('span', 'pane-mode-tag');
    const paneStatusLine = el('div', 'pane-status-line',
      el('div', 'pane-status-left', paneStatusDot, paneQuota),
      paneModeTag);

    const panePromptGlyph = el('span', 'pane-prompt-glyph', '❯');
    const paneInput = el('textarea', 'pane-direct-input');
    paneInput.rows = 1;
    localize(paneInput, 'placeholder', [
      spec.role === 'lead'
        ? '发给主写席（写“你们三一起…”自动联动三席互审；输 /clear 清屏）…'
        : `单独发给 ${spec.short[0]}（输 /clear 清本屏，Enter 发送）…`,
      spec.role === 'lead'
        ? 'Message Lead (say "all 3 seats..." to auto-coordinate trio; /clear to reset)…'
        : `Direct to ${spec.short[1]} (/clear resets pane, Enter to send)…`
    ]);
    const paneSendBtn = el('button', 'pane-direct-send', icon('send'));
    paneSendBtn.type = 'button';
    localize(paneSendBtn, 'title', [`单独发送给 ${spec.short[0]} (Enter)`, `Send directly to ${spec.short[1]} (Enter)`]);
    const paneInputRow = el('div', 'pane-input-row', panePromptGlyph, paneInput, paneSendBtn);
    const paneFoot = el('div', 'pane-foot', paneInputRow, paneStatusLine);

    const head = el('div', 'pane-head',
      el('div', 'pane-head-left',
        el('span', 'role-dot role-' + spec.accent),
        localize(el('span', 'pane-role', spec.short), 'title', spec.title),
        routeSel,
        modelSel,
        effortSel,
        setupBtn),
      el('div', 'pane-head-right', fontBadge, statusBadge, stopSeatBtn, copyPaneBtn, zoomBtn));

    const paneEl = el('section', 'pane pane-' + spec.accent, head, streamBox, paneFoot);
    paneEl.dataset.role = spec.role;
    paneEl.addEventListener('mouseenter', () => setFocusedPane(spec.role));
    paneEl.addEventListener('mousedown', () => setFocusedPane(spec.role));
    paneEl.addEventListener('focusin', () => setFocusedPane(spec.role));

    const updatePaneModeTag = () => {
      const cur = seatConfig[spec.role];
      const m = ctx.models.find(x => x.route === cur.route);
      const v = (m?.variants || []).find(x => x.id === cur.model);
      const modelLabel = v?.label || cur.model || m?.label || cur.route;
      paneModeTag.textContent = cur.effort ? `${modelLabel} · ${cur.effort}` : modelLabel;
    };

    const syncControls = () => {
      const cur = seatConfig[spec.role];
      populateSelect(routeSel, cur.route, spec.role);
      const synced = populateVariantsAndEfforts(modelSel, effortSel, cur.route, cur.model, cur.effort);
      cur.model = synced.model;
      cur.effort = synced.effort;
      const m = ctx.models.find(x => x.route === cur.route);
      setupBtn.hidden = !m || m.ready;
      setupBtn.onclick = () => ctx.drawer.open('models', m?.name || '');
      updatePaneModeTag();
      renderPaneQuota(spec.role);
      lineup.syncButtonLabel();
    };

    routeSel.onchange = async () => {
      const prevCfg = { ...seatConfig[spec.role] };
      const m = ctx.models.find(x => x.route === routeSel.value);
      seatConfig[spec.role] = { route: routeSel.value, ...defaultVariantFor(m) };
      syncControls();
      updateLamp();
      const ok = await lineup.handleSwap({
        role: spec.role, prevCfg, nextCfg: seatConfig[spec.role],
        threadId: currentThreadId,
        hasHistory: Boolean(currentThreadId && currentThreadObj?.turns?.length),
        isBusy: masterStreaming || uiState.busy,
        permission, activeSeats: activeSeatPayload(),
        onRevert: old => { seatConfig[spec.role] = old; syncControls(); updateLamp(); },
        onEnvelope: env => { currentEnvelopes.push(env); syncBusToCtx(); }
      });
      if (ok && !currentThreadId && (paneUI.lead?.stream.querySelector('.lead-welcome') || paneUI.lead?.stream.querySelector('.solo-welcome'))) renderPaneEmpty('lead');
    };
    modelSel.onchange = async () => {
      const prevCfg = { ...seatConfig[spec.role] };
      const m = ctx.models.find(x => x.route === seatConfig[spec.role].route);
      const v = (m?.variants || []).find(x => x.id === modelSel.value);
      seatConfig[spec.role].model = modelSel.value;
      seatConfig[spec.role].effort = v?.default_effort || '';
      syncControls();
      updateLamp();
      const ok = await lineup.handleSwap({
        role: spec.role, prevCfg, nextCfg: seatConfig[spec.role],
        threadId: currentThreadId,
        hasHistory: Boolean(currentThreadId && currentThreadObj?.turns?.length),
        isBusy: masterStreaming || uiState.busy,
        permission, activeSeats: activeSeatPayload(),
        onRevert: old => { seatConfig[spec.role] = old; syncControls(); updateLamp(); },
        onEnvelope: env => { currentEnvelopes.push(env); syncBusToCtx(); }
      });
      if (ok && !currentThreadId && (paneUI.lead?.stream.querySelector('.lead-welcome') || paneUI.lead?.stream.querySelector('.solo-welcome'))) renderPaneEmpty('lead');
    };
    effortSel.onchange = () => {
      if (masterStreaming || uiState.busy) return;
      seatConfig[spec.role].effort = effortSel.value;
      speedPreset = '';
      updatePaneModeTag();
      renderTargetPills();
    };

    const uiState = {
      el: paneEl, routeSel, modelSel, effortSel, setupBtn, fontBadge, statusBadge, stopSeatBtn,
      copyPaneBtn, zoomBtn, stream: streamBox, paneFoot, paneQuota, paneInput, paneSendBtn,
      lastText: '', syncControls, busy: false, activeRunId: '', soloAbort: null,
      setBusy(active, runId = '') {
        uiState.busy = active;
        if (runId) uiState.activeRunId = runId;
        stopSeatBtn.hidden = !active;
        paneSendBtn.classList.toggle('is-stop', active);
        paneSendBtn.replaceChildren(icon(active ? 'stop' : 'send'));
        syncSeatLockStates();
      },
      async stopOnlyThisSeat() {
        const rid = uiState.activeRunId || lastRunId;
        if (rid) {
          try { await api('/stream/stop', { run_id: rid, role: spec.role }); } catch {}
        }
        if (uiState.soloAbort) {
          uiState.soloAbort.abort();
          uiState.soloAbort = null;
        }
        uiState.setBusy(false);
      }
    };
    stopSeatBtn.onclick = () => uiState.stopOnlyThisSeat();

    let paneHistIdx = -1;
    let paneDraft = '';
    const growPaneInput = () => {
      paneInput.style.height = 'auto';
      const sh = paneInput.scrollHeight;
      paneInput.style.overflowY = sh > 92 ? 'auto' : 'hidden';
      paneInput.style.height = Math.min(92, Math.max(30, sh)) + 'px';
    };
    paneInput.addEventListener('input', () => {
      paneHistIdx = -1;
      growPaneInput();
    });
    const clearPaneInput = () => {
      paneInput.value = '';
      paneInput.style.height = '30px';
      paneInput.style.overflowY = 'hidden';
      paneHistIdx = -1;
    };
    const sendDirectToPane = async () => {
      if (uiState.busy) {
        uiState.stopOnlyThisSeat();
        return;
      }
      const txt = paneInput.value.trim();
      if (!txt) {
        paneInput.focus();
        return;
      }
      if (await tryHandleLocalCommand(txt, spec.role)) {
        clearPaneInput();
        return;
      }
      const dispatch = resolvePaneTeamDispatch(spec.role, txt);
      const conflict = dispatch.seats.find(s => paneUI[s.role]?.busy);
      if ((dispatch.teamBroadcast && masterStreaming) || conflict) {
        const sp = conflict ? SEAT_SPECS.find(x => x.role === conflict.role) : null;
        notify([
          `${sp?.short[0] || '目标席位'} 正在运行中，请等它完成或先点 ⏹ 停止（输入内容已为你保留）`,
          `${sp?.short[1] || 'Target seat'} is busy; wait or stop it first (your input is preserved)`
        ], true);
        return;
      }
      clearPaneInput();
      if (dispatch.teamBroadcast) {
        notify(dispatch.pipeline === 'converge'
          ? ['已联动三席并行取证 + 多向交叉互审定盘', 'Coordinating all active seats with multi-directional cross-review']
          : ['已联动三席并行盲审', 'Dispatching across active seats in parallel']);
        startStream(txt, dispatch.seats, dispatch.pipeline, { fromPane: false, fromTeamPane: true });
        return;
      }
      if (dispatch.delegatedNote) {
        notify(dispatch.delegatedNote);
      }
      startStream(txt, dispatch.seats, dispatch.pipeline, { fromPane: dispatch.seats.length === 1 });
    };
    paneSendBtn.onclick = sendDirectToPane;
    paneInput.addEventListener('keydown', e => {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
        e.preventDefault();
        sendDirectToPane();
        return;
      }
      if (e.key === 'ArrowUp' && !e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
        const before = paneInput.value.slice(0, paneInput.selectionStart);
        if (!before.includes('\n') && cmdHistory.length > 0) {
          e.preventDefault();
          if (paneHistIdx === -1) {
            paneDraft = paneInput.value;
            paneHistIdx = cmdHistory.length - 1;
          } else if (paneHistIdx > 0) {
            paneHistIdx--;
          }
          paneInput.value = cmdHistory[paneHistIdx];
          growPaneInput();
          paneInput.setSelectionRange(paneInput.value.length, paneInput.value.length);
        }
        return;
      }
      if (e.key === 'ArrowDown' && !e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
        const after = paneInput.value.slice(paneInput.selectionEnd);
        if (paneHistIdx !== -1 && !after.includes('\n')) {
          e.preventDefault();
          if (paneHistIdx < cmdHistory.length - 1) {
            paneHistIdx++;
            paneInput.value = cmdHistory[paneHistIdx];
          } else {
            paneHistIdx = -1;
            paneInput.value = paneDraft;
          }
          growPaneInput();
          paneInput.setSelectionRange(paneInput.value.length, paneInput.value.length);
        }
      }
    });

    paneUI[spec.role] = uiState;
    if (paneFonts[spec.role]) applyPaneFont(spec.role, paneFonts[spec.role], false);

    copyPaneBtn.onclick = async () => {
      const txt = paneUI[spec.role].lastText;
      if (!txt) return notify(['当前席位暂无内容可复制', 'Nothing to copy yet'], true);
      try {
        await navigator.clipboard.writeText(txt);
        notify(['已复制本席内容', 'Copied pane output']);
      } catch {
        notify(['剪贴板不可用', 'Clipboard unavailable'], true);
      }
    };
    syncControls();
    renderPaneEmpty(spec.role);
    stage.append(paneEl);
  }
  function renderPaneQuota(role) {
    const ui = paneUI[role];
    if (!ui?.paneQuota) return;
    const cfg = seatConfig[role];
    // If lead selected AGY built-in Claude variant directly under cli:agy, show Claude bucket too
    let lookupRoute = cfg.route;
    if (cfg.route === 'cli:agy' && (cfg.model || '').startsWith('claude')) {
      lookupRoute = quotaMap['cli:agy-claude'] ? 'cli:agy-claude' : 'cli:agy';
    }
    const q = quotaMap[lookupRoute];
    if (!q) {
      if (role === 'lead' && leadCtxPct > 0) {
        ui.paneQuota.className = 'pane-quota-pill' + (leadCtxPct >= 55 ? ' is-warn' : '');
        ui.paneQuota.textContent = `│ ctx ${leadCtxPct}%`;
        ui.paneQuota.title = t('主写席当前上下文水位（满 60% 自动收口压缩）', 'Lead context watermark (auto-compacts at 60%)');
        return;
      }
      ui.paneQuota.className = 'pane-quota-pill';
      ui.paneQuota.textContent = t('│ ctx 0% │ 席位就绪', '│ ctx 0% │ Ready');
      return;
    }
    const pct = q.used_pct_max || 0;
    const tone = pct >= 85 ? ' is-bad' : (pct >= 60 ? ' is-warn' : ' is-good');
    ui.paneQuota.className = 'pane-quota-pill' + tone;
    const prefix = role === 'lead' ? `│ ctx ${leadCtxPct || 0}% │ ` : '│ ';
    ui.paneQuota.textContent = prefix + t(q.badge_zh, q.badge_en);
    ui.paneQuota.title = t(q.detail_zh || q.badge_zh, q.detail_en || q.badge_en);
  }

  async function refreshQuotas() {
    try {
      const qPath = '/quotas' + (currentThreadId ? '?thread_id=' + encodeURIComponent(currentThreadId) : '');
      const res = await api(qPath);
      quotaMap = res.quotas || {};
      leadCtxPct = res.lead_ctx_pct || 0;
      for (const spec of SEAT_SPECS) renderPaneQuota(spec.role);
    } catch {}
  }

  stage.append(splitter);
  setFocusedPane('lead');
  refreshQuotas();
  setInterval(refreshQuotas, 45000);

  // --- Bottom Floating Command Composer + @File Picker ---
  const inputEl = el('textarea', 'composer-input');
  inputEl.rows = 2;
  localize(inputEl, 'placeholder', [
    '全员总控栏：一次回车三屏齐发盲审 / 自动定盘（想像终端一样单独问某一席，可直接点上方该屏底部的直聊条输入，多屏并行不互锁）…',
    'Master Broadcast: press Enter to dispatch across panes (or type directly inside any pane footer above for independent async chat)…'
  ]);

  const autoGrow = () => {
    inputEl.style.height = 'auto';
    inputEl.style.height = Math.min(180, Math.max(44, inputEl.scrollHeight)) + 'px';
  };
  inputEl.addEventListener('input', () => {
    historyIdx = -1;
    autoGrow();
  });

  function pushCommandHistory(promptText) {
    const clean = promptText.trim().replace(/\b(?:sk-[a-z0-9_-]{8,}|xai-[a-z0-9_-]{8,}|AIza[a-z0-9_-]{8,}|(?:ghp|gho|ghu|ghs|ghr)_[a-z0-9_]{8,}|Bearer\s+\S+)\b/gi, '[REDACTED]');
    if (!clean) return;
    if (cmdHistory[cmdHistory.length - 1] !== clean) {
      cmdHistory.push(clean);
      if (cmdHistory.length > 100) cmdHistory = cmdHistory.slice(-100);
      saveCmdHistory(cmdHistory);
    }
    historyIdx = -1;
    draftBeforeHistory = '';
  }

  const convergeBtn = el('button', 'chip-toggle is-converge', icon('zap'), el('span', '', ['自动定盘', 'Auto-Converge']));
  convergeBtn.type = 'button';
  localize(convergeBtn, 'title', ['开启后按一次发送即可自动完成：①规划 → ②全员互审 → ③归零定盘 → ④验真签批', 'Auto-run: ① Plan → ② Cross-Review → ③ Converge → ④ Verify']);
  convergeBtn.onclick = () => {
    autoConverge = !autoConverge;
    convergeBtn.classList.toggle('is-converge', autoConverge);
  };

  // @File fuzzy picker popover
  const filePopover = el('div', 'file-popover');
  filePopover.hidden = true;
  const fileFilter = el('input', 'input-sm');
  localize(fileFilter, 'placeholder', ['搜索项目文件…', 'Filter workspace files…']);
  const fileListBox = el('div', 'file-popover-list');
  filePopover.append(fileFilter, fileListBox);

  let cachedWorkspaceFiles = [];
  function renderFileChoices() {
    const q = fileFilter.value.trim().toLowerCase();
    const filtered = cachedWorkspaceFiles.filter(f => !q || f.toLowerCase().includes(q)).slice(0, 40);
    if (!filtered.length) {
      fileListBox.replaceChildren(el('div', 'muted xs pad-xs', ['无匹配文件（请先绑定项目目录）', 'No matching files']));
      return;
    }
    fileListBox.replaceChildren(...filtered.map(rel => {
      const selected = attachedFiles.includes(rel);
      const row = el('button', 'file-choice' + (selected ? ' is-selected' : ''),
        icon(selected ? 'check' : 'file'),
        el('span', 'mono-xs', rel));
      row.type = 'button';
      row.onclick = () => {
        if (selected) attachedFiles = attachedFiles.filter(x => x !== rel);
        else if (attachedFiles.length < 4) attachedFiles = [...attachedFiles, rel];
        else notify(['单次最多附加 4 个源码文件', 'Up to 4 files per turn'], true);
        renderAttachedChips();
        renderFileChoices();
      };
      return row;
    }));
  }
  fileFilter.oninput = renderFileChoices;

  const fileBtn = el('button', 'chip-toggle', icon('file'), el('span', '', ['+ @文件', '+ @File']));
  fileBtn.type = 'button';
  localize(fileBtn, 'title', ['从当前项目目录挑选源码文件附带给各席审查', 'Attach workspace source files to prompt']);
  fileBtn.onclick = async e => {
    e.stopPropagation();
    if (!filePopover.hidden) { filePopover.hidden = true; return; }
    const fq = ctx.workspace?.path ? '?worktree=' + encodeURIComponent(ctx.workspace.path) : '';
    const res = await api('/workspace/files' + fq).catch(() => ({ files: [] }));
    cachedWorkspaceFiles = res.files || [];
    fileFilter.value = '';
    renderFileChoices();
    filePopover.hidden = false;
    setTimeout(() => fileFilter.focus(), 10);
  };
  document.addEventListener('click', e => {
    if (!filePopover.hidden && !filePopover.contains(e.target) && e.target !== fileBtn) {
      filePopover.hidden = true;
    }
  });

  const permBtn = el('button', 'chip-toggle', icon('lock'), el('span', '', ['只读安全', 'Read-Only']));
  permBtn.type = 'button';
  localize(permBtn, 'title', [
    '切换读写权限：并发三席时仅主写席获写代码权限、两审席只读核查防撞车；定向 @席位 或 ⇄ 转交时由指定席位操刀写代码',
    'Toggle write access: in parallel mode only Lead edits while Reviewers inspect read-only; targeted @seat or ⇄ handoff grants write to that seat'
  ]);
  permBtn.onclick = () => {
    permission = permission === 'read_only' ? 'workspace' : 'read_only';
    permBtn.classList.toggle('is-warn', permission === 'workspace');
    permBtn.replaceChildren(
      icon(permission === 'workspace' ? 'zap' : 'lock'),
      el('span', '', permission === 'workspace' ? ['工作区可写', 'Workspace Edit'] : ['只读安全', 'Read-Only'])
    );
  };

  const redactBtn = el('button', 'chip-toggle is-on', icon('shield'), el('span', '', ['自动脱敏', 'Auto-Redact']));
  redactBtn.type = 'button';
  localize(redactBtn, 'title', ['发送前自动掩码 API 密钥、口令与本机隐私路径', 'Automatically mask secrets and local paths before sending']);
  redactBtn.onclick = () => { redactOn = !redactOn; redactBtn.classList.toggle('is-on', redactOn); };

  const diffBtn = el('button', 'chip-toggle', icon('git'), el('span', '', ['附带改动', 'Attach Diff']));
  diffBtn.type = 'button';
  localize(diffBtn, 'title', ['把当前项目未提交的 Git Diff 代码改动一并附带发送', 'Attach uncommitted Git diff from active workspace']);
  diffBtn.onclick = () => { attachDiff = !attachDiff; diffBtn.classList.toggle('is-on', attachDiff); };

  const demoChip = el('button', 'chip-toggle', icon('play'), el('span', '', ['快速演示', 'Quick Demo']));
  demoChip.type = 'button';
  localize(demoChip, 'title', ['免配 Key 离线体验完整的五步多席互审与定盘流程', 'Run offline 5-step multi-seat convergence demo']);

  const shieldNotice = el('span', 'shield-notice');
  shieldNotice.hidden = true;

  const sendBtn = el('button', 'btn-send', icon('send'), el('span', '', ['全员发送', 'Send']));
  sendBtn.type = 'button';

  const composerBar = el('div', 'composer-dock',
    el('div', 'composer-box',
      targetBar,
      attachedBar,
      inputEl,
      filePopover,
      el('div', 'composer-foot',
        el('div', 'composer-chips', convergeBtn, lifecycle.decomposeBtn, fileBtn, diffBtn, permBtn, redactBtn, demoChip, shieldNotice),
        sendBtn)));

  rootEl.replaceChildren(lifecycle.stepBar, stage, composerBar, lineup.backdrop);
  applyMode('trio');

  function countDistinctPaneReplies() {
    return activeRoles().filter(r => Boolean(paneUI[r]?.lastText?.trim())).length;
  }

  function abortAllStreams() {
    masterAbortCtrl?.abort();
    for (const spec of SEAT_SPECS) {
      if (paneUI[spec.role]?.busy) paneUI[spec.role].stopOnlyThisSeat();
    }
  }

  // --- Point-to-Point Seat Handoff (FromSeat -> ToSeat) ---
  async function runSeatHandoff(fromRole, toRole, content) {
    if (!content.trim()) return;
    if (paneUI[toRole]?.busy) {
      notify(['目标席位正在运行中，请等它完成或先点该席 ⏹', 'Target seat is busy; wait or stop it first'], true);
      return;
    }
    if (!activeRoles().includes(toRole)) {
      if (toRole === 'blade') applyMode('quad');
      else applyMode('trio');
    }
    const targetCfg = seatConfig[toRole];
    const m = ctx.models.find(x => x.route === targetCfg.route);
    if (m && !m.ready) {
      notify([`${m.label} 尚未就绪，请先配置`, `${m.label} needs setup`], true);
      ctx.drawer.open('models', m.name);
      return;
    }
    const localAbort = new AbortController();
    paneUI[toRole].soloAbort = localAbort;
    paneUI[toRole].setBusy(true, lastRunId);
    const fromSpec = SEAT_SPECS.find(s => s.role === fromRole);
    const blk = createAssistantBlock(
      toRole,
      t(`⇄ 点对点回应（接收自 ${fromSpec.short[0]}）`, `⇄ Peer Reply (from ${fromSpec.short[1]})`),
      'is-critique'
    );
    try {
      await apiStream('/handoff', {
        thread_id: ensureThreadId(),
        run_id: lastRunId,
        from_role: fromRole,
        to_role: toRole,
        to_route: targetCfg.route,
        to_model: targetCfg.model || '',
        to_effort: targetCfg.effort || '',
        content,
        permission,
        locale: document.documentElement.lang
      }, {
        envelope: env => {
          currentEnvelopes.push(env);
          syncBusToCtx();
        },
        delta: ev => {
          if (ev.reasoning) {
            blk.reasoning += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: Boolean(blk.raw), isLive: true });
          } else {
            blk.raw += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: true, isLive: true });
            renderMarkdown(blk.mdBody, blk.raw);
          }
          paneUI[toRole].stream.scrollTop = paneUI[toRole].stream.scrollHeight;
        },
        seat_done: ev => {
          blk.mdBody.classList.remove('is-streaming');
          paneUI[toRole].setBusy(false);
          if (ev.status === 'done') paneUI[toRole].lastText = blk.raw;
          else if (ev.error) blk.mdBody.append(el('div', 'pane-error', ev.error));
        },
        lifecycle: lc => lifecycle.update(lc),
        done: async info => {
          currentThreadId = info.thread_id || currentThreadId;
          lastRunId = info.run_id || lastRunId;
          if (mode !== 'solo' && countDistinctPaneReplies() >= 2) {
            btnCross.hidden = false;
            btnSynth.hidden = false;
          }
          btnSeal.hidden = false;
          btnExport.hidden = false;
          await refreshCurrentThreadSnapshot();
          refreshQuotas();
          ctx.refreshThreads(currentThreadId);
        }
      }, localAbort.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err.translations || err.message, true);
    } finally {
      blk.mdBody.classList.remove('is-streaming');
      paneUI[toRole].soloAbort = null;
      paneUI[toRole].setBusy(false);
    }
  }

  function setMasterStreamingState(active) {
    masterStreaming = active;
    if (active) {
      sendBtn.classList.add('is-stop');
      sendBtn.replaceChildren(icon('stop'), el('span', '', ['停止总控', 'Stop']));
    } else {
      sendBtn.classList.remove('is-stop');
      sendBtn.replaceChildren(icon('send'), el('span', '', ['全员发送', 'Send']));
    }
    syncSeatLockStates();
  }

  function ensureStreamContainer(role) {
    const box = paneUI[role].stream;
    if (box.querySelector('.pane-empty') || box.querySelector('.lead-welcome')) box.replaceChildren();
    return box;
  }

  function appendUserBubble(role, text, files = []) {
    const box = ensureStreamContainer(role);
    const fileRow = files.length
      ? el('div', 'msg-files', ...files.map(f => el('code', 'msg-file-tag', '@' + f)))
      : null;
    const bubble = el('div', 'msg-user', fileRow, el('div', 'msg-user-text', text));
    box.append(bubble);
    box.scrollTop = box.scrollHeight;
  }

  function createAssistantBlock(role, label, variant = '') {
    const box = ensureStreamContainer(role);
    const reasonBody = el('div', 'reason-body');
    const reasonSummary = el('summary', '', ['执行与思考轨迹', 'Terminal & Thought Trace']);
    const reasonWrap = el('details', 'reason-box', reasonSummary, reasonBody);
    reasonWrap.hidden = true;
    const mdBody = el('div', 'md-body is-streaming');

    // Peer handoff selector (FromSeat -> ToSeat point-to-point!)
    const handoffSel = el('select', 'handoff-select');
    const placeholder = el('option', '', t('⇄ 转交他席…', '⇄ Handoff…'));
    placeholder.value = '';
    handoffSel.append(placeholder);
    for (const peer of SEAT_SPECS) {
      if (peer.role === role) continue;
      const opt = document.createElement('option');
      opt.value = peer.role;
      opt.textContent = t(`→ 转交 ${peer.short[0]} 质询`, `→ Send to ${peer.short[1]}`);
      handoffSel.append(opt);
    }

    const blkState = { block: null, reasonWrap, reasonBody, mdBody, raw: '', reasoning: '', userToggledReason: false };
    reasonSummary.addEventListener('click', () => { blkState.userToggledReason = true; });
    handoffSel.onchange = () => {
      const dest = handoffSel.value;
      handoffSel.value = '';
      if (dest && blkState.raw) runSeatHandoff(role, dest, blkState.raw);
    };

    const cls = 'msg-assistant' + (variant ? ' ' + variant : '');
    const block = el('article', cls,
      el('div', 'msg-meta spread',
        el('span', 'msg-label', label || role),
        handoffSel),
      reasonWrap,
      mdBody);
    blkState.block = block;
    box.append(block);
    box.scrollTop = box.scrollHeight;
    return blkState;
  }

  function renderVoteStrip(sha16, votes = []) {
    if (!sha16 && !votes.length) return;
    const existing = paneUI.lead.stream.querySelector('.vote-strip-latest');
    if (existing) existing.remove();
    const allAccept = votes.length > 0 && votes.every(v => v.verdict === 'ACCEPT' && v.blockers === 0);
    const strip = el('div', 'seal-receipt vote-strip-latest ' + (allAccept ? 'is-ok' : ''),
      el('div', 'row spread wrap',
        el('div', 'row-sm',
          icon('shield'),
          el('strong', '', allAccept
            ? [`全席签批通过 (${votes.length}/${votes.length} ACCEPT · blockers=0)`, `All Seats Signed Off (${votes.length}/${votes.length} ACCEPT · blockers=0)`]
            : ['多席表决回执', 'Multi-Seat Sign-Off Votes'])),
        sha16 ? el('code', 'badge-pill good', `sha256_16: ${sha16}`) : null),
      el('div', 'row wrap', ...votes.map(v =>
        el('span', 'status-pill ' + (v.verdict === 'ACCEPT' && v.blockers === 0 ? 'is-ready' : 'is-bad'),
          el('span', 'dot'),
          `${v.role}: ${v.verdict} (blockers=${v.blockers})`))));
    paneUI.lead.stream.append(strip);
    paneUI.lead.stream.scrollTop = paneUI.lead.stream.scrollHeight;
  }

  async function refreshCurrentThreadSnapshot() {
    if (!currentThreadId) return;
    currentThreadObj = await api('/threads/get?id=' + encodeURIComponent(currentThreadId)).catch(() => currentThreadObj);
  }

  function seatPayloadForRoles(roles) {
    return roles.map(role => ({
      role,
      route: seatConfig[role].route,
      model: seatConfig[role].model || '',
      effort: seatConfig[role].effort || ''
    }));
  }

  async function tryHandleLocalCommand(rawText, fromRole = '') {
    const trimmed = rawText.trim();
    const lower = trimmed.toLowerCase();
    if (lower === 'clear' || lower === '/clear' || lower === '/cls' || trimmed === '清屏') {
      if (fromRole && mode !== 'solo') {
        const sp = SEAT_SPECS.find(s => s.role === fromRole);
        if (currentThreadId) {
          try {
            const res = await api('/threads/clear-seat', { thread_id: currentThreadId, role: fromRole });
            if (res?.lifecycle) lifecycle.update(res.lifecycle);
            refreshQuotas();
          } catch (err) {
            notify(err.translations || err.message || ['清屏请求失败，请重试', 'Clear failed; retry'], true);
            return true;
          }
        }
        paneUI[fromRole].lastText = '';
        paneUI[fromRole].statusBadge.textContent = '';
        paneUI[fromRole].statusBadge.className = 'pane-timer';
        renderPaneEmpty(fromRole);
        notify([`已清空 ${sp?.short[0] || fromRole} 屏幕与上下文（0 Token）`, `Cleared ${sp?.short[1] || fromRole} pane & context (0 tokens)`]);
      } else {
        newThread();
        notify(['已清空全屏并开启新会话（0 Token）', 'Cleared screen & started fresh session (0 tokens)']);
      }
      return true;
    }
    if (lower === '/new' || lower === '/reset' || trimmed === '新会话' || trimmed === '重置会话') {
      newThread();
      notify(['已开启全新会话（0 Token）', 'Started fresh session (0 tokens)']);
      return true;
    }
    const cdMatch = /^(?:\/cd|cd)\s+(.+)$/i.exec(trimmed);
    if (cdMatch) {
      const targetDir = cdMatch[1].trim().replace(/^['"]|['"]$/g, '');
      try {
        const updated = await api('/workspace', { path: targetDir, tab_only: true });
        ctx.updateWorkspace(updated);
        syncProjectTitle();
        notify([`三席已同步切换至项目目录：${updated.name || updated.path}`, `Switched all seats to workspace: ${updated.name || updated.path}`]);
      } catch (err) {
        notify(err.translations || err.message, true);
      }
      return true;
    }
    return false;
  }

  function resolvePaneTeamDispatch(fromRole, text) {
    const single = seatPayloadForRoles([fromRole]);
    if (mode === 'solo') {
      return { seats: single, pipeline: 'blind', teamBroadcast: false };
    }
    // When Lead is a local agentic CLI (cli:agy / cli:claude / cli:grok / cli:codex),
    // Lead holds the live 'tongtou peer' bridge and coordinates right-hand blind reviews or teammate greetings directly!
    if (fromRole === 'lead' && (seatConfig.lead?.route || '').startsWith('cli:')) {
      return { seats: single, pipeline: 'blind', teamBroadcast: false };
    }
    const teamWideRe = /(你们三(?:个|位|人|席)?|你们仨|咱们三(?:个|位|人|席)?|你和(?:他俩|他们俩|他们)|三(?:席|位|屏)(?:一起|共同|联合|协同)|大家一起|一起帮我|(?:共同|联合|协同)(?:审查|盲审|评审|讨论)|all\s+(?:3|three)\s+seats|(?:^|\s)@(?:全部|all)(?=\s|$|[，,。.!！?？]))/i;
    if (teamWideRe.test(text)) {
      const allRoles = activeRoles();
      return {
        seats: seatPayloadForRoles(allRoles),
        pipeline: autoConverge && allRoles.length > 1 ? 'converge' : 'blind',
        teamBroadcast: true
      };
    }
    const roles = activeRoles();
    const matchedPeers = new Set();
    const routeTag = r => (seatConfig[r]?.route || '').split(':')[1] || '';
    const hasWordTag = (hay, tag) => {
      if (!tag) return false;
      const esc = tag.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
      return new RegExp(`(?:^|[^a-z0-9_-])@?${esc}(?=$|[^a-z0-9_-])`, 'i').test(hay);
    };
    for (const r of roles) {
      if (r === fromRole) continue;
      const rTag = routeTag(r).toLowerCase();
      if (r === 'deputy_a' && (/(审席\s*a|副席\s*a|右上席|@deputy_a)/i.test(text) || hasWordTag(text, rTag))) {
        matchedPeers.add('deputy_a');
      }
      if (r === 'deputy_b' && (/(审席\s*b|副席\s*b|右下席|@deputy_b)/i.test(text) || hasWordTag(text, rTag))) {
        matchedPeers.add('deputy_b');
      }
      if (r === 'blade' && /(第\s*4\s*[屏席刃]|四屏|@blade)/i.test(text)) {
        matchedPeers.add('blade');
      }
    }
    const explicitDelegateRe = /(请你?让|请让|麻烦让|通知|派发?给|联合|带着|协同|会同|(?:^|\s)@[a-z\u4e00-\u9fa5])/i;
    if (matchedPeers.size >= 2 && explicitDelegateRe.test(text)) {
      const runRoles = Array.from(new Set([fromRole, ...matchedPeers]));
      return {
        seats: seatPayloadForRoles(runRoles),
        pipeline: autoConverge ? 'converge' : 'blind',
        teamBroadcast: true
      };
    }
    if (matchedPeers.size === 1 && /^(?:@[a-z\u4e00-\u9fa5]|请你?让|请让|麻烦让|通知|派发?给)/i.test(text.trim())) {
      const targetPeer = Array.from(matchedPeers)[0];
      const sp = SEAT_SPECS.find(s => s.role === targetPeer);
      return {
        seats: seatPayloadForRoles([targetPeer]),
        pipeline: 'blind',
        teamBroadcast: false,
        delegatedNote: [`已按指令派发给 ${sp?.short[0] || targetPeer}`, `Dispatched directly to ${sp?.short[1] || targetPeer}`]
      };
    }
    return { seats: single, pipeline: 'blind', teamBroadcast: false };
  }

  async function startStream(promptOverride = '', seatsOverride = null, pipelineOverride = '', opts = {}) {
    const fromPane = Boolean(opts.fromPane);
    if (!fromPane && !opts.fromTeamPane && masterStreaming) {
      masterAbortCtrl?.abort();
      return;
    }
    const promptText = (promptOverride || inputEl.value).trim();
    if (!promptText) {
      inputEl.focus();
      return;
    }
    if (!promptOverride) {
      if (await tryHandleLocalCommand(promptText, '')) {
        inputEl.value = '';
        autoGrow();
        return;
      }
    }
    const seats = seatsOverride || activeSeatPayload();
    const busyConflict = seats.find(s => paneUI[s.role]?.busy);
    if (busyConflict) {
      const sp = SEAT_SPECS.find(x => x.role === busyConflict.role);
      notify([`${sp?.short[0] || busyConflict.role} 正在运行中，其他空闲分屏可独立发送，或先点该屏 ⏹ 停止`, `${sp?.short[1] || busyConflict.role} is busy; other idle panes remain usable`], true);
      return;
    }
    const pipeline = pipelineOverride || (!fromPane && autoConverge && seats.length > 1 ? 'converge' : 'blind');

    const unready = seats.find(s => {
      const m = ctx.models.find(x => x.route === s.route);
      return m && !m.ready;
    });
    if (unready) {
      const m = ctx.models.find(x => x.route === unready.route);
      notify([`${m.label} 尚未安装或配置密钥，已为你打开引导面板`, `${m.label} needs setup — opening Models & Keys`], true);
      ctx.drawer.open('models', m.name);
      return;
    }

    pushCommandHistory(promptText);
    const filesToSend = [...attachedFiles];
    if (!promptOverride) {
      inputEl.value = '';
      autoGrow();
      attachedFiles = [];
      renderAttachedChips();
    }
    shieldNotice.hidden = true;
    if (!fromPane) {
      btnCross.hidden = true;
      btnSynth.hidden = true;
      setPhaseStep(pipeline === 'converge' ? 1 : 0);
    }

    const tid = ensureThreadId();
    const localAbort = new AbortController();
    if (!fromPane) {
      masterAbortCtrl = localAbort;
      setMasterStreamingState(true);
    } else if (seats.length === 1) {
      paneUI[seats[0].role].soloAbort = localAbort;
    }

    const blocks = {};
    const timers = {};
    const startedAt = {};
    let thisRunId = '';

    const startSeatBlock = (role, label, variant = '') => {
      clearInterval(timers[role]);
      blocks[role] = createAssistantBlock(role, label, variant);
      startedAt[role] = performance.now();
      const ui = paneUI[role];
      ui.statusBadge.className = 'pane-timer is-live';
      ui.statusBadge.textContent = '0.0s';
      ui.setBusy(true, thisRunId);
      timers[role] = setInterval(() => {
        const s = ((performance.now() - startedAt[role]) / 1000).toFixed(1);
        ui.statusBadge.textContent = s + 's';
      }, 100);
    };

    for (const st of seats) {
      const m = ctx.models.find(x => x.route === st.route);
      const effLabel = st.effort ? ` (${st.effort})` : '';
      appendUserBubble(st.role, promptText, filesToSend);
      startSeatBlock(st.role, `${m?.label || st.route} · ${st.model || ''}${effLabel}`);
    }

    const cleanupTimers = () => Object.values(timers).forEach(clearInterval);

    const peerSeats = (seats.length === 1 && mode !== 'solo')
      ? activeRoles().filter(r => r !== seats[0].role).map(r => ({
          role: r,
          route: seatConfig[r].route,
          model: seatConfig[r].model || '',
          effort: seatConfig[r].effort || ''
        }))
      : [];

    try {
      await apiStream('/stream', {
        thread_id: tid,
        worktree: ctx.workspace?.path || '',
        prompt: promptText,
        mode,
        pipeline,
        permission,
        redact: redactOn,
        attach_diff: attachDiff,
        files: filesToSend,
        locale: document.documentElement.lang,
        seats,
        peer_seats: peerSeats
      }, {
        meta: info => {
          currentThreadId = info.thread_id || currentThreadId;
          thisRunId = info.run_id || '';
          if (!fromPane || !lastRunId) lastRunId = thisRunId || lastRunId;
          for (const st of seats) {
            if (paneUI[st.role]?.busy) paneUI[st.role].activeRunId = thisRunId;
          }
          if (!fromPane) {
            lastSealPackId = '';
            updateLamp(info.independence_grade);
          }
          if (info.redacted) {
            const sc = info.redaction_counts?.secrets || 0;
            const pc = info.redaction_counts?.paths || 0;
            shieldNotice.hidden = false;
            shieldNotice.replaceChildren(icon('shield'),
              el('span', '', [`已自动脱敏 (${sc} 密钥 · ${pc} 路径)`, `Auto-redacted (${sc} secrets · ${pc} paths)`]));
          }
        },
        envelope: env => {
          currentEnvelopes.push(env);
          syncBusToCtx();
        },
        phase: info => {
          if (pipeline === 'converge' || info.step > 1) setPhaseStep(info.step);
        },
        seat_start: ev => {
          if (ev.phase === 'cross_exam') {
            startSeatBlock(ev.role, t('第二阶 · 全员多向交叉质询', 'Phase 2 · Multi-Seat Critique'), 'is-critique');
          } else if (ev.phase === 'verdict') {
            startSeatBlock('lead', t('第三阶 · 口径 A 无异议综合定盘', 'Phase 3 · Caliber-A Synthesis'), 'is-synthesis');
          } else if (ev.phase === 'peer' && paneUI[ev.role]) {
            if (ev.prompt) appendUserBubble(ev.role, ev.prompt);
            const effTag = ev.effort ? ` (${ev.effort})` : '';
            startSeatBlock(ev.role, `${ev.label || ev.route} · ${ev.model || ''}${effTag}`);
          }
        },
        delta: ev => {
          const blk = blocks[ev.role];
          if (!blk) return;
          if (ev.reasoning) {
            blk.reasoning += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: Boolean(blk.raw), isLive: true });
          } else {
            blk.raw += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: true, isLive: true });
            renderMarkdown(blk.mdBody, blk.raw);
          }
          paneUI[ev.role].stream.scrollTop = paneUI[ev.role].stream.scrollHeight;
        },
        seat_done: ev => {
          clearInterval(timers[ev.role]);
          const ui = paneUI[ev.role];
          const blk = blocks[ev.role];
          if (!ui || !blk) return;
          ui.setBusy(false);
          blk.mdBody.classList.remove('is-streaming');
          if (blk.reasoning) renderReasonTrace(blk, { hasAnswer: Boolean(blk.raw), isLive: false });
          const sec = ((ev.elapsed_ms || 0) / 1000).toFixed(1) + 's';
          if (ev.status === 'error') {
            ui.statusBadge.className = 'pane-timer is-err';
            ui.statusBadge.textContent = t('失败 ', 'ERR ') + sec;
            blk.mdBody.append(el('div', 'pane-error', ev.error || t('调用失败', 'Request failed')));
          } else if (ev.status === 'stopped') {
            ui.statusBadge.className = 'pane-timer';
            ui.statusBadge.textContent = t('已停止 ', 'Stopped ') + sec;
          } else {
            ui.statusBadge.className = 'pane-timer is-done';
            ui.statusBadge.textContent = sec;
            ui.lastText = blk.raw;
          }
        },
        votes: info => {
          renderVoteStrip(info.sha256_16, info.votes || []);
        },
        lifecycle: lc => {
          lifecycle.update(lc);
        },
        done: async info => {
          if (!fromPane || !lastRunId) lastRunId = info.run_id || lastRunId;
          currentThreadId = info.thread_id || currentThreadId;
          if (info.lifecycle) lifecycle.update(info.lifecycle);
          if (pipeline !== 'converge' && mode !== 'solo' && (seats.length > 1 || countDistinctPaneReplies() >= 2)) {
            btnCross.hidden = false;
            btnSynth.hidden = false;
          }
          btnSeal.hidden = false;
          btnExport.hidden = false;
          if (pipeline === 'converge') setPhaseStep(5);
          await refreshCurrentThreadSnapshot();
          refreshQuotas();
          ctx.refreshThreads(currentThreadId);
        }
      }, localAbort.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err.translations || err.message, true);
    } finally {
      cleanupTimers();
      for (const r of new Set([...seats.map(s => s.role), ...Object.keys(blocks)])) {
        if (paneUI[r]) {
          paneUI[r].soloAbort = null;
          paneUI[r].setBusy(false);
        }
      }
      for (const blk of Object.values(blocks)) blk.mdBody.classList.remove('is-streaming');
      if (!fromPane) {
        setMasterStreamingState(false);
        masterAbortCtrl = null;
      }
    }
  }

  async function runCrossExam() {
    if (anySeatBusy() || !currentThreadId || !lastRunId) return;
    const localAbort = new AbortController();
    masterAbortCtrl = localAbort;
    setMasterStreamingState(true);
    btnCross.hidden = true;
    btnSynth.hidden = true;
    setPhaseStep(2);

    const blocks = {};
    try {
      await apiStream('/crossexam', {
        thread_id: currentThreadId,
        run_id: lastRunId,
        locale: document.documentElement.lang
      }, {
        envelope: env => {
          currentEnvelopes.push(env);
          syncBusToCtx();
        },
        phase: info => setPhaseStep(info.step),
        seat_start: ev => {
          paneUI[ev.role]?.setBusy(true, lastRunId);
          if (ev.phase === 'cross_exam') {
            blocks[ev.role] = createAssistantBlock(ev.role, t('第二阶 · 全员多向交叉质询', 'Phase 2 · Multi-Seat Critique'), 'is-critique');
          } else if (ev.phase === 'verdict') {
            blocks.lead = createAssistantBlock('lead', t('第三阶 · 口径 A 无异议综合定盘', 'Phase 3 · Caliber-A Synthesis'), 'is-synthesis');
          }
        },
        delta: ev => {
          const blk = blocks[ev.role];
          if (!blk) return;
          if (ev.reasoning) {
            blk.reasoning += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: Boolean(blk.raw), isLive: true });
          } else {
            blk.raw += ev.chunk;
            renderReasonTrace(blk, { hasAnswer: true, isLive: true });
            renderMarkdown(blk.mdBody, blk.raw);
          }
          paneUI[ev.role].stream.scrollTop = paneUI[ev.role].stream.scrollHeight;
        },
        seat_done: ev => {
          paneUI[ev.role]?.setBusy(false);
          const blk = blocks[ev.role];
          if (blk) {
            blk.mdBody.classList.remove('is-streaming');
            if (ev.status === 'done') paneUI[ev.role].lastText = blk.raw;
            else if (ev.error) blk.mdBody.append(el('div', 'pane-error', ev.error));
          }
        },
        votes: info => renderVoteStrip(info.sha256_16, info.votes || []),
        lifecycle: lc => lifecycle.update(lc),
        done: async () => {
          setPhaseStep(5);
          await refreshCurrentThreadSnapshot();
          refreshQuotas();
          ctx.refreshThreads(currentThreadId);
          notify(['已完成全员交叉质询、口径 A 综合与全席签批', 'Multi-directional convergence & sign-off complete']);
        }
      }, localAbort.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err.translations || err.message, true);
    } finally {
      for (const spec of SEAT_SPECS) paneUI[spec.role]?.setBusy(false);
      for (const blk of Object.values(blocks)) blk.mdBody.classList.remove('is-streaming');
      setMasterStreamingState(false);
      masterAbortCtrl = null;
    }
  }
  btnCross.onclick = runCrossExam;

  async function runSynthesis() {
    if (paneUI.lead.busy || !currentThreadId || !lastRunId) return;
    const localAbort = new AbortController();
    masterAbortCtrl = localAbort;
    setMasterStreamingState(true);
    paneUI.lead.setBusy(true, lastRunId);
    const blk = createAssistantBlock('lead', t('三席一致综合结论 · Lead', 'Consensus Synthesis · Lead'), 'is-synthesis');
    let raw = '';
    try {
      await apiStream('/synthesize', {
        thread_id: currentThreadId,
        run_id: lastRunId,
        route: seatConfig.lead.route,
        model: seatConfig.lead.model || '',
        locale: document.documentElement.lang
      }, {
        delta: ev => {
          if (!ev.reasoning) {
            raw += ev.chunk;
            renderMarkdown(blk.mdBody, raw);
            paneUI.lead.stream.scrollTop = paneUI.lead.stream.scrollHeight;
          }
        },
        error: ev => blk.mdBody.append(el('div', 'pane-error', ev.message || 'Synthesis failed')),
        done: async () => {
          paneUI.lead.lastText = raw;
          await refreshCurrentThreadSnapshot();
          refreshQuotas();
          ctx.refreshThreads(currentThreadId);
          notify(['已完成三席一致综合结论', 'Consensus synthesis complete']);
        }
      }, localAbort.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err.translations || err.message, true);
    } finally {
      blk.mdBody.classList.remove('is-streaming');
      paneUI.lead.setBusy(false);
      setMasterStreamingState(false);
      masterAbortCtrl = null;
    }
  }
  btnSynth.onclick = runSynthesis;

  async function runSeal() {
    if (!lastRunId) return;
    btnSeal.disabled = true;
    try {
      const pack = await api('/run/seal', { run_id: lastRunId });
      lastSealPackId = pack.pack_id || '';
      setPhaseStep(6); // All 5 steps including ⑤ 封存 green!
      const card = receipt(pack);
      paneUI.lead.stream.append(card);
      paneUI.lead.stream.scrollTop = paneUI.lead.stream.scrollHeight;
      notify(['已加盖本机 Ed25519 防篡改封条', 'Sealed locally with Ed25519']);
      ctx.refreshHistory();
    } catch (err) {
      notify(err.translations || err.message, true);
    } finally {
      btnSeal.disabled = false;
    }
  }
  btnSeal.onclick = runSeal;

  function exportMarkdown() {
    if (!currentThreadObj || !currentThreadObj.turns?.length) {
      return notify(['暂无可导出的对话内容', 'No thread turns to export'], true);
    }
    const lines = [
      `# ${currentThreadObj.title || 'Tongtou Matrix Session'}`,
      ``,
      `- **Generated by**: Tongtou Matrix (${mode.toUpperCase()})`,
      lastSealPackId ? `- **Local Ed25519 Seal ID**: \`${lastSealPackId}\`` : null,
      ``
    ].filter(x => x !== null);

    for (const [idx, turn] of currentThreadObj.turns.entries()) {
      lines.push(`## Turn ${idx + 1}: ${turn.prompt}`, ``);
      for (const s of turn.seats || []) {
        lines.push(`### [Round 1] ${s.role.toUpperCase()} — ${s.label || s.route} (\`${s.model || 'default'}\`, ${((s.elapsed_ms || 0) / 1000).toFixed(1)}s)`, ``);
        lines.push(s.output || s.error || '_(no output)_', ``);
      }
      for (const c of turn.critiques || []) {
        lines.push(`### [Round 2 Multi-Seat Critique] ${c.role.toUpperCase()} — ${c.label || c.route}`, ``);
        lines.push(c.output || c.error || '_(no output)_', ``);
      }
      if (turn.synthesis) {
        const shaTag = turn.synthesis_sha256_16 ? ` (Caliber-A sha256_16: \`${turn.synthesis_sha256_16}\`)` : '';
        lines.push(`### Converged Consensus Verdict${shaTag}`, ``, turn.synthesis, ``);
      }
      if (turn.votes?.length) {
        lines.push(`### All-Seat Sign-Off Votes`, ``);
        for (const v of turn.votes) {
          lines.push(`- **${v.role}** (${v.label}): \`${v.verdict}\` · \`blockers=${v.blockers}\` · \`sha256_16=${v.sha256_16}\` — ${v.note || ''}`);
        }
        lines.push(``);
      }
    }
    const blob = new Blob([lines.join('\n')], { type: 'text/markdown;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = Object.assign(document.createElement('a'), {
      href: url,
      download: `tongtou-report-${currentThreadId || 'session'}.md`
    });
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    notify(['已导出 Markdown 评审报告', 'Exported Markdown report']);
  }
  btnExport.onclick = exportMarkdown;

  function runDemo() {
    if (mode === 'solo') applyMode('trio');
    const prompt = inputEl.value.trim() || t('审查我们的新产品上线方案、架构解耦与安全边界', 'Review our launch plan, modular decoupling, and security boundaries');
    startStream(prompt, [
      { role: 'lead', route: 'sim:offline', model: 'offline' },
      { role: 'deputy_a', route: 'sim:offline', model: 'offline' },
      { role: 'deputy_b', route: 'sim:offline', model: 'offline' }
    ], 'converge');
  }
  demoChip.onclick = runDemo;

  sendBtn.onclick = () => startStream();

  // Composer keyboard handling: Enter to send, ArrowUp / ArrowDown for command history!
  inputEl.addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      startStream();
      return;
    }
    if (e.key === 'ArrowUp' && !e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
      const beforeCursor = inputEl.value.slice(0, inputEl.selectionStart);
      if (!beforeCursor.includes('\n') && cmdHistory.length > 0) {
        e.preventDefault();
        if (historyIdx === -1) {
          draftBeforeHistory = inputEl.value;
          historyIdx = cmdHistory.length - 1;
        } else if (historyIdx > 0) {
          historyIdx--;
        }
        inputEl.value = cmdHistory[historyIdx];
        autoGrow();
        inputEl.setSelectionRange(inputEl.value.length, inputEl.value.length);
      }
      return;
    }
    if (e.key === 'ArrowDown' && !e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
      const afterCursor = inputEl.value.slice(inputEl.selectionEnd);
      if (historyIdx !== -1 && !afterCursor.includes('\n')) {
        e.preventDefault();
        if (historyIdx < cmdHistory.length - 1) {
          historyIdx++;
          inputEl.value = cmdHistory[historyIdx];
        } else {
          historyIdx = -1;
          inputEl.value = draftBeforeHistory;
        }
        autoGrow();
        inputEl.setSelectionRange(inputEl.value.length, inputEl.value.length);
      }
    }
  });

  function newThread() {
    abortAllStreams();
    currentThreadId = '';
    currentThreadObj = null;
    currentEnvelopes = [];
    lastRunId = '';
    lastSealPackId = '';
    attachedFiles = [];
    renderAttachedChips();
    lifecycle.reset();
    leadCtxPct = 0;
    refreshQuotas();
    syncBusToCtx();
    setPhaseStep(0);
    btnCross.hidden = true;
    btnSynth.hidden = true;
    btnSeal.hidden = true;
    btnExport.hidden = true;
    shieldNotice.hidden = true;
    for (const spec of SEAT_SPECS) {
      paneUI[spec.role].lastText = '';
      paneUI[spec.role].statusBadge.textContent = '';
      paneUI[spec.role].statusBadge.className = 'pane-timer';
      renderPaneEmpty(spec.role);
    }
    updateLamp();
    inputEl.focus();
  }

  function loadThread(thread) {
    abortAllStreams();
    currentThreadId = thread.id;
    currentThreadObj = thread;
    currentEnvelopes = [];
    lastSealPackId = '';
    setPhaseStep(0);
    applyMode(thread.mode === 'solo' ? 'solo' : (thread.mode === 'quad' ? 'quad' : 'trio'));
    for (const spec of SEAT_SPECS) {
      paneUI[spec.role].stream.replaceChildren();
      paneUI[spec.role].lastText = '';
    }
    // Restore exact bound project worktree & seat models recorded on this thread (scoped strictly to this tab!)
    if (thread.worktree && thread.worktree !== ctx.workspace?.path) {
      api('/workspace', { path: thread.worktree, tab_only: true }).then(ws => ctx.updateWorkspace(ws)).catch(() => {});
    }
    const latestSeats = {};
    for (const turn of thread.turns || []) {
      for (const s of turn.seats || []) {
        if (s.role && s.route && s.route !== 'sim:offline') {
          latestSeats[s.role] = s;
        }
      }
    }
    for (const [r, st] of Object.entries(latestSeats)) {
      if (seatConfig[r] && ctx.models.some(m => m.route === st.route)) {
        seatConfig[r] = { route: st.route, model: st.model || '', effort: st.effort || '' };
        paneUI[r]?.syncControls();
      }
    }
    let lastHadSynth = false;
    for (const turn of thread.turns || []) {
      lastRunId = turn.run_id;
      lastHadSynth = Boolean(turn.synthesis);
      if (turn.prompt) pushCommandHistory(turn.prompt);
      if (turn.envelopes?.length) currentEnvelopes.push(...turn.envelopes);
      for (const s of turn.seats || []) {
        if (!paneUI[s.role]) continue;
        appendUserBubble(s.role, turn.prompt, turn.files || []);
        const effLabel = s.effort ? ` (${s.effort})` : '';
        const blk = createAssistantBlock(s.role, `${s.label || s.route} · ${s.model || ''}${effLabel}`);
        blk.mdBody.classList.remove('is-streaming');
        if (s.reasoning) {
          blk.reasoning = s.reasoning;
          renderReasonTrace(blk, { hasAnswer: Boolean(s.output), isLive: false });
        }
        renderMarkdown(blk.mdBody, s.output || '');
        if (s.error) blk.mdBody.append(el('div', 'pane-error', s.error));
        paneUI[s.role].lastText = s.output || '';
        paneUI[s.role].statusBadge.textContent = ((s.elapsed_ms || 0) / 1000).toFixed(1) + 's';
        paneUI[s.role].statusBadge.className = 'pane-timer ' + (s.status === 'error' ? 'is-err' : 'is-done');
      }
      for (const c of turn.critiques || []) {
        if (!paneUI[c.role]) continue;
        const cb = createAssistantBlock(c.role, t('第二阶 · 全员多向交叉质询', 'Phase 2 · Multi-Seat Critique'), 'is-critique');
        cb.mdBody.classList.remove('is-streaming');
        renderMarkdown(cb.mdBody, c.output || '');
        if (c.error) cb.mdBody.append(el('div', 'pane-error', c.error));
        paneUI[c.role].lastText = c.output || paneUI[c.role].lastText;
      }
      if (turn.synthesis) {
        const sb = createAssistantBlock('lead', t('第三阶 · 口径 A 无异议综合定盘', 'Phase 3 · Caliber-A Synthesis'), 'is-synthesis');
        sb.mdBody.classList.remove('is-streaming');
        renderMarkdown(sb.mdBody, turn.synthesis);
        paneUI.lead.lastText = turn.synthesis;
      }
      if (turn.synthesis_sha256_16 || turn.votes?.length) {
        renderVoteStrip(turn.synthesis_sha256_16, turn.votes || []);
      }
      updateLamp(turn.grade);
    }
    syncBusToCtx();
    lifecycle.update(thread.lifecycle || null);
    refreshQuotas();
    btnCross.hidden = mode === 'solo' || !lastRunId || lastHadSynth;
    btnSynth.hidden = mode === 'solo' || !lastRunId || lastHadSynth;
    btnSeal.hidden = !lastRunId;
    btnExport.hidden = !lastRunId;
    if (lastHadSynth) setPhaseStep(5);
  }

  function refreshModels() {
    for (const spec of SEAT_SPECS) {
      paneUI[spec.role].syncControls();
      if (!currentThreadId && (paneUI[spec.role].stream.querySelector('.pane-empty') || paneUI[spec.role].stream.querySelector('.lead-welcome') || paneUI[spec.role].stream.querySelector('.solo-welcome'))) {
        renderPaneEmpty(spec.role);
      }
    }
    renderTargetPills();
    updateLamp();
    syncProjectTitle();
  }

  function setLeadRoute(route) {
    const m = ctx.models.find(x => x.route === route);
    if (!m) return;
    seatConfig.lead = { route, ...defaultVariantFor(m) };
    paneUI.lead.syncControls();
    updateLamp();
    if (!m.ready) ctx.drawer.open('models', m.name);
  }

  syncProjectTitle();
  if (initialLaunchMode) applyMode(initialLaunchMode);
  return { newThread, loadThread, refreshModels, applyMode, runDemo, runCrossExam, runSynthesis, runSeal, exportMarkdown, setLeadRoute, syncProjectTitle };
}
