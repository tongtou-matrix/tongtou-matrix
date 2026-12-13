import { api, apiStream, el, icon, localize, notify, receipt, t } from './api.js';
import { renderMarkdown } from './markdown.js';

const SEAT_SPECS = [
  { role: 'lead', accent: 'lead', short: ['主写席', 'Lead'], title: ['主写席 · Lead', 'Lead'], hint: ['牵头设计、核心方案与最终综合定盘', 'Primary plan, code & converged verdict'] },
  { role: 'deputy_a', accent: 'deputy-a', short: ['审席 A', 'Deputy A'], title: ['审席 A · 架构边界', 'Deputy A · Arch'], hint: ['独立盲审 + 第二阶交叉挑刺架构盲区', 'Blind review + Phase-2 cross-examination'] },
  { role: 'deputy_b', accent: 'deputy-b', short: ['审席 B', 'Deputy B'], title: ['审席 B · 安全落地', 'Deputy B · Risk'], hint: ['独立盲审 + 第二阶交叉核查安全与回滚', 'Blind review + Phase-2 security & rollback audit'] },
  { role: 'blade', accent: 'blade', short: ['第 4 屏', '4th Blade'], title: ['第 4 刀刃 · 冷眼专席', '4th Blade'], hint: ['高难任务按需唤出，直击隐含致命前提', 'On-demand specialist challenger for critical tasks'] }
];

const WORKFLOW_CARDS = [
  {
    icon: 'zap',
    title: ['三阶自动交叉定盘（盲写 → 互审 → 归零决议）', '3-Phase Auto Cross-Examine & Converge'],
    prompt: ['请针对当前项目的核心架构与上线前风险执行完整三阶评审：先独立盲写，再交叉挑刺漏洞，最后合成一份零分歧执行决议。', 'Run a full 3-phase review on our architecture and pre-launch risks: blind drafts, cross-examination, and final converged verdict.'],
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
        chosen[role] = { route: m.route, model: m.active_model || 'default' };
        usedProviders.push(m.provider);
        return;
      }
    }
    const fb = firstReady(usedProviders) || firstReady([]);
    if (fb) {
      chosen[role] = { route: fb.route, model: fb.active_model || 'default' };
      usedProviders.push(fb.provider);
      return;
    }
    chosen[role] = { route: 'sim:offline', model: 'offline' };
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
  let targetRole = 'all';
  let splitRatio = 52;
  let autoConverge = false;
  let permission = 'read_only';
  let redactOn = true;
  let attachDiff = false;
  let attachedFiles = [];
  let currentThreadId = '';
  let currentThreadObj = null;
  let lastRunId = '';
  let lastSealPackId = '';
  let streaming = false;
  let abortCtrl = null;
  let seatConfig = pickDefaults(ctx.models);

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
      model: seatConfig[role].model || ''
    }));
  }

  // --- Toolbar ---
  const lampDot = el('span', 'lamp-dot');
  const lampText = el('span', 'lamp-text');
  const lampPill = el('div', 'lamp-pill', lampDot, lampText);

  const phaseStep1 = el('span', 'phase-step', ['① 盲写', '① Draft']);
  const phaseStep2 = el('span', 'phase-step', ['② 互审', '② Cross-Exam']);
  const phaseStep3 = el('span', 'phase-step', ['③ 定盘', '③ Verdict']);
  const phaseBar = el('div', 'phase-stepper', phaseStep1, el('span', 'phase-sep', '›'), phaseStep2, el('span', 'phase-sep', '›'), phaseStep3);
  phaseBar.hidden = true;

  function setPhaseStep(step) {
    if (!step) {
      phaseBar.hidden = true;
      return;
    }
    phaseBar.hidden = false;
    [phaseStep1, phaseStep2, phaseStep3].forEach((node, idx) => {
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

  const btnCross = el('button', 'tool-btn is-accent', icon('zap'), el('span', '', ['交叉定盘', 'Cross-Exam']));
  btnCross.type = 'button';
  btnCross.hidden = true;

  const btnSynth = el('button', 'tool-btn', icon('sparkles'), el('span', '', ['快速综合', 'Synthesize']));
  btnSynth.type = 'button';
  btnSynth.hidden = true;

  const btnSeal = el('button', 'tool-btn', icon('shield'), el('span', '', ['封存证明', 'Seal Proof']));
  btnSeal.type = 'button';
  btnSeal.hidden = true;

  const btnExport = el('button', 'tool-btn', icon('download'), el('span', '', ['导出 .md', 'Export .md']));
  btnExport.type = 'button';
  btnExport.hidden = true;

  const btnGit = el('button', 'tool-btn', icon('git'), el('span', '', ['Git 改动', 'Git Diff']));
  btnGit.type = 'button';
  btnGit.onclick = () => ctx.drawer.open('workspace');

  const btnCmdK = el('button', 'tool-btn cmdk-btn', icon('search'), el('kbd', 'kbd-inline', '⌘K'));
  btnCmdK.type = 'button';
  localize(btnCmdK, 'title', ['全局命令面板 (⌘K)', 'Command Palette (⌘K)']);
  btnCmdK.onclick = () => ctx.openPalette?.();

  const mobileMenuBtn = el('button', 'icon-btn mobile-only', icon('panelLeft'));
  mobileMenuBtn.type = 'button';
  mobileMenuBtn.onclick = () => document.getElementById('shell').classList.toggle('rail-collapsed');

  toolbarEl.replaceChildren(
    el('div', 'toolbar-left',
      mobileMenuBtn,
      el('div', 'mode-seg', btnSolo, btnTrio),
      btnBlade,
      lampPill,
      phaseBar),
    el('div', 'toolbar-right', btnCross, btnSynth, btnSeal, btnExport, btnGit, btnCmdK)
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

  window.addEventListener('keydown', e => {
    if (e.key === 'Escape' && zoomedRole && document.getElementById('drawer').hidden && !ctx.isPaletteOpen?.()) {
      toggleZoom('');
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

  function renderTargetPills() {
    const roles = activeRoles();
    if (roles.length <= 1) {
      targetRole = 'all';
      targetBar.hidden = true;
      return;
    }
    targetBar.hidden = false;
    if (targetRole !== 'all' && !roles.includes(targetRole)) targetRole = 'all';
    const items = [
      { key: 'all', label: [`@全部 (${roles.length})`, `@All (${roles.length})`] },
      ...roles.map(r => {
        const spec = SEAT_SPECS.find(s => s.role === r);
        return { key: r, label: [`@${spec.short[0]}`, `@${spec.short[1]}`] };
      })
    ];
    targetBar.replaceChildren(
      el('span', 'target-hint', ['派发目标：', 'Send to:']),
      ...items.map(it => {
        const b = el('button', 'target-pill' + (targetRole === it.key ? ' is-active' : ''), el('span', '', it.label));
        b.type = 'button';
        b.onclick = () => { targetRole = it.key; renderTargetPills(); };
        return b;
      })
    );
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

  function populateModelChoices(modelEl, route, activeVal) {
    modelEl.replaceChildren();
    const m = ctx.models.find(x => x.route === route);
    const choices = m?.model_choices || [];
    if (!choices.length || route === 'sim:offline') {
      modelEl.hidden = true;
      return;
    }
    modelEl.hidden = false;
    for (const ch of choices) {
      const opt = document.createElement('option');
      opt.value = ch;
      opt.textContent = ch === 'default' ? t('默认档', 'default') : ch;
      if (ch === activeVal || (!activeVal && ch === m.active_model)) opt.selected = true;
      modelEl.append(opt);
    }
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
            `${cliCount} 个本机 CLI 已就绪 · ${totalCount} 款国内外模型随切随用 · 零遥测`,
            `${cliCount} Local CLIs Ready · ${totalCount} Models Available · Zero Telemetry`
          ])),
        el('h2', 'welcome-heading', ['一窗三屏 · 跨厂商交叉质询与定盘工作台', '1-Window 3-Pane Cross-Vendor Convergence IDE']),
        el('p', 'pane-empty-hint', [
          '支持“独立盲写 → 多向交叉挑刺 → 主席归零定盘”全自动三阶闭环：',
          'Stream blind drafts, cross-examinations, and zero-conflict consensus verdicts in one breath:'
        ]),
        cards));
  }

  for (const spec of SEAT_SPECS) {
    const routeSel = el('select', 'pane-select');
    const modelSel = el('select', 'pane-model-select');
    const setupBtn = el('button', 'btn-setup-key', icon('key'), el('span', '', ['安装/配Key', 'Setup']));
    setupBtn.type = 'button';
    setupBtn.hidden = true;

    const statusBadge = el('span', 'pane-timer');
    const stopSeatBtn = el('button', 'btn-stop-seat', icon('stop'));
    stopSeatBtn.type = 'button';
    stopSeatBtn.hidden = true;
    localize(stopSeatBtn, 'title', ['仅停止本席位运行', 'Stop only this seat']);
    stopSeatBtn.onclick = async () => {
      if (!lastRunId) return;
      stopSeatBtn.disabled = true;
      try {
        await api('/stream/stop', { run_id: lastRunId, role: spec.role });
      } catch {
        // Ignore if seat already finished
      } finally {
        stopSeatBtn.disabled = false;
        stopSeatBtn.hidden = true;
      }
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
        el('span', 'pane-role', spec.title),
        routeSel,
        modelSel,
        setupBtn),
      el('div', 'pane-head-right', statusBadge, stopSeatBtn, copyPaneBtn, zoomBtn));

    const paneEl = el('section', 'pane pane-' + spec.accent, head, streamBox);
    paneEl.dataset.role = spec.role;

    const syncControls = () => {
      const cur = seatConfig[spec.role];
      populateSelect(routeSel, cur.route);
      populateModelChoices(modelSel, cur.route, cur.model);
      const m = ctx.models.find(x => x.route === cur.route);
      setupBtn.hidden = !m || m.ready;
      setupBtn.onclick = () => ctx.drawer.open('models', m?.name || '');
    };

    routeSel.onchange = () => {
      const m = ctx.models.find(x => x.route === routeSel.value);
      seatConfig[spec.role] = { route: routeSel.value, model: m?.active_model || '' };
      syncControls();
      updateLamp();
    };
    modelSel.onchange = () => { seatConfig[spec.role].model = modelSel.value; };

    paneUI[spec.role] = {
      el: paneEl, routeSel, modelSel, setupBtn, statusBadge, stopSeatBtn, copyPaneBtn, zoomBtn,
      stream: streamBox, lastText: '', syncControls
    };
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

  // --- Bottom Floating Command Composer + @File Picker ---
  const inputEl = el('textarea', 'composer-input');
  inputEl.rows = 2;
  localize(inputEl, 'placeholder', [
    '输入指令，Enter 同步派发一窗三屏流式作答（开启“三阶定盘”将自动完成盲写→互审→定盘）…',
    'Ask anything — press Enter to stream across panes (enable 3-Phase Converge for auto cross-exam & verdict)…'
  ]);

  const autoGrow = () => {
    inputEl.style.height = 'auto';
    inputEl.style.height = Math.min(180, Math.max(44, inputEl.scrollHeight)) + 'px';
  };
  inputEl.addEventListener('input', autoGrow);

  const convergeBtn = el('button', 'chip-toggle', icon('zap'), el('span', '', ['三阶定盘', '3-Phase Converge']));
  convergeBtn.type = 'button';
  localize(convergeBtn, 'title', ['自动连续执行：①独立盲写 → ②交叉挑刺 → ③主席归零定盘', 'Auto-run: ① Blind Drafts → ② Cross-Exam → ③ Converged Verdict']);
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
        if (selected) {
          attachedFiles = attachedFiles.filter(x => x !== rel);
        } else if (attachedFiles.length < 4) {
          attachedFiles = [...attachedFiles, rel];
        } else {
          notify(['单次最多附加 4 个源码文件', 'Up to 4 files per turn'], true);
        }
        renderAttachedChips();
        renderFileChoices();
      };
      return row;
    }));
  }
  fileFilter.oninput = renderFileChoices;

  const fileBtn = el('button', 'chip-toggle', icon('file'), el('span', '', ['+ @文件', '+ @File']));
  fileBtn.type = 'button';
  fileBtn.onclick = async e => {
    e.stopPropagation();
    if (!filePopover.hidden) {
      filePopover.hidden = true;
      return;
    }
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
  redactBtn.onclick = () => { redactOn = !redactOn; redactBtn.classList.toggle('is-on', redactOn); };

  const diffBtn = el('button', 'chip-toggle', icon('git'), el('span', '', ['附带 Git Diff', 'Attach Diff']));
  diffBtn.type = 'button';
  diffBtn.onclick = () => { attachDiff = !attachDiff; diffBtn.classList.toggle('is-on', attachDiff); };

  const demoChip = el('button', 'chip-toggle', icon('play'), el('span', '', ['3 阶定盘演示', '3-Phase Demo']));
  demoChip.type = 'button';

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
        el('div', 'composer-chips', convergeBtn, fileBtn, diffBtn, permBtn, redactBtn, demoChip, shieldNotice),
        sendBtn)));

  rootEl.replaceChildren(stage, composerBar);
  applyMode('trio');

  // --- Streaming helpers ---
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
    const cls = 'msg-assistant' + (variant ? ' ' + variant : '');
    const block = el('article', cls,
      el('div', 'msg-meta', el('span', 'msg-label', label || role)),
      reasonWrap,
      mdBody);
    box.append(block);
    box.scrollTop = box.scrollHeight;
    return { block, reasonWrap, reasonBody, mdBody, raw: '', reasoning: '' };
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
      appendUserBubble(st.role, promptText, filesToSend);
      startSeatBlock(st.role, m?.label || st.route);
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
        phase: info => {
          if (pipeline === 'converge' || info.step > 1) setPhaseStep(info.step);
        },
        seat_start: ev => {
          if (ev.phase === 'cross_exam') {
            startSeatBlock(ev.role, t('第二阶 · 交叉挑刺复核', 'Phase 2 · Cross-Examination'), 'is-critique');
          } else if (ev.phase === 'verdict') {
            startSeatBlock('lead', t('第三阶 · 多席归零一致决议', 'Phase 3 · Converged Verdict'), 'is-synthesis');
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
          const sc = paneUI[ev.role].stream;
          sc.scrollTop = sc.scrollHeight;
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
        done: async info => {
          lastRunId = info.run_id || lastRunId;
          currentThreadId = info.thread_id || currentThreadId;
          if (seats.length > 1 && pipeline !== 'converge') {
            btnCross.hidden = false;
            btnSynth.hidden = false;
          }
          btnSeal.hidden = false;
          btnExport.hidden = false;
          if (pipeline === 'converge') setPhaseStep(4); // all 3 marked done!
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

  // Trigger Phase 2 Cross-Exam + Phase 3 Verdict on an existing Round-1 turn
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
        phase: info => setPhaseStep(info.step),
        seat_start: ev => {
          if (ev.phase === 'cross_exam') {
            blocks[ev.role] = createAssistantBlock(ev.role, t('第二阶 · 交叉挑刺复核', 'Phase 2 · Cross-Examination'), 'is-critique');
          } else if (ev.phase === 'verdict') {
            blocks.lead = createAssistantBlock('lead', t('第三阶 · 多席归零一致决议', 'Phase 3 · Converged Verdict'), 'is-synthesis');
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
        done: async () => {
          setPhaseStep(4);
          await refreshCurrentThreadSnapshot();
          ctx.refreshThreads(currentThreadId);
          notify(['已完成多向交叉挑刺与主席归零定盘', 'Cross-examination and converged verdict complete']);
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
        lines.push(`### [Round 2 Cross-Exam] ${c.role.toUpperCase()} — ${c.label || c.route}`, ``);
        lines.push(c.output || c.error || '_(no output)_', ``);
      }
      if (turn.synthesis) {
        lines.push(`### Converged Consensus Verdict (多席归零一致决议)`, ``, turn.synthesis, ``);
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
  inputEl.addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      startStream();
    }
  });

  function newThread() {
    if (streaming) abortCtrl?.abort();
    currentThreadId = '';
    currentThreadObj = null;
    lastRunId = '';
    lastSealPackId = '';
    attachedFiles = [];
    renderAttachedChips();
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
      for (const s of turn.seats || []) {
        if (!paneUI[s.role]) continue;
        appendUserBubble(s.role, turn.prompt, turn.files || []);
        const blk = createAssistantBlock(s.role, s.label || s.route);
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
        const cb = createAssistantBlock(c.role, t('第二阶 · 交叉挑刺复核', 'Phase 2 · Cross-Examination'), 'is-critique');
        cb.mdBody.classList.remove('is-streaming');
        renderMarkdown(cb.mdBody, c.output || '');
        if (c.error) cb.mdBody.append(el('div', 'pane-error', c.error));
        paneUI[c.role].lastText = c.output || paneUI[c.role].lastText;
      }
      if (turn.synthesis) {
        const sb = createAssistantBlock('lead', t('第三阶 · 多席归零一致决议', 'Phase 3 · Converged Verdict'), 'is-synthesis');
        sb.mdBody.classList.remove('is-streaming');
        renderMarkdown(sb.mdBody, turn.synthesis);
        paneUI.lead.lastText = turn.synthesis;
      }
      updateLamp(turn.grade);
    }
    btnCross.hidden = mode === 'solo' || !lastRunId || lastHadSynth;
    btnSynth.hidden = mode === 'solo' || !lastRunId || lastHadSynth;
    btnSeal.hidden = !lastRunId;
    btnExport.hidden = !lastRunId;
    if (lastHadSynth) setPhaseStep(4);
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
    seatConfig.lead = { route, model: m.active_model || '' };
    paneUI.lead.syncControls();
    updateLamp();
    if (!m.ready) ctx.drawer.open('models', m.name);
  }

  return { newThread, loadThread, refreshModels, applyMode, runDemo, runCrossExam, runSynthesis, runSeal, exportMarkdown, setLeadRoute };
}
