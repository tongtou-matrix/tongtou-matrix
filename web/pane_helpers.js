import { api, el, icon, localize, notify, t } from './api.js';
import { roleFitBadge } from './lineup.js';
import { renderMarkdown, renderReasonTrace } from './markdown.js';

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

export function pickDefaults(models) {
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
  assign('blade', ['cli:agy-claude', 'cli:claude', 'api:deepseek', 'api:gemini', 'cli:gemini']);
  return chosen;
}

export function effectiveClientProvider(m, selectedModel = '') {
  const mdl = (selectedModel || '').toLowerCase();
  if (mdl.includes('claude') || mdl === 'sonnet' || mdl === 'opus' || mdl === 'haiku') return 'anthropic';
  if (mdl.includes('gemini')) return 'google';
  if (mdl.includes('grok')) return 'xai';
  if (mdl.includes('deepseek')) return 'deepseek';
  if (mdl.includes('qwen')) return 'qwen';
  if (mdl.includes('llama') || mdl.startsWith('meta/')) return 'meta';
  if (mdl.includes('mistral') || mdl.includes('mixtral')) return 'mistral';
  if (mdl.includes('glm')) return 'glm';
  if (mdl.includes('kimi') || mdl.includes('moonshot')) return 'kimi';
  if (mdl.includes('gpt')) return 'openai';
  if (m?.vendor_family && m.vendor_family !== 'gateway' && m.vendor_family !== 'custom') return m.vendor_family;
  return m?.provider || 'unknown';
}

export function effectiveClientVendor(m, selectedModel = '') {
  const mdl = (selectedModel || '').toLowerCase();
  if (m?.route === 'cli:agy' && mdl.startsWith('claude')) return 'Anthropic · AGY';
  return m?.vendor || '';
}

export function gradeMeta(grade, activeSeats, models) {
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
  if (grade === 'custom_gateway_independent') {
    const tip = '自定义网关 · 逻辑厂商互异（非官方直连核验）';
    const tipEN = 'Custom Gateway · Distinct logical vendors (not official-direct verified)';
    return { cls: 'is-warn', text: ['自定义网关', 'Custom Gateway'], tip: [tip, tipEN] };
  }
  if (grade === 'same_vendor_warning') {
    return { cls: 'is-warn', text: ['同厂告警', 'Same Vendor'], tip: ['同厂复核 · 建议切换不同厂商防自审', 'Same Vendor · Mix providers to avoid self-review'] };
  }
  return { cls: 'is-warn', text: ['多席辅助', 'Assisted Multi-Seat'] };
}

export function computeClientGrade(activeSeats, models) {
  if (activeSeats.length <= 1) return 'solo';
  const byRoute = Object.fromEntries(models.map(m => [m.route, m]));
  const provs = activeSeats.map(s => effectiveClientProvider(byRoute[s.route], s.model));
  if (provs.every(p => p === 'simulated')) return 'simulated';
  if (provs.includes('simulated')) return 'mixed_demo';
  if (provs.slice(1).includes(provs[0])) return 'same_vendor_warning';
  if (new Set(provs).size === provs.length) {
    const hasCustom = activeSeats.some(s => byRoute[s.route]?.custom);
    return hasCustom ? 'custom_gateway_independent' : 'cross_vendor_independent';
  }
  return 'assisted_review';
}

export function isClearCommandText(rawText) {
  const trimmed = (rawText || '').trim();
  const lower = trimmed.toLowerCase();
  return lower === 'clear' || lower === '/clear' || lower === '/cls' || trimmed === '清屏';
}

export function populateSelect(models, selectEl, currentRoute, role = '') {
  selectEl.replaceChildren();
  const groups = [
    ['cli', ['⚡ 本机官方 CLI（免配 Key · 直接复用登录订阅）', '⚡ Official Local CLIs (Zero API Key)']],
    ['subscription', ['💎 国内官方包月编程订阅（5 家 Coding / M Plan）', '💎 Official Monthly Coding Subscriptions (5 Plans)']],
    ['api', ['🌐 国内外按量付费 API（9 家标准按量接口）', '🌐 Pay-As-You-Go APIs (9 Providers)']],
    ['custom', ['🧩 自定义 API / URL 端点', '🧩 Custom API Providers']],
    ['local', ['💻 本地零 Key 推理', '💻 Local Zero-Key']],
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

export function populateVariantsAndEfforts(models, modelEl, effortEl, route, curModel, curEffort) {
  modelEl.replaceChildren();
  effortEl.replaceChildren();
  const m = models.find(x => x.route === route);
  const rawVariants = m?.variants || [];
  const variants = [...rawVariants];
  const desired = curModel || m?.active_model || '';
  if (desired && desired !== 'default' && !variants.some(v => v.id === desired)) {
    variants.push({ id: desired, label: desired });
  }
  if (!variants.length || route === 'sim:offline') {
    modelEl.hidden = true;
    effortEl.hidden = true;
    return { model: 'offline', effort: '' };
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
    const wsPath = ctx.workspace?.path || '';
    const fq = wsPath ? '?worktree=' + encodeURIComponent(wsPath) : '';
    const res = await api('/workspace/files' + fq).catch(() => ({ files: [] }));
    if (reqId !== pickerReqSeq || gen !== state.threadGeneration || (ctx.workspace?.path || '') !== wsPath) {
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
    if (!filePopover.hidden && !filePopover.contains(e.target) && !e.target.closest?.('.pane-file-btn')) {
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
    if (turn.synthesis) {
      const shaTag = turn.synthesis_sha256_16
        ? (turn.truncated
            ? ` (Original Full-Text Caliber-A sha256_16: \`${turn.synthesis_sha256_16}\`; local storage preview truncated)`
            : ` (Caliber-A sha256_16: \`${turn.synthesis_sha256_16}\`)`)
        : '';
      const heading = turn.converged ? 'Converged Consensus Verdict' : 'Synthesis Draft (Pending Unanimous Sign-Off)';
      lines.push(`### ${heading}${shaTag}`, ``, turn.synthesis, ``);
    }
    if (turn.votes?.length) {
      lines.push(turn.converged ? `### All-Seat Sign-Off Votes (Converged)` : `### All-Seat Sign-Off Votes (Unconverged)`, ``);
      for (const v of turn.votes) {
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
  const { appendUserBubble, createAssistantBlock, renderVoteStrip, appendContextResetDivider, updateLamp, SEAT_SPECS } = hooks;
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
      if (s.error) blk.mdBody.append(el('div', 'pane-error', s.error));
      state.paneUI[s.role].lastText = s.output || '';
      state.paneUI[s.role].lastCompletedRunId = turn.run_id || '';
      const sec = ((s.elapsed_ms || 0) / 1000).toFixed(1) + 's';
      state.paneUI[s.role].statusBadge.textContent = sec;
      state.paneUI[s.role].statusBadge.className = 'pane-timer ' + (s.status === 'error' ? 'is-err' : 'is-done');
      if (s.status === 'done' && s.elapsed_ms > 0) {
        blk.workedFoot.textContent = `Worked for ${sec}`;
        blk.workedFoot.hidden = false;
      }
    }
    for (const c of turn.critiques || []) {
      if (!state.paneUI[c.role]) continue;
      const cb = createAssistantBlock(state.paneUI, c.role, t('第二阶 · 全员多向交叉质询', 'Phase 2 · Multi-Seat Critique'), 'is-critique', turnNum);
      cb.mdBody.classList.remove('is-streaming');
      renderMarkdown(cb.mdBody, c.output || '');
      if (c.error) cb.mdBody.append(el('div', 'pane-error', c.error));
      state.paneUI[c.role].lastText = c.output || state.paneUI[c.role].lastText;
    }
    if (turn.synthesis) {
      const synthTitle = turn.converged === true
        ? t('第三阶 · 无异议综合定盘', 'Phase 3 · Converged Synthesis')
        : t('第三阶 · 综合草案（未收敛）', 'Phase 3 · Synthesis Draft (Unconverged)');
      const sb = createAssistantBlock(state.paneUI, 'lead', synthTitle, 'is-synthesis', turnNum);
      sb.mdBody.classList.remove('is-streaming');
      renderMarkdown(sb.mdBody, turn.synthesis);
      state.paneUI.lead.lastText = turn.synthesis;
    }
    if (turn.synthesis_sha256_16 || turn.votes?.length) {
      renderVoteStrip(state.paneUI, turn.synthesis_sha256_16, turn.votes || [], {
        converged: turn.converged === true,
        persisted: true
      });
    }
    updateLamp(turn.independence_grade || turn.grade);
    for (const spec of SEAT_SPECS) {
      if (markerSets[spec.role]?.has(turnNum)) appendContextResetDivider(state.paneUI, spec.role, turnNum);
    }
  }
}

export function restoreThreadSeats(thread, state, ctx) {
  const latestSeats = {};
  for (const turn of thread.turns || []) {
    for (const s of turn.seats || []) {
      if (s.role && s.route && s.route !== 'sim:offline') latestSeats[s.role] = s;
    }
  }
  for (const [r, st] of Object.entries(latestSeats)) {
    if (state.seatConfig[r] && ctx.models.some(m => m.route === st.route)) {
      state.seatConfig[r] = { route: st.route, model: st.model || '', effort: st.effort || '' };
      state.paneUI[r]?.syncControls();
    }
  }
}

export async function restoreThreadWorkspace(thread, gen, state, ctx, { syncSeatLockStates, syncPermBtn }) {
  const wSeq = ctx.nextWsSeq ? ctx.nextWsSeq() : 0;
  const needRestore = Boolean(thread.worktree && (thread.worktree !== ctx.workspace?.path || ctx.workspace?.unavailable || state.worktreeRestoreFailed));
  if (!thread.worktree && !ctx.workspace?.unavailable) state.worktreeRestoreFailed = '';
  if (!needRestore) {
    state.activeWsSwitchSeq = 0;
    state.worktreeRestoreFailed = (!thread.worktree && ctx.workspace?.unavailable) ? (ctx.workspace.path || 'unavailable') : '';
    if (state.workspaceSwitching) state.workspaceSwitching = false;
    syncSeatLockStates();
    return true;
  }
  state.activeWsSwitchSeq = wSeq;
  state.workspaceSwitching = true;
  syncSeatLockStates();
  try {
    const ws = await api('/workspace', { path: thread.worktree, tab_only: true, thread_id: thread.id });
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
    ui.lastCompletedRunId = '';
    ui.statusBadge.textContent = '';
    ui.statusBadge.className = 'pane-timer';
  }
  replayThreadTurns(thread, state, hooks);
  for (const r of activeRoles()) {
    if (state.paneUI[r] && !state.paneUI[r].stream.children.length) renderPaneEmpty(r);
  }
  syncBusToCtx();
  if (opts.resetLifecycle) lifecycle.update(thread.lifecycle || null);
  else if (thread.lifecycle) lifecycle.update(thread.lifecycle);
  btnSeal.hidden = !state.lastRunId;
  btnExport.hidden = !state.lastRunId;
}
