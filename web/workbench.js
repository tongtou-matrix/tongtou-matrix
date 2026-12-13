import { api, apiStream, el, icon, localize, notify, receipt, t } from './api.js';
import { createLifecycleController } from './lifecycle.js';
import { renderMarkdown } from './markdown.js';

const SEAT_SPECS = [
  { role: 'lead', accent: 'lead', short: ['主写席', 'Lead'], title: ['主写席 · Lead', 'Lead'], hint: ['牵头设计、多向辩论与口径 A 归零综合', 'Primary plan, debate & Caliber-A synthesis'] },
  { role: 'deputy_a', accent: 'deputy-a', short: ['审席 A', 'Deputy A'], title: ['审席 A · 架构边界', 'Deputy A · Arch'], hint: ['独立盲审 + 全员多向质询 + 指纹表决', 'Blind review + cross-exam + sha256_16 vote'] },
  { role: 'deputy_b', accent: 'deputy-b', short: ['审席 B', 'Deputy B'], title: ['审席 B · 安全落地', 'Deputy B · Risk'], hint: ['独立盲审 + 安全回滚挑刺 + 指纹表决', 'Blind review + risk audit + sha256_16 vote'] },
  { role: 'blade', accent: 'blade', short: ['第 4 屏', '4th Blade'], title: ['第 4 刀刃 · 冷眼专席', '4th Blade'], hint: ['左侧下分屏专席，直击高难架构与安全前提', 'Left-bottom specialist blade for critical tasks'] }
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
  assign('blade', ['cli:claude', 'api:deepseek', 'api:gemini', 'cli:gemini']);
  return chosen;
}

function gradeMeta(grade, activeSeats, models) {
  const byRoute = Object.fromEntries(models.map(m => [m.route, m]));
  const vendors = [...new Set(activeSeats.map(s => byRoute[s.route]?.vendor).filter(Boolean))];
  if (grade === 'solo' || activeSeats.length <= 1) {
    return { cls: 'is-solo', text: ['单屏专注', 'Solo Focus'] };
  }
  if (grade === 'simulated' || grade === 'mixed_demo') {
    return { cls: 'is-demo', text: ['离线演示', 'Offline Demo'] };
  }
  if (grade === 'cross_vendor_independent') {
    const suffix = vendors.length ? ` · ${vendors.join(' / ')}` : '';
    return { cls: 'is-good', text: [`${activeSeats.length} 厂独立交叉审` + suffix, `${activeSeats.length} Vendors Independent` + suffix] };
  }
  if (grade === 'same_vendor_warning') {
    return { cls: 'is-warn', text: ['同厂复核 · 建议换不同厂商', 'Same Vendor · Mix providers'] };
  }
  return { cls: 'is-warn', text: ['多席辅助', 'Assisted Multi-Seat'] };
}

function computeClientGrade(activeSeats, models) {
  if (activeSeats.length <= 1) return 'solo';
  const byRoute = Object.fromEntries(models.map(m => [m.route, m]));
  const provs = activeSeats.map(s => byRoute[s.route]?.provider || 'unknown');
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
  let autoConverge = false;
  let permission = 'read_only';
  let redactOn = true;
  let attachDiff = false;
  let attachedFiles = [];
  let currentThreadId = '';
  let currentThreadObj = null;
  let currentEnvelopes = [];
  let lastRunId = '';
  let lastSealPackId = '';
  let streaming = false;
  let abortCtrl = null;
  let seatConfig = pickDefaults(ctx.models);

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
    isStreaming: () => streaming,
    getInputText: () => inputEl.value,
    getLeadSeat: () => seatConfig.lead,
    onRunStep: stepPrompt => startStream(stepPrompt, undefined, autoConverge ? 'converge' : 'blind'),
    onRefreshThreads: id => ctx.refreshThreads(id)
  });

  toolbarEl.replaceChildren(
    el('div', 'toolbar-left',
      railExpandBtn,
      el('div', 'mode-seg', btnSolo, btnTrio),
      btnBlade,
      lampPill,
      phaseBar,
      lifecycle.pill),
    el('div', 'toolbar-right', btnCross, btnSynth, btnSeal, btnExport, btnGit, btnCmdK, btnHelp)
  );

  function updateLamp(gradeOverride = '') {
    const allActive = activeRoles().map(role => ({ role, route: seatConfig[role].route }));
    const g = gradeOverride || computeClientGrade(allActive, ctx.models);
    const info = gradeMeta(g, allActive, ctx.models);
    lampPill.className = 'lamp-pill ' + info.cls;
    lampText.replaceChildren(el('span', '', info.text));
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
    const clamped = Math.max(11, Math.min(24, Number(px) || 13.5));
    paneFonts[role] = clamped;
    ui.el.style.setProperty('--pane-font', clamped + 'px');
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

  // Global 3-gear speed switcher (⚡ 极速 low / ⚖ 标准 medium / 🧠 深思 high)
  function setGlobalEffortGear(gear) {
    speedPreset = speedPreset === gear ? '' : gear;
    const targetEff = speedPreset;
    for (const role of activeRoles()) {
      const m = ctx.models.find(x => x.route === seatConfig[role].route);
      const v = (m?.variants || []).find(x => x.id === seatConfig[role].model) || m?.variants?.[0];
      if (!v?.efforts?.length) continue;
      if (!targetEff) {
        seatConfig[role].effort = v.default_effort || v.efforts[0].id;
      } else if (v.efforts.some(e => e.id === targetEff)) {
        seatConfig[role].effort = targetEff;
      }
      paneUI[role].syncControls();
    }
    renderTargetPills();
    if (targetEff) {
      const names = { low: ['⚡ 极速 Low', '⚡ Fast Low'], medium: ['⚖ 标准 Medium', '⚖ Balanced Medium'], high: ['🧠 深思 High', '🧠 Deep High'] };
      notify([`已将当前席位统一切至 ${names[targetEff][0]}`, `Switched active seats to ${names[targetEff][1]}`]);
    }
  }

  function renderTargetPills() {
    const roles = activeRoles();
    const gears = [
      { id: 'low', label: ['⚡ 极速', '⚡ Fast'] },
      { id: 'medium', label: ['⚖ 标准', '⚖ Med'] },
      { id: 'high', label: ['🧠 深思', '🧠 Deep'] }
    ];
    const gearGroup = el('div', 'speed-gears',
      el('span', 'target-hint', ['速度档：', 'Speed:']),
      ...gears.map(g => {
        const b = el('button', 'target-pill' + (speedPreset === g.id ? ' is-active' : ''), el('span', '', g.label));
        b.type = 'button';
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
      { key: 'all', label: [`@全部 (${roles.length})`, `@All (${roles.length})`] },
      ...roles.map(r => {
        const spec = SEAT_SPECS.find(s => s.role === r);
        return { key: r, label: [`@${spec.short[0]}`, `@${spec.short[1]}`] };
      })
    ];
    const routeGroup = el('div', 'row-sm wrap',
      el('span', 'target-hint', ['派发：', 'To:']),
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
    convergeBtn.hidden = mode === 'solo';
    for (const spec of SEAT_SPECS) {
      paneUI[spec.role].el.hidden = !activeRoles().includes(spec.role);
      paneUI[spec.role].zoomBtn.replaceChildren(icon('maximize'));
      paneUI[spec.role].zoomBtn.hidden = mode === 'solo';
    }
    if (!activeRoles().includes(focusedRole)) setFocusedPane('lead');
    syncGridColumns();
    renderTargetPills();
    updateLamp();
  }

  btnSolo.onclick = () => applyMode('solo');
  btnTrio.onclick = () => applyMode(mode === 'quad' ? 'quad' : 'trio');
  btnBlade.onclick = () => applyMode(mode === 'quad' ? 'trio' : 'quad');

  function populateSelect(selectEl, currentRoute) {
    selectEl.replaceChildren();
    const groups = [
      ['cli', ['⚡ 本机官方 CLI（免 API Key）', '⚡ Official Local CLIs (No API Key)']],
      ['api', ['🌐 国内外主流 API（10 家）', '🌐 Global & Domestic APIs']],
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
        const note = m.ready ? '' : (m.group === 'cli' ? t(' (未安装)', ' (install)') : t(' (配 Key)', ' (key)'));
        opt.textContent = `${mark}${m.label}${note}`;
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
        el('h2', 'welcome-heading', ['一窗三屏 · 多人多向通信与口径 A 定盘工作台', '1-Window 3-Pane Multi-Directional Convergence IDE']),
        el('p', 'pane-empty-hint', [
          '全席支持广播与点对点信封转交（pkg/protocol v1）+ 口径 A sha256_16 全员签批：',
          'Broadcast & point-to-point protocol.Envelope bus + Caliber-A sha256_16 sign-off:'
        ]),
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
    stopSeatBtn.onclick = async () => {
      if (!lastRunId) return;
      stopSeatBtn.disabled = true;
      try { await api('/stream/stop', { run_id: lastRunId, role: spec.role }); } catch {}
      stopSeatBtn.disabled = false;
      stopSeatBtn.hidden = true;
    };

    const copyPaneBtn = el('button', 'icon-btn btn-xs', icon('copy'));
    copyPaneBtn.type = 'button';
    localize(copyPaneBtn, 'title', ['复制本席最新回复', 'Copy latest reply']);

    const zoomBtn = el('button', 'icon-btn btn-xs', icon('maximize'));
    zoomBtn.type = 'button';
    localize(zoomBtn, 'title', ['放大/还原当前席位 (Esc)', 'Zoom / Restore pane (Esc)']);
    zoomBtn.onclick = () => toggleZoom(spec.role);

    const streamBox = el('div', 'pane-stream');

    const head = el('div', 'pane-head',
      el('div', 'pane-head-left',
        el('span', 'role-dot role-' + spec.accent),
        localize(el('span', 'pane-role', spec.short), 'title', spec.title),
        routeSel,
        modelSel,
        effortSel,
        setupBtn),
      el('div', 'pane-head-right', fontBadge, statusBadge, stopSeatBtn, copyPaneBtn, zoomBtn));

    const paneEl = el('section', 'pane pane-' + spec.accent, head, streamBox);
    paneEl.dataset.role = spec.role;
    paneEl.addEventListener('mousedown', () => setFocusedPane(spec.role));
    paneEl.addEventListener('focusin', () => setFocusedPane(spec.role));

    const syncControls = () => {
      const cur = seatConfig[spec.role];
      populateSelect(routeSel, cur.route);
      const synced = populateVariantsAndEfforts(modelSel, effortSel, cur.route, cur.model, cur.effort);
      cur.model = synced.model;
      cur.effort = synced.effort;
      const m = ctx.models.find(x => x.route === cur.route);
      setupBtn.hidden = !m || m.ready;
      setupBtn.onclick = () => ctx.drawer.open('models', m?.name || '');
    };

    routeSel.onchange = () => {
      const m = ctx.models.find(x => x.route === routeSel.value);
      seatConfig[spec.role] = { route: routeSel.value, ...defaultVariantFor(m) };
      syncControls();
      updateLamp();
    };
    modelSel.onchange = () => {
      const m = ctx.models.find(x => x.route === seatConfig[spec.role].route);
      const v = (m?.variants || []).find(x => x.id === modelSel.value);
      seatConfig[spec.role].model = modelSel.value;
      seatConfig[spec.role].effort = v?.default_effort || '';
      syncControls();
    };
    effortSel.onchange = () => {
      seatConfig[spec.role].effort = effortSel.value;
      speedPreset = '';
      renderTargetPills();
    };

    paneUI[spec.role] = {
      el: paneEl, routeSel, modelSel, effortSel, setupBtn, fontBadge, statusBadge, stopSeatBtn,
      copyPaneBtn, zoomBtn, stream: streamBox, lastText: '', syncControls
    };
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
  stage.append(splitter);
  setFocusedPane('lead');

  // --- Bottom Floating Command Composer + @File Picker ---
  const inputEl = el('textarea', 'composer-input');
  inputEl.rows = 2;
  localize(inputEl, 'placeholder', [
    '输入指令（↑/↓ 调出历史命令，点任意屏按 ⌘+/⌘- 缩放字号，Enter 发送）…',
    'Ask anything (↑/↓ recall command history, click any pane + ⌘+/⌘- zoom font, Enter send)…'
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
    const clean = promptText.trim();
    if (!clean) return;
    if (cmdHistory[cmdHistory.length - 1] !== clean) {
      cmdHistory.push(clean);
      if (cmdHistory.length > 100) cmdHistory = cmdHistory.slice(-100);
      saveCmdHistory(cmdHistory);
    }
    historyIdx = -1;
    draftBeforeHistory = '';
  }

  const convergeBtn = el('button', 'chip-toggle', icon('zap'), el('span', '', ['自动定盘', 'Auto-Converge']));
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
    const res = await api('/workspace/files').catch(() => ({ files: [] }));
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

  const sendBtn = el('button', 'btn-send', icon('send'), el('span', '', ['发送', 'Send']));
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

  rootEl.replaceChildren(lifecycle.stepBar, stage, composerBar);
  applyMode('trio');

  // --- Point-to-Point Seat Handoff (FromSeat -> ToSeat) ---
  async function runSeatHandoff(fromRole, toRole, content) {
    if (streaming || !content.trim()) return;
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
    abortCtrl = new AbortController();
    setStreamingState(true);
    const fromSpec = SEAT_SPECS.find(s => s.role === fromRole);
    const blk = createAssistantBlock(
      toRole,
      t(`⇄ 点对点回应（接收自 ${fromSpec.short[0]}）`, `⇄ Peer Reply (from ${fromSpec.short[1]})`),
      'is-critique'
    );
    paneUI[toRole].stopSeatBtn.hidden = false;
    try {
      await apiStream('/handoff', {
        thread_id: currentThreadId,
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
            blk.reasonWrap.hidden = false;
            if (!blk.raw) blk.reasonWrap.open = true;
            blk.reasonBody.textContent = blk.reasoning;
          } else {
            if (!blk.raw && blk.reasonWrap.open) blk.reasonWrap.open = false;
            blk.raw += ev.chunk;
            renderMarkdown(blk.mdBody, blk.raw);
          }
          paneUI[toRole].stream.scrollTop = paneUI[toRole].stream.scrollHeight;
        },
        seat_done: ev => {
          blk.mdBody.classList.remove('is-streaming');
          paneUI[toRole].stopSeatBtn.hidden = true;
          if (ev.status === 'done') paneUI[toRole].lastText = blk.raw;
          else if (ev.error) blk.mdBody.append(el('div', 'pane-error', ev.error));
        }
      }, abortCtrl.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err.translations || err.message, true);
    } finally {
      blk.mdBody.classList.remove('is-streaming');
      paneUI[toRole].stopSeatBtn.hidden = true;
      setStreamingState(false);
      abortCtrl = null;
    }
  }

  function setStreamingState(active) {
    streaming = active;
    if (active) {
      sendBtn.classList.add('is-stop');
      sendBtn.replaceChildren(icon('stop'), el('span', '', ['停止', 'Stop']));
    } else {
      sendBtn.classList.remove('is-stop');
      sendBtn.replaceChildren(icon('send'), el('span', '', ['发送', 'Send']));
    }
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
    const reasonWrap = el('details', 'reason-box',
      el('summary', '', ['思考与执行轨迹', 'Thinking & Tool Trace']),
      reasonBody);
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

    const blkState = { block: null, reasonWrap, reasonBody, mdBody, raw: '', reasoning: '' };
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

  async function startStream(promptOverride = '', seatsOverride = null, pipelineOverride = '') {
    if (streaming) {
      abortCtrl?.abort();
      return;
    }
    const promptText = (promptOverride || inputEl.value).trim();
    if (!promptText) {
      inputEl.focus();
      return;
    }
    const seats = seatsOverride || activeSeatPayload();
    const pipeline = pipelineOverride || (autoConverge && seats.length > 1 ? 'converge' : 'blind');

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
    btnCross.hidden = true;
    btnSynth.hidden = true;
    btnSeal.hidden = true;
    btnExport.hidden = true;
    currentEnvelopes = [];
    syncBusToCtx();
    setPhaseStep(pipeline === 'converge' ? 1 : 0);

    abortCtrl = new AbortController();
    setStreamingState(true);

    const blocks = {};
    const timers = {};
    const startedAt = {};

    const startSeatBlock = (role, label, variant = '') => {
      clearInterval(timers[role]);
      blocks[role] = createAssistantBlock(role, label, variant);
      startedAt[role] = performance.now();
      const ui = paneUI[role];
      ui.statusBadge.className = 'pane-timer is-live';
      ui.statusBadge.textContent = '0.0s';
      ui.stopSeatBtn.hidden = false;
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

    try {
      await apiStream('/stream', {
        thread_id: currentThreadId,
        prompt: promptText,
        mode,
        pipeline,
        permission,
        redact: redactOn,
        attach_diff: attachDiff,
        files: filesToSend,
        locale: document.documentElement.lang,
        seats
      }, {
        meta: info => {
          currentThreadId = info.thread_id || currentThreadId;
          lastRunId = info.run_id || '';
          lastSealPackId = '';
          updateLamp(info.independence_grade);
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
          }
        },
        delta: ev => {
          const blk = blocks[ev.role];
          if (!blk) return;
          if (ev.reasoning) {
            blk.reasoning += ev.chunk;
            blk.reasonWrap.hidden = false;
            if (!blk.raw) blk.reasonWrap.open = true;
            blk.reasonBody.textContent = blk.reasoning;
          } else {
            if (!blk.raw && blk.reasonWrap.open) blk.reasonWrap.open = false;
            blk.raw += ev.chunk;
            renderMarkdown(blk.mdBody, blk.raw);
          }
          paneUI[ev.role].stream.scrollTop = paneUI[ev.role].stream.scrollHeight;
        },
        seat_done: ev => {
          clearInterval(timers[ev.role]);
          const ui = paneUI[ev.role];
          const blk = blocks[ev.role];
          if (!ui || !blk) return;
          ui.stopSeatBtn.hidden = true;
          blk.mdBody.classList.remove('is-streaming');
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
          lastRunId = info.run_id || lastRunId;
          currentThreadId = info.thread_id || currentThreadId;
          if (info.lifecycle) lifecycle.update(info.lifecycle);
          if (seats.length > 1 && pipeline !== 'converge') {
            btnCross.hidden = false;
            btnSynth.hidden = false;
          }
          btnSeal.hidden = false;
          btnExport.hidden = false;
          if (pipeline === 'converge') setPhaseStep(5);
          await refreshCurrentThreadSnapshot();
          ctx.refreshThreads(currentThreadId);
        }
      }, abortCtrl.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err.translations || err.message, true);
    } finally {
      cleanupTimers();
      for (const spec of SEAT_SPECS) paneUI[spec.role].stopSeatBtn.hidden = true;
      for (const blk of Object.values(blocks)) blk.mdBody.classList.remove('is-streaming');
      setStreamingState(false);
      abortCtrl = null;
    }
  }

  async function runCrossExam() {
    if (streaming || !currentThreadId || !lastRunId) return;
    abortCtrl = new AbortController();
    setStreamingState(true);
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
            blk.reasonWrap.hidden = false;
            blk.reasonBody.textContent = blk.reasoning;
          } else {
            blk.raw += ev.chunk;
            renderMarkdown(blk.mdBody, blk.raw);
          }
          paneUI[ev.role].stream.scrollTop = paneUI[ev.role].stream.scrollHeight;
        },
        seat_done: ev => {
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
          ctx.refreshThreads(currentThreadId);
          notify(['已完成全员交叉质询、口径 A 综合与全席签批', 'Multi-directional convergence & sign-off complete']);
        }
      }, abortCtrl.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err.translations || err.message, true);
    } finally {
      for (const blk of Object.values(blocks)) blk.mdBody.classList.remove('is-streaming');
      setStreamingState(false);
      abortCtrl = null;
    }
  }
  btnCross.onclick = runCrossExam;

  async function runSynthesis() {
    if (streaming || !currentThreadId || !lastRunId) return;
    abortCtrl = new AbortController();
    setStreamingState(true);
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
          ctx.refreshThreads(currentThreadId);
          notify(['已完成三席一致综合结论', 'Consensus synthesis complete']);
        }
      }, abortCtrl.signal);
    } catch (err) {
      if (err?.name !== 'AbortError') notify(err.translations || err.message, true);
    } finally {
      blk.mdBody.classList.remove('is-streaming');
      setStreamingState(false);
      abortCtrl = null;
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
    if (streaming) abortCtrl?.abort();
    currentThreadId = '';
    currentThreadObj = null;
    currentEnvelopes = [];
    lastRunId = '';
    lastSealPackId = '';
    attachedFiles = [];
    renderAttachedChips();
    lifecycle.reset();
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
    if (streaming) abortCtrl?.abort();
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
          blk.reasonWrap.hidden = false;
          blk.reasonBody.textContent = s.reasoning;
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
    btnCross.hidden = mode === 'solo' || !lastRunId || lastHadSynth;
    btnSynth.hidden = mode === 'solo' || !lastRunId || lastHadSynth;
    btnSeal.hidden = !lastRunId;
    btnExport.hidden = !lastRunId;
    if (lastHadSynth) setPhaseStep(5);
  }

  function refreshModels() {
    for (const spec of SEAT_SPECS) {
      paneUI[spec.role].syncControls();
      if (!currentThreadId && (paneUI[spec.role].stream.querySelector('.pane-empty') || paneUI[spec.role].stream.querySelector('.lead-welcome'))) {
        renderPaneEmpty(spec.role);
      }
    }
    renderTargetPills();
    updateLamp();
  }

  function setLeadRoute(route) {
    const m = ctx.models.find(x => x.route === route);
    if (!m) return;
    seatConfig.lead = { route, ...defaultVariantFor(m) };
    paneUI.lead.syncControls();
    updateLamp();
    if (!m.ready) ctx.drawer.open('models', m.name);
  }

  return { newThread, loadThread, refreshModels, applyMode, runDemo, runCrossExam, runSynthesis, runSeal, exportMarkdown, setLeadRoute };
}
