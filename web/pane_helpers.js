import { api, el, icon, localize, notify, t } from './api.js';
import { roleFitBadge } from './lineup.js';
import { reviewOutcome, reviewSynthesisLabel } from './pane_metrics.js';
import { resetSeatStatus } from './seat_status.js';
import { renderMarkdown } from './markdown_preview.js';
import { renderReasonTrace } from './markdown.js';

const HISTORY_KEY = 'tongtou.cmd_history.v1';
const FONT_KEY = 'tongtou.pane_fonts.v1';
const SECRET_RE = /\b(?:sk-[a-z0-9_-]{8,}|xai-[a-z0-9_-]{8,}|AIza[a-z0-9_-]{8,}|(?:ghp|gho|ghu|ghs|ghr)_[a-z0-9_]{8,}|Bearer\s+\S+|TONGTOU_PEER_CAP=\S+)\b/gi;

export function loadCmdHistory() {
  try {
    const arr = JSON.parse(localStorage.getItem(HISTORY_KEY) || '[]');
    return Array.isArray(arr) ? arr.filter(x => typeof x === 'string' && x.trim()).slice(-100) : [];
  } catch {
    return [];
  }
}

export function saveCmdHistory(list) {
  try { localStorage.setItem(HISTORY_KEY, JSON.stringify(list.slice(-100))); } catch {}
}

export function pushHistoryEntry(state, promptText) {
  const clean = (promptText || '').trim().replace(SECRET_RE, '[REDACTED]');
  if (!clean) return;
  if (state.cmdHistory[state.cmdHistory.length - 1] !== clean) {
    state.cmdHistory.push(clean);
    if (state.cmdHistory.length > 100) state.cmdHistory = state.cmdHistory.slice(-100);
    saveCmdHistory(state.cmdHistory);
  }
}

export function loadPaneFonts() {
  try {
    const obj = JSON.parse(localStorage.getItem(FONT_KEY) || '{}');
    return obj && typeof obj === 'object' ? obj : {};
  } catch {
    return {};
  }
}

export function savePaneFonts(map) {
  try { localStorage.setItem(FONT_KEY, JSON.stringify(map)); } catch {}
}

export function defaultVariantFor(modelObj) {
  const vs = modelObj?.variants || [];
  const def = vs.find(v => v.default) || vs[0];
  return {
    model: def?.id || modelObj?.active_model || 'default',
    effort: def?.default_effort || modelObj?.default_effort || ''
  };
}

// A local scan can miss credentials kept in an OS keychain. Keep health
// separate from permission to try an installed CLI.
export function modelHealth(m) {
  if (m?.discovery_state && m.eligible === false) return m.discovery_state;
  if (m?.group === 'local') return m.health_state || 'local_preset';
  if (m?.group === 'cli' && m.installed === false) return 'missing';
  if (['ready', 'needs_auth', 'api_env_present', 'missing'].includes(m?.health_state)) return m.health_state;
  if (m?.ready) return 'ready';
  return !m || (m.group === 'cli' && !m.installed) ? 'missing' : 'needs_auth';
}

// A rescan or key update can return a snapshot taken before a live reply.
// Keep newer CLI evidence without rolling back unrelated catalog fields.
export function mergeModelHealth(current, incoming) {
  const byRoute = new Map(current.map(m => [m.route, m]));
  return incoming.map(m => {
    const old = byRoute.get(m.route);
    if (m.group !== 'cli' || old?.group !== 'cli' || old.installation_id !== m.installation_id || m.eligible === false ||
        !(old.health_generation > (m.health_generation ?? 0))) return m;
    const { health_generation, health_state, health_hint, ready, installed, key_configured, key_source } = old;
    return { ...m, health_generation, health_state, health_hint, ready, installed, key_configured, key_source };
  });
}

// Only the server's successful live CLI completion carries this generation.
// Never derive readiness from a delta, reasoning trace or replayed history.
export function applyLiveReply(ctx, ev, answer) {
  const gen = ev.health_generation;
  if (ev.status !== 'done' || !answer?.trim() || !Number.isSafeInteger(gen) || gen <= 0) return;
  const seat = ctx.models.find(m => m.route === ev.route && m.group === 'cli');
  if (!seat || seat.eligible === false || (seat.installation_id || "") !== (ev.installation_id || "") || gen <= (seat.health_generation ?? 0)) return;
  const ready = { ...seat, installed: true, ready: true, key_configured: true, key_source: 'cli',
    health_state: 'ready', health_hint: 'ready', health_generation: gen };
  ctx.updateModels(ctx.models.map(m => m === seat ? ready : m));
}

export function canSubmitModel(m) {
  if (!m) return false;
  if (m.route === 'local:ollama') return true;
  if (m.group === 'cli' && m.eligible === false) return false;
  if (m.group !== 'cli') return Boolean(m.ready);
  return modelHealth(m) !== 'missing' && Boolean(m.installed || m.ready);
}

const diagnosticLabels = {
  approval_required: ['已发现 · 待本机核准', 'Found · Approve locally'],
  ambiguous: ['来源冲突 · 请核对候选', 'Multiple sources · Check candidate'],
  changed: ['安装已变更 · 需重新核准', 'Installation changed · Approve again'],
  incompatible: ['不兼容的启动文件', 'Unsupported launcher'],
  source_unknown: ['发现 grok，来源未核实', 'Found grok · Source unverified'],
  other_grok_package: ['检测到其他同名 npm 包装器，非官方 Grok Build', 'Another npm wrapper named grok · Not Grok Build'],
  node_missing: ['缺少有效 Node.js', 'Valid Node.js runtime required'],
  node_proxy: ['请选择真实 Node.js 运行时', 'Select a real Node.js runtime'],
  inaccessible: ['无法读取或路径已重定向', 'Unreadable or redirected path'],
  state_error: ['请检查本机核准目录权限', 'Check local approval permissions'],
  incomplete: ['检测未完成 · 请重试', 'Scan incomplete · Retry'],
  local_preset: ['本地预设 · 未检测到模型目录', 'Local preset · No model folder found'],
  local_metadata: ['发现模型目录 · 服务未核实', 'Model folder found · Service unverified']
};

export function modelBadge(m) {
  const state = modelHealth(m);
  if (diagnosticLabels[state]) return { state, mark: '▲', text: diagnosticLabels[state] };
  if (state === 'ready') return { state, mark: '●', text: ['已就绪', 'Ready'] };
  if (state === 'api_env_present') return { state, mark: '▲', text: ['已安装 · API 环境变量（登录未核）', 'Installed · API env present, CLI login unverified'] };
  if (state === 'missing') return { state, mark: '○', text: ['未安装', 'Not installed'] };
  const text = m.group === 'cli' ? ['已安装 · 登录未核实', 'Installed · Login unverified']
    : m.route === 'local:ollama' ? ['待验证', 'Unverified'] : ['需配置密钥', 'Key needed'];
  return { state, mark: '▲', text };
}

export function pickDefaults(models) {
  const routes = { lead: 'cli:agy', deputy_a: 'cli:grok', deputy_b: 'cli:codex', blade: 'cli:agy-claude' };
  return Object.fromEntries(Object.entries(routes).map(([role, route]) =>
    [role, {route, ...defaultVariantFor(models.find(m => m.route === route))}]));
}

function isUnverifiedRelay(m) {
  return m?.provider_trust === 'unverified_relay' || m?.route?.startsWith('custom:') || m?.provider?.startsWith('custom:');
}

export const VENDOR_CATALOG_VERSION = '2026.12.v1';

const ROUTE_VENDOR_FAMILY = {
  'cli:agy-claude': 'anthropic',
  'cli:claude': 'anthropic',
  'api:anthropic': 'anthropic',
  'sub:claude': 'anthropic',
  'cli:gemini': 'google',
  'api:gemini': 'google',
  'cli:codex': 'openai',
  'api:openai': 'openai',
  'cli:grok': 'xai',
  'api:grok': 'xai',
  'api:deepseek': 'deepseek',
  'cli:qwen': 'qwen',
  'api:qwen': 'qwen',
  'sub:qwen-coding': 'qwen',
  'cli:kimi': 'kimi',
  'api:kimi': 'kimi',
  'sub:kimi-coding': 'kimi',
  'api:glm': 'glm',
  'sub:glm-coding': 'glm',
  'api:minimax': 'minimax',
  'sub:minimax-coding': 'minimax',
  'api:doubao': 'doubao',
  'sub:doubao-coding': 'doubao'
};

function normalizeModelSlug(model = '') {
  const mdl = String(model || '').trim().toLowerCase();
  return mdl === 'default' ? '' : mdl;
}

function modelFamilySlug(model = '') {
  const mdl = normalizeModelSlug(model);
  if (!mdl) return { family: '', ambiguous: false };
  if (mdl === 'offline' || mdl === 'simulated') return { family: 'simulated', ambiguous: false };
  const matched = [];
  const add = fam => { if (fam && !matched.includes(fam)) matched.push(fam); };
  if (mdl.includes('claude') || mdl.includes('sonnet') || mdl.includes('opus') || mdl.includes('haiku')) add('anthropic');
  if (mdl.includes('gemini') || mdl === 'orchestrator') add('google');
  if (mdl.includes('grok')) add('xai');
  const tail = mdl.includes('/') ? mdl.slice(mdl.lastIndexOf('/') + 1) : mdl;
  if (mdl.includes('gpt') || mdl.includes('codex') || /^o[134]([-.]|$)/.test(tail)) add('openai');
  if (mdl.includes('deepseek')) add('deepseek');
  if (mdl.includes('qwen')) add('qwen');
  if (mdl.includes('kimi') || mdl.includes('moonshot')) add('kimi');
  if (mdl.includes('glm')) add('glm');
  if (mdl.includes('minimax')) add('minimax');
  if (mdl.includes('doubao')) add('doubao');
  if (matched.length > 1) return { family: '', ambiguous: true };
  if (matched.length === 1) return { family: matched[0], ambiguous: false };
  return { family: '', ambiguous: false };
}

export function resolveClientVendorFamilies(m, selectedModel = '') {
  const route = String(m?.route || '').trim().toLowerCase();
  if (isUnverifiedRelay(m)) return { status: 'unverified_relay', families: [] };
  if (route === 'sim:offline' || (!route && m?.provider === 'simulated')) return { status: 'simulated', families: ['simulated'] };
  const rawSel = normalizeModelSlug(selectedModel);
  const mdl = rawSel || normalizeModelSlug(m?.active_model) || normalizeModelSlug(m?.default_model);
  const { family: mdlFam, ambiguous } = modelFamilySlug(mdl);
  if (ambiguous) return { status: 'ambiguous', families: [] };
  if (route === 'cli:agy') {
    if (!mdl) return { status: 'resolved', families: ['google'] };
    if (mdlFam === 'google' || mdlFam === 'anthropic') return { status: 'resolved', families: [mdlFam] };
    return { status: 'ambiguous', families: [] };
  }
  if (route === 'local:ollama') {
    return (mdlFam && mdlFam !== 'simulated') ? { status: 'resolved', families: [mdlFam] } : { status: 'unknown', families: [] };
  }
  const routeFam = ROUTE_VENDOR_FAMILY[route] || '';
  if (!routeFam) return { status: 'unknown', families: [] };
  if (route.startsWith('sub:')) {
    if (!mdl) return { status: 'resolved', families: [routeFam] };
    if (!mdlFam || mdlFam === 'simulated') return { status: 'ambiguous', families: [] };
    if (mdlFam !== routeFam) return { status: 'resolved', families: [routeFam, mdlFam].sort() };
    return { status: 'resolved', families: [routeFam] };
  }
  if (mdl && mdlFam && mdlFam !== routeFam) return { status: 'ambiguous', families: [] };
  return { status: 'resolved', families: [routeFam] };
}

export function evaluateClientHeterogeneity(activeSeats, models) {
  const byRoute = Object.fromEntries((models || []).map(m => [m.route, m]));
  if (!activeSeats || activeSeats.length <= 1) {
    return { allowed: true, grade: 'solo', conflicts: [], conflictingRoles: new Set(), reasonZH: '', reasonEN: '' };
  }
  const resolved = activeSeats.map(s => {
    const m = byRoute[s.route] || { route: s.route, provider: s.provider || '' };
    const r = resolveClientVendorFamilies(m, s.model || '');
    return { role: s.role, route: s.route, model: s.model || '', provider: (m.provider || '').toLowerCase(), ...r };
  });
  const simCount = resolved.filter(r => r.status === 'simulated').length;
  if (simCount === resolved.length) {
    return { allowed: true, grade: 'simulated', conflicts: [], conflictingRoles: new Set(), reasonZH: '', reasonEN: '' };
  }
  if (simCount > 0) {
    const conflictingRoles = new Set(resolved.map(r => r.role));
    return {
      allowed: false, grade: 'mixed_demo', conflicts: [{ kind: 'mixed_simulated' }], conflictingRoles,
      reasonZH: '离线演示席位与真实席位混编，禁止确认',
      reasonEN: 'Cannot mix offline demo seats with live provider seats'
    };
  }
  const conflicts = [];
  const conflictingRoles = new Set();
  for (const r of resolved) {
    if (r.status !== 'resolved' || !r.families.length) {
      conflicts.push({ seatA: r.role, routeA: r.route, kind: r.status });
      conflictingRoles.add(r.role);
    }
  }
  for (let i = 0; i < resolved.length; i++) {
    for (let j = i + 1; j < resolved.length; j++) {
      const a = resolved[i];
      const b = resolved[j];
      const shared = a.families.find(f => b.families.includes(f));
      if (shared) {
        conflicts.push({ seatA: a.role, seatB: b.role, routeA: a.route, routeB: b.route, family: shared, kind: 'same_vendor_family' });
        conflictingRoles.add(a.role);
        conflictingRoles.add(b.role);
      } else if (a.status === 'unverified_relay' && b.status === 'unverified_relay' && a.provider && a.provider === b.provider) {
        conflicts.push({ seatA: a.role, seatB: b.role, routeA: a.route, routeB: b.route, family: a.provider, kind: 'same_vendor_family' });
        conflictingRoles.add(a.role);
        conflictingRoles.add(b.role);
      }
    }
  }
  if (conflicts.length) {
    const same = conflicts.find(c => c.kind === 'same_vendor_family');
    if (same) {
      return {
        allowed: false, grade: 'same_vendor_warning', conflicts, conflictingRoles,
        reasonZH: `同源厂商冲突（${same.seatA} 与 ${same.seatB} 同属 ${same.family}），请更换不同厂商后再确认`,
        reasonEN: `Same vendor family (${same.family}) across ${same.seatA} & ${same.seatB}; switch to distinct vendors`
      };
    }
    const first = conflicts[0];
    return {
      allowed: false, grade: 'assisted_review', conflicts, conflictingRoles,
      reasonZH: `席位 ${first.seatA}（${first.routeA}）厂商未知、存在歧义或为未核验中转，禁止确认`,
      reasonEN: `Seat ${first.seatA} (${first.routeA}) has unknown, ambiguous, or unverified vendor provenance`
    };
  }
  return { allowed: true, grade: 'cross_vendor_independent', conflicts: [], conflictingRoles, reasonZH: '', reasonEN: '' };
}

export function effectiveClientProvider(m, selectedModel = '') {
  if (isUnverifiedRelay(m)) return m.provider || 'unknown';
  const res = resolveClientVendorFamilies(m, selectedModel);
  if (res.status === 'resolved' && res.families.length) return res.families[0];
  const r = (m?.route || '').toLowerCase();
  if (r === 'cli:agy-claude' || r === 'cli:claude' || r === 'api:anthropic' || r === 'sub:claude') {
    return 'anthropic';
  }
  const mdl = (selectedModel || '').trim().toLowerCase();
  if (mdl.startsWith('claude') || mdl.startsWith('sonnet-') || mdl.startsWith('opus-') || mdl.startsWith('haiku-') || mdl === 'sonnet' || mdl === 'opus' || mdl === 'haiku') {
    return 'anthropic';
  }
  return m?.provider || 'unknown';
}

export function effectiveClientVendor(m, selectedModel = '') {
  if (isUnverifiedRelay(m)) return m.vendor || m.provider || '';
  const r = (m?.route || '').toLowerCase();
  const mdl = (selectedModel || '').trim().toLowerCase();
  if (r === 'cli:agy-claude' || (r === 'cli:agy' && (mdl.startsWith('claude') || mdl.startsWith('sonnet') || mdl.startsWith('opus') || mdl.startsWith('haiku')))) {
    return 'Anthropic · AGY';
  }
  if (r === 'cli:claude') return 'Anthropic · CLI';
  return m?.vendor || '';
}

export function gradeMeta(grade, activeSeats, models) {
  const het = evaluateClientHeterogeneity(activeSeats, models);
  const byRoute = Object.fromEntries(models.map(m => [m.route, m]));
  if (activeSeats.length > 1 && !het.allowed) {
    return {
      cls: 'is-error',
      text: het.grade === 'same_vendor_warning'
        ? ['同源冲突 · 禁确认', 'Same Vendor · Blocked']
        : ['厂商未证 · 禁确认', 'Unverified · Blocked'],
      tip: [het.reasonZH, het.reasonEN]
    };
  }
  // Always reflect the active multi-seat lineup rather than clamping a 3-pane
  // view to "Solo Focus" after a single-pane side message or relay downgrade.
  if (activeSeats.length > 1 && (!grade || grade === 'solo' || grade === 'cross_vendor_independent')) {
    grade = het.grade;
  }
  const vendors = [...new Set(activeSeats.map(s => effectiveClientVendor(byRoute[s.route], s.model)).filter(Boolean))];
  if (grade === 'solo' || activeSeats.length <= 1) {
    return { cls: 'is-solo', text: ['单屏专注', 'Solo Focus'] };
  }
  if (grade === 'simulated' || grade === 'mixed_demo') {
    return { cls: 'is-demo', text: ['离线演示', 'Offline Demo'] };
  }
  if (grade === 'cross_vendor_independent') {
    const tip = vendors.length ? `当前阵容采用不同厂商 · ${vendors.join(' / ')}` : '当前阵容采用不同厂商';
    const tipEN = vendors.length ? `Lineup uses distinct vendors · ${vendors.join(' / ')}` : 'Lineup uses distinct vendors';
    if (activeSeats.length === 2) {
      return {
        cls: 'is-good',
        text: ['2 厂 · 1 审席', '2 Vendors · 1-Rev'],
        tip: [tip + '（双席 1+1：1 名独立审席复核）', tipEN + ' (Dual 1+1: single independent reviewer)']
      };
    }
    return { cls: 'is-good', text: [`${activeSeats.length} 厂独立`, `${activeSeats.length} Vendors`], tip: [tip, tipEN] };
  }
  if (grade === 'same_vendor_warning') {
    return { cls: 'is-warn', text: ['同厂告警', 'Same Vendor'], tip: ['同厂复核 · 建议切换不同厂商防自审', 'Same Vendor · Mix providers to avoid self-review'] };
  }
  return { cls: 'is-warn', text: ['多席辅助', 'Assisted Multi-Seat'],
    tip: ['未确认各席来自独立厂商', 'Independent providers have not been verified'] };
}

export function computeClientGrade(activeSeats, models) {
  return evaluateClientHeterogeneity(activeSeats, models).grade;
}

function lineupGrade(activeSeats, byRoute) {
  if (activeSeats.length <= 1) return 'solo';
  const sources = activeSeats.map(s => byRoute[s.route] || s);
  const provs = sources.map((m, i) => effectiveClientProvider(m, activeSeats[i].model));
  if (provs.every(p => p === 'simulated')) return 'simulated';
  if (provs.includes('simulated')) return 'mixed_demo';
  if (new Set(provs).size < provs.length) return 'same_vendor_warning';
  if (sources.some(isUnverifiedRelay) || provs.includes('unknown')) return 'assisted_review';
  return 'cross_vendor_independent';
}

export function isClearCommandText(rawText) {
  const trimmed = (rawText || '').trim();
  const lower = trimmed.toLowerCase();
  return lower === 'clear' || lower === '/clear' || lower === '/cls' || trimmed === '清屏';
}

export function populateSelect(models, selectEl, currentRoute, role = '') {
  selectEl.replaceChildren();
  const groups = [
    ['cli', ['⚡ 本机官方 CLI（8 项直连通道 · 免配 Key 复用订阅）', '⚡ Official Local CLIs (8 Direct Channels · Zero API Key)']],
    ['subscription', ['💎 国内官方包月编程订阅（5 家 Coding / M Plan）', '💎 Official Monthly Coding Subscriptions (5 Plans)']],
    ['api', ['🌐 国内外按量付费 API（9 家标准按量接口）', '🌐 Pay-As-You-Go APIs (9 Standard APIs)']],
    ['local', ['💻 本地零 Key 推理（Ollama · 共 10 项标准预设）', '💻 Local Zero-Key (Ollama · 10 Presets Total)']],
    ['simulated', ['✨ 离线快速演示', '✨ Offline Demo']]
  ];
  for (const [gKey, gLabel] of groups) {
    const items = models.filter(m => m.group === gKey);
    if (!items.length) continue;
    const og = document.createElement('optgroup');
    localize(og, 'label', gLabel);
    for (const m of items) {
      const opt = document.createElement('option');
      opt.value = m.route;
      const { state, mark } = modelBadge(m);
      const fit = roleFitBadge(m, role);
      const chanVendor = effectiveClientVendor(m, m.active_model || m.default_model);
      const chanTag = (m.route === 'cli:agy-claude' || m.route === 'cli:claude') && chanVendor
        ? ` [${chanVendor}]`
        : '';
      let note = '';
      if (state === 'missing') note = t(' (未安装)', ' (install)');
      if (state === 'needs_auth' || state === 'api_env_present') {
        if (m.group === 'cli') note = t(' (已安装 · 登录未核实)', ' (installed, login unverified)');
        else if (state === 'api_env_present') note = t(' (已安装 · 登录未核实)', ' (installed, login unverified)');
        else if (m.group === 'local') note = t(' (待验证)', ' (verify)');
        else note = m.group === 'subscription' ? t(' (填包月订阅Key)', ' (sub key)') : t(' (填按量Key)', ' (API key)');
      }
      opt.textContent = `${mark} ${m.label}${chanTag}${fit}${note}`;
      opt.title = `${m.route} · provider=${effectiveClientProvider(m, m.active_model || m.default_model)} · channel=${chanVendor || m.group} · model=${m.active_model || m.default_model || 'default'}`;
      if (m.route === currentRoute) opt.selected = true;
      og.append(opt);
    }
    selectEl.append(og);
  }
  if (currentRoute && !models.some(m => m.route === currentRoute)) {
    selectEl.append(Object.assign(el('option', '', currentRoute), {value: currentRoute, selected: true, disabled: true}));
  }
  selectEl.title = selectEl.selectedOptions[0]?.title || selectEl.selectedOptions[0]?.textContent || '';
}

export function populateVariantsAndEfforts(models, modelEl, effortEl, route, curModel, curEffort) {
  modelEl.replaceChildren();
  modelEl.title = '';
  effortEl.replaceChildren();
  const m = models.find(x => x.route === route);
  const variants = m?.variants || [];
  if (!variants.length || route === 'sim:offline') {
    modelEl.hidden = true;
    effortEl.hidden = true;
    if (!m) return {model: curModel, effort: curEffort};
    return { model: route === 'sim:offline' ? 'offline' : m?.active_model || m?.default_model || '', effort: '' };
  }
  modelEl.hidden = false;
  const activeVar = variants.find(v => v.id === curModel) || variants.find(v => v.default) || variants[0];
  for (const v of variants) {
    const opt = document.createElement('option');
    opt.value = v.id;
    const defTag = v.default ? t(' (默认)', ' (Default)') : '';
    opt.textContent = `${v.label}${defTag}`;
    if (v.id === activeVar.id) opt.selected = true;
    modelEl.append(opt);
  }
  modelEl.title = activeVar.label || activeVar.id;
  const efforts = activeVar.efforts || [];
  if (!efforts.length) {
    effortEl.hidden = true;
    return { model: activeVar.id, effort: '' };
  }
  effortEl.hidden = false;
  const activeEff = efforts.find(e => e.id === curEffort) || efforts.find(e => e.default) || efforts[0];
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

export function createFilePickerController({ ctx, rootEl, state }) {
  const filePopover = el('div', 'file-popover is-pane-anchored');
  filePopover.hidden = true;
  const fileFilter = el('input', 'input-sm');
  localize(fileFilter, 'placeholder', ['搜索当前项目源码文件…', 'Filter workspace files…']);
  const fileListBox = el('div', 'file-popover-list');
  filePopover.append(fileFilter, fileListBox);

  let activeFilePickerRole = 'lead';
  let cachedWorkspaceFiles = [];
  let pickerReqSeq = 0;

  function renderPaneAttachChips(role) {
    const ui = state.paneUI[role];
    if (!ui?.attachRow) return;
    const list = state.paneAttachments[role] || [];
    ui.fileBtn.classList.toggle('is-on', list.length > 0);
    if (!list.length) {
      ui.attachRow.hidden = true;
      ui.attachRow.replaceChildren();
      return;
    }
    ui.attachRow.hidden = false;
    ui.attachRow.replaceChildren(...list.map(rel => {
      const rm = el('button', 'attach-rm', '×');
      rm.type = 'button';
      rm.onclick = () => {
        state.paneAttachments[role] = state.paneAttachments[role].filter(f => f !== rel);
        renderPaneAttachChips(role);
        if (!filePopover.hidden && activeFilePickerRole === role) renderFileChoices();
      };
      return el('span', 'attach-chip', icon('file'), el('code', '', rel), rm);
    }));
  }

  function renderFileChoices() {
    const role = activeFilePickerRole;
    const list = state.paneAttachments[role] || [];
    const q = fileFilter.value.trim().toLowerCase();
    const filtered = cachedWorkspaceFiles.filter(f => !q || f.toLowerCase().includes(q)).slice(0, 40);
    if (!filtered.length) {
      fileListBox.replaceChildren(el('div', 'muted xs pad-xs', ['无匹配文件（请先绑定项目目录）', 'No matching files']));
      return;
    }
    fileListBox.replaceChildren(...filtered.map(rel => {
      const selected = list.includes(rel);
      const row = el('button', 'file-choice' + (selected ? ' is-selected' : ''),
        icon(selected ? 'check' : 'file'),
        el('span', 'mono-xs', rel));
      row.type = 'button';
      row.onclick = () => {
        const cur = state.paneAttachments[role] || [];
        if (selected) state.paneAttachments[role] = cur.filter(x => x !== rel);
        else if (cur.length < 4) state.paneAttachments[role] = [...cur, rel];
        else notify(['单次最多附加 4 个源码文件', 'Up to 4 files per turn'], true);
        renderPaneAttachChips(role);
        renderFileChoices();
      };
      return row;
    }));
  }
  fileFilter.oninput = renderFileChoices;

  function closePopover() {
    pickerReqSeq++;
    filePopover.hidden = true;
  }

  function clearAllPaneAttachments() {
    closePopover();
    for (const r of Object.keys(state.paneAttachments)) {
      state.paneAttachments[r] = [];
      renderPaneAttachChips(r);
    }
  }

  async function togglePaneFilePicker(role, anchorBtn, ev) {
    ev.stopPropagation();
    if (!filePopover.hidden && activeFilePickerRole === role) {
      closePopover();
      return;
    }
    const reqId = ++pickerReqSeq;
    const gen = state.threadGeneration;
    const wsPath = ctx.workspace?.path_id || '';
    const fq = wsPath ? '?worktree=' + encodeURIComponent(wsPath) : '';
    const res = await api('/workspace/files' + fq).catch(() => ({ files: [] }));
    if (reqId !== pickerReqSeq || gen !== state.threadGeneration || (ctx.workspace?.path_id || '') !== wsPath) {
      return;
    }
    activeFilePickerRole = role;
    cachedWorkspaceFiles = res.files || [];
    fileFilter.value = '';
    renderFileChoices();
    const rect = anchorBtn.getBoundingClientRect();
    const rootRect = rootEl.getBoundingClientRect();
    filePopover.style.right = Math.max(10, Math.round(rootRect.right - rect.right)) + 'px';
    filePopover.style.bottom = Math.max(44, Math.round(rootRect.bottom - rect.top + 8)) + 'px';
    filePopover.style.left = 'auto';
    filePopover.hidden = false;
    setTimeout(() => fileFilter.focus(), 10);
  }

  document.addEventListener('click', e => {
    const tgt = /** @type {Element | null} */ (e.target instanceof Element ? e.target : null);
    if (!filePopover.hidden && (!tgt || (!filePopover.contains(tgt) && !tgt.closest('.pane-file-btn')))) {
      closePopover();
    }
  });

  return { filePopover, togglePaneFilePicker, renderPaneAttachChips, clearAllPaneAttachments, closePopover };
}

export function buildMarkdownReport(threadObj, mode, sealedPacksByRun) {
  const lines = [
    `# ${threadObj.title || 'Tongtou Matrix Session'}`,
    ``,
    `- **Generated by**: Tongtou Matrix (${mode.toUpperCase()})`,
    ``
  ];
  for (const [idx, turn] of (threadObj.turns || []).entries()) {
    const runSealId = sealedPacksByRun.get(turn.run_id) || turn.pack_id || '';
    lines.push(`## Turn ${idx + 1}: ${turn.prompt}`, ``);
    if (runSealId) lines.push(`- **Local Ed25519 Seal ID**: \`${runSealId}\``, ``);
    if (turn.truncated) lines.push(`> _Note: Local state preview truncated to fit storage budget._`, ``);
    for (const s of turn.seats || []) {
      lines.push(`### ${s.role.toUpperCase()} — ${s.label || s.route} (\`${s.model || 'default'}\`, ${((s.elapsed_ms || 0) / 1000).toFixed(1)}s)`, ``);
      if (s.prompt) lines.push(`> ${s.prompt}`, ``);
      lines.push(s.output || s.error || '_(no output)_', ``);
    }
    for (const c of turn.critiques || []) {
      lines.push(`### [Multi-Seat Critique] ${c.role.toUpperCase()} — ${c.label || c.route}`, ``);
      lines.push(c.output || c.error || '_(no output)_', ``);
    }
    const outcome = reviewOutcome(turn.votes || [], turn);
    if (turn.synthesis) {
      const shaTag = turn.synthesis_sha256_16
        ? (turn.truncated
            ? ` (Original Full-Text Caliber-A sha256_16: \`${turn.synthesis_sha256_16}\`; local storage preview truncated)`
            : ` (Caliber-A sha256_16: \`${turn.synthesis_sha256_16}\`)`)
        : '';
      const heading = outcome.full ? 'Converged Consensus Verdict' : `Synthesis Draft (${outcome.label[1]})`;
      lines.push(`### ${heading}${shaTag}`, ``, turn.synthesis, ``);
    }
    if (turn.pipeline === 'converge' || turn.votes?.length) {
      lines.push(`### Sign-Off Votes (${outcome.label[1]})`, ``);
      for (const v of turn.votes || []) {
        lines.push(`- **${v.role}** (${v.label}): \`${v.verdict}\` · \`blockers=${v.blockers}\` · \`sha256_16=${v.sha256_16}\` — ${v.note || ''}`);
      }
      lines.push(``);
    }
  }
  return lines.join('\n');
}

export function downloadMarkdownReport(state, notify) {
  if (!state.currentThreadObj || !state.currentThreadObj.turns?.length) {
    return notify(['暂无可导出的对话内容', 'No thread turns to export'], true);
  }
  const mdText = buildMarkdownReport(state.currentThreadObj, state.mode, state.sealedPacksByRun);
  const blob = new Blob([mdText], { type: 'text/markdown;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  const a = Object.assign(document.createElement('a'), {
    href: url,
    download: `tongtou-report-${state.currentThreadId || 'session'}.md`
  });
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
  notify(['已导出 Markdown 评审报告', 'Exported Markdown report']);
}

export function replayThreadTurns(thread, state, hooks) {
  const { appendUserBubble, createAssistantBlock, renderVoteStrip, appendContextResetDivider, SEAT_SPECS } = hooks;
  const turns = thread.turns || [];
  const cutMap = thread.cleared_turn_idx || {};
  const markersMap = thread.reset_markers || {};
  const markerSets = {};
  for (const spec of SEAT_SPECS) {
    const arr = Array.isArray(markersMap[spec.role]) && markersMap[spec.role].length
      ? markersMap[spec.role]
      : (cutMap[spec.role] > 0 ? [cutMap[spec.role]] : []);
    markerSets[spec.role] = new Set(arr);
  }
  for (let idx = 0; idx < turns.length; idx++) {
    const turn = turns[idx];
    const turnNum = idx + 1;
    state.lastRunId = turn.run_id;
    if (turn.pack_id && turn.run_id) state.sealedPacksByRun.set(turn.run_id, turn.pack_id);
    if (turn.prompt) pushHistoryEntry(state, turn.prompt);
    if (turn.envelopes?.length) state.currentEnvelopes.push(...turn.envelopes);
    const appendTruncatedNotice = targetEl => {
      if (!turn.truncated || !targetEl) return;
      const shaHint = turn.synthesis_sha256_16 ? ` · sha256_16=${turn.synthesis_sha256_16}` : '';
      targetEl.append(el('div', 'pane-truncated-notice muted xs', [
        `[TRUNCATED] 本地持久化回放因存储容量上限已截断${shaHint}`,
        `[TRUNCATED] Persisted turn preview truncated to fit local storage budget${shaHint}`
      ]));
    };
    let renderedTruncatedNotice = false;
    for (const s of turn.seats || []) {
      if (!state.paneUI[s.role]) continue;
      appendUserBubble(state.paneUI, s.role, s.prompt || turn.prompt, s.prompt ? [] : (turn.files || []), turnNum);
      const blk = createAssistantBlock(state.paneUI, s.role, '', '', turnNum);
      blk.mdBody.classList.remove('is-streaming');
      if (s.reasoning) {
        blk.reasoning = s.reasoning;
        renderReasonTrace(blk, { hasAnswer: Boolean(s.output), isLive: false });
      }
      renderMarkdown(blk.mdBody, s.output || '');
      if (turn.truncated) {
        appendTruncatedNotice(blk.mdBody);
        renderedTruncatedNotice = true;
      }
      if (s.error) blk.mdBody.append(el('div', 'pane-error', s.error));
      const sec = ((s.elapsed_ms || 0) / 1000).toFixed(1) + 's';
      const pending = thread.pending_seats?.[s.role]?.route || (s.role === 'lead' && thread.pending_lead?.route);
      if (!pending && turnNum > (cutMap[s.role] || 0)) {
        const ui = state.paneUI[s.role];
        ui.lastText = s.output || '';
        ui.lastCompletedRunId = turn.run_id || '';
        ui.statusBadge.textContent = sec;
        ui.statusBadge.className = 'pane-timer ' + (s.status === 'error' ? 'is-err' : s.status === 'done' ? 'is-done' : '');
      }
      if (s.status === 'done' && s.elapsed_ms > 0) {
        localize(blk.workedFoot, '', [`用时 ${sec}`, `Worked for ${sec}`]);
        blk.workedFoot.hidden = false;
      }
    }
    for (const c of turn.critiques || []) {
      if (!state.paneUI[c.role]) continue;
      const cb = createAssistantBlock(state.paneUI, c.role, t('第二阶 · 全员多向交叉质询', 'Phase 2 · Multi-Seat Critique'), 'is-critique', turnNum);
      cb.mdBody.classList.remove('is-streaming');
      renderMarkdown(cb.mdBody, c.output || '');
      if (turn.truncated) {
        appendTruncatedNotice(cb.mdBody);
        renderedTruncatedNotice = true;
      }
      if (c.error) cb.mdBody.append(el('div', 'pane-error', c.error));
      state.paneUI[c.role].lastText = c.output || state.paneUI[c.role].lastText;
    }
    if (turn.synthesis) {
      const synthTitle = reviewSynthesisLabel(reviewOutcome(turn.votes || [], turn));
      const chair = SEAT_SPECS.find(s => s.role === turn.quorum?.chair_role)?.role || 'lead';
      const sb = createAssistantBlock(state.paneUI, chair, synthTitle, 'is-synthesis', turnNum);
      sb.mdBody.classList.remove('is-streaming');
      renderMarkdown(sb.mdBody, turn.synthesis);
      if (turn.truncated) {
        appendTruncatedNotice(sb.mdBody);
        renderedTruncatedNotice = true;
      }
      state.paneUI[chair].lastText = turn.synthesis;
    }
    if (turn.truncated && !renderedTruncatedNotice && state.paneUI.lead?.stream) {
      appendTruncatedNotice(state.paneUI.lead.stream);
    }
    if (turn.pipeline === 'converge' || turn.synthesis_sha256_16 || turn.votes?.length) {
      renderVoteStrip(state.paneUI, turn.synthesis_sha256_16, turn.votes || [], {
        converged: turn.converged === true,
        persisted: true
      });
    }
    for (const spec of SEAT_SPECS) {
      if (markerSets[spec.role]?.has(turnNum)) appendContextResetDivider(state.paneUI, spec.role, turnNum);
    }
  }
}

export function restoreThreadSeats(thread, state, ctx) {
  const latestSeats = Object.create(null);
  for (const turn of thread.turns || []) {
    for (const s of turn.seats || []) {
      if (s.role && s.route && s.route !== 'sim:offline') latestSeats[s.role] = s;
    }
  }
  // Match reconstructThreadRosterLocked. Legacy pending_lead takes precedence.
  for (const r of Object.keys(state.seatConfig)) {
    const pending = thread.pending_seats?.[r];
    if (pending?.route) latestSeats[r] = pending;
    if (r === 'lead' && thread.pending_lead?.route) latestSeats[r] = thread.pending_lead;
    const st = latestSeats[r];
    if (st) {
      state.seatConfig[r] = { route: st.route, model: st.model || '', effort: st.effort || '' };
      state.paneUI[r]?.syncControls();
    }
  }
}

export async function restoreThreadWorkspace(thread, gen, state, ctx, { syncSeatLockStates, syncPermBtn }) {
  const wSeq = ctx.nextWsSeq ? ctx.nextWsSeq() : 0;
  const needRestore = Boolean(thread.worktree && (thread.worktree !== ctx.workspace?.path_id || ctx.workspace?.unavailable || state.worktreeRestoreFailed));
  if (!thread.worktree && !ctx.workspace?.unavailable) state.worktreeRestoreFailed = '';
  if (!needRestore) {
    state.activeWsSwitchSeq = 0;
    state.worktreeRestoreFailed = (!thread.worktree && ctx.workspace?.unavailable) ? (ctx.workspace.path_id || 'unavailable') : '';
    if (state.workspaceSwitching) state.workspaceSwitching = false;
    syncSeatLockStates();
    return true;
  }
  state.activeWsSwitchSeq = wSeq;
  state.workspaceSwitching = true;
  syncSeatLockStates();
  try {
    // Rebinding a restored thread can happen automatically at page startup.
    const ws = await api('/workspace', { path_id: thread.worktree, tab_only: true, thread_id: thread.id },
      { headers: { 'X-Tongtou-User-Initiated': '0' } });
    if (gen !== state.threadGeneration || (ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(wSeq))) return false;
    ctx.updateWorkspace(ws, { explicitRebind: true });
    return true;
  } catch {
    if (gen !== state.threadGeneration || (ctx.isCurrentWsSeq && !ctx.isCurrentWsSeq(wSeq))) return false;
    state.worktreeRestoreFailed = thread.worktree;
    if (state.permission === 'workspace') {
      state.permission = 'read_only';
      syncPermBtn?.();
    }
    notify([
      `原会话项目目录 (${thread.worktree}) 无法访问，已锁止发送并切只读；请先在左上角重新绑定目录`,
      `Original workspace (${thread.worktree}) unavailable; locked send & switched to Read-Only until rebound`
    ], true);
    return true;
  } finally {
    if (state.activeWsSwitchSeq === wSeq) {
      state.activeWsSwitchSeq = 0;
      state.workspaceSwitching = false;
      syncSeatLockStates();
    }
  }
}

export function applyThreadPanes(thread, state, hooks, opts = {}) {
  const { activeRoles, renderPaneEmpty, syncBusToCtx, lifecycle, btnSeal, btnExport, SEAT_SPECS } = hooks;
  state.currentThreadId = thread.id || state.currentThreadId;
  state.currentThreadObj = thread;
  state.knownTurnCount = thread.turns?.length || 0;
  state.currentEnvelopes = [];
  state.lastRunId = '';
  state.sealedPacksByRun.clear();
  for (const spec of SEAT_SPECS) {
    const ui = state.paneUI[spec.role];
    if (!ui) continue;
    ui.stream.replaceChildren();
    ui.lastText = '';
    resetSeatStatus(ui);
  }
  replayThreadTurns(thread, state, hooks);
  hooks.updateLamp();
  for (const r of activeRoles()) {
    if (state.paneUI[r] && !state.paneUI[r].stream.children.length) renderPaneEmpty(r);
  }
  syncBusToCtx();
  if (opts.resetLifecycle) lifecycle.update(thread.lifecycle || null);
  else if (thread.lifecycle) lifecycle.update(thread.lifecycle);
  btnSeal.hidden = !state.lastRunId;
  btnExport.hidden = !state.lastRunId;
}
