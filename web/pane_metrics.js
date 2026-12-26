import { el, icon, t } from './api.js';
import { SEAT_SPECS } from './welcome.js';

function seatReport({ seat, status, open_count: count }) {
  const name = SEAT_SPECS.find(s => s.role === seat)?.short || seat;
  if (status === 'reported_zero' && count === 0) {
    return el('span', 'status-pill is-ready', name, ['0 项', 'Clear']);
  }
  if (status === 'reported_open') {
    // A co-signed item still needs an explicit zero report from its seat.
    const text = count === 0 ? ['待回报零项', 'Zero report due'] : [`${count} 项未闭合`, `${count} open`];
    return el('span', 'status-pill is-bad', name, text);
  }
  return el('span', 'status-pill', name, ['未回报', 'Unreported']);
}

export function ledgerSummary(ledger) {
  const row = el('div', 'row wrap small');
  if (!Array.isArray(ledger?.seats) || !ledger.seats.length) {
    row.append(el('span', 'bad', ['未能读取合议状态', 'Consensus status unavailable']));
    return row;
  }
  const pending = ledger.pending_count;
  let label = [`待合议 ${pending} 项`, `Pending consensus · ${pending}`];
  if (ledger.status === 'closed') label = ['已收口', 'Closed'];
  if (ledger.status === 'ready') label = ['已清零，待收口', 'Ready to close'];
  if (ledger.status === 'invalidated_by_late_item') {
    row.append(el('strong', 'bad', ['有新增项，原结论已失效', 'New items invalidated the prior decision']));
  }
  row.append(el('span', 'step-decomp-label', label), ...ledger.seats.map(seatReport));
  if (ledger.blocking_reason) row.title = ledger.blocking_reason;
  return row;
}

export function isClaudeSeatConfig(cfg) {
  if (!cfg) return false;
  const r = (cfg.route || '').toLowerCase();
  if (r === 'cli:claude' || r === 'cli:agy-claude' || r === 'api:anthropic' || r === 'sub:claude') return true;
  const m = (cfg.model || '').toLowerCase();
  return m.startsWith('claude') || m.startsWith('sonnet-') || m.startsWith('opus-') || m.startsWith('haiku-') || m === 'sonnet' || m === 'opus' || m === 'haiku';
}

export function renderPaneCacheChip({ role, state }) {
  const ui = state.paneUI[role];
  if (!ui?.paneCacheChip) return;
  const perSeat = state.lifecycle?.claude_last_active;
  const lastActive = perSeat
    ? (perSeat[role] || 0)
    : (state.lifecycle?.claude_last_active_unix || 0);
  if (!lastActive || !isClaudeSeatConfig(state.seatConfig[role])) {
    ui.paneCacheChip.hidden = true;
    return;
  }
  const ttl = state.lifecycle?.claude_cache_ttl_sec || 300;
  const warnAt = state.lifecycle?.claude_cache_warn_sec || 200;
  const idle = Math.max(0, Math.floor(Date.now() / 1000) - lastActive);
  const rem = Math.max(0, ttl - idle);
  const mm = Math.floor(rem / 60);
  const ss = String(rem % 60).padStart(2, '0');
  ui.paneCacheChip.hidden = false;
  if (idle >= ttl) {
    ui.paneCacheChip.className = 'pane-cache-chip is-expired';
    ui.paneCacheChip.textContent = t('缓存已过期', 'Cache expired');
    ui.paneCacheChip.title = t('Claude 5 分钟 Prompt 缓存已到期，下次发送将重建缓存', 'Claude 5-min prompt cache expired; next turn rebuilds cache');
  } else if (idle >= warnAt) {
    ui.paneCacheChip.className = 'pane-cache-chip is-warn';
    ui.paneCacheChip.textContent = t(`⚠ 缓存 ${mm}:${ss} 后失效`, `⚠ Cache ${mm}:${ss} left`);
    ui.paneCacheChip.title = t('Claude 5 分钟 Prompt 缓存即将到期，继续对话可复用热缓存', 'Claude 5-min prompt cache expiring soon; continue to reuse warm cache');
  } else {
    ui.paneCacheChip.className = 'pane-cache-chip is-fresh';
    ui.paneCacheChip.textContent = t(`缓存剩余 ${mm}:${ss}`, `Cache ${mm}:${ss}`);
    ui.paneCacheChip.title = t('Claude 5 分钟 Prompt 缓存热命中窗口剩余时间', 'Remaining Claude 5-min prompt cache warm window');
  }
}

export function renderPaneQuotaForRole({ role, state }) {
  const ui = state.paneUI[role];
  if (!ui?.paneQuota) return;
  const lc = state.lifecycle;
  if (ui.paneClearBadge) {
    const externalAdvisory = Boolean(
      (role === 'deputy_a' && lc?.deputy_a_clear_due_3x) ||
      (role === 'deputy_b' && lc?.deputy_b_clear_due_3x) ||
      (role === 'blade' && lc?.blade_clear_due_3x)
    );
    ui.paneClearBadge.hidden = !externalAdvisory;
    if (externalAdvisory) {
      ui.paneClearBadge.textContent = t('建议空闲收口重置', 'Idle Reset Advised');
      ui.paneClearBadge.title = t(
        '外部提示：建议本步收口或空闲时输入 /clear 单席软清屏（保留滚屏；Web /new 为新建整条会话，终端 Codex /new 为重置终端单席会话）',
        'External advisory: close slice when idle or type /clear for single-seat soft-clear (scrollback kept; Web /new resets full thread, Terminal Codex /new resets CLI session)'
      );
    }
  }
  renderPaneCacheChip({ role, state });
  const cfg = state.seatConfig[role];
  let lookupRoute = cfg.route;
  if (cfg.route === 'cli:agy' && isClaudeSeatConfig({ route: '', model: cfg.model })) {
    lookupRoute = state.quotaMap['cli:agy-claude'] ? 'cli:agy-claude' : 'cli:agy';
  }
  const q = state.quotaMap[lookupRoute];
  const leadSrc = lc?.lead_usage_source || (lc?.lead_tokens > 0 || state.leadCtxPct > 0 ? 'estimated' : 'unknown');
  const leadKnown = leadSrc !== 'unknown' && (state.leadCtxPct > 0 || lc?.lead_tokens > 0);
  const leadCompactionTip = t(
    '主写席当前会话上下文用量（于分步收口时压缩，或由宿主客户端自动压缩）',
    'Lead session context usage (compacts on slice close, or via host client auto-compact)'
  );
  // Older Grok meters labelled unknown usage as Ready. Only the model
  // health indicator may claim readiness, including after a quota refresh.
  if (!q || q.usage_source === 'unknown') {
    if (role === 'lead' && leadKnown) {
      const srcHint = leadSrc === 'measured' ? t('实测', 'measured') : t('估算', 'est.');
      ui.paneQuota.className = 'pane-quota-pill' + (state.leadCtxPct >= 55 ? ' is-warn' : '');
      ui.paneQuota.textContent = `│ ctx ${state.leadCtxPct}% (${srcHint})`;
      ui.paneQuota.title = leadCompactionTip;
      return;
    }
    ui.paneQuota.className = 'pane-quota-pill';
    ui.paneQuota.textContent = t('│ 用量未知', '│ Usage unknown');
    ui.paneQuota.title = t(
      '尚未采集到实测用量；Web /clear 为单席软清屏（保留滚屏），Web /new 为新建整条会话',
      'Usage not yet observed; Web /clear soft-clears this seat (scrollback kept), Web /new resets the full thread'
    );
    return;
  }
  const pct = q.used_pct_max || 0;
  const tone = pct >= 85 ? ' is-bad' : (pct >= 60 ? ' is-warn' : ' is-good');
  ui.paneQuota.className = 'pane-quota-pill' + tone;
  const prefix = role === 'lead' ? `│ ctx ${leadKnown ? `${state.leadCtxPct}%` : t('未知', 'unknown')} │ ` : '│ ';
  ui.paneQuota.textContent = prefix + t(q.badge_zh, q.badge_en);
  const baseDetail = t(q.detail_zh || q.badge_zh, q.detail_en || q.badge_en);
  ui.paneQuota.title = role === 'lead' ? `${baseDetail} · ${leadCompactionTip}` : baseDetail;
}

export function ensureStreamContainer(paneUI, role) {
  const box = paneUI[role].stream;
  if (box.querySelector('.pane-empty') || box.querySelector('.lead-welcome') || box.querySelector('.solo-welcome')) {
    box.replaceChildren();
  }
  return box;
}

export function appendContextResetDivider(paneUI, role, afterTurnIdx = 0, opts = {}) {
  const box = paneUI[role]?.stream;
  if (!box || !box.children.length) return;
  if (box.querySelector('.pane-empty') || box.querySelector('.lead-welcome') || box.querySelector('.solo-welcome')) return;
  const idx = Number(afterTurnIdx) || 0;
  const appendOnly = Boolean(opts.appendOnly);
  if (idx > 0 && !appendOnly && box.querySelector(`.context-reset-divider[data-reset-turn-idx="${idx}"]`)) return;
  const divider = el('div', 'context-reset-divider',
    el('span', 'context-reset-label', [
      '── 上下文已重置（以上历史仅作回看，不再发给模型）──',
      '── Context reset (history above is for review only, not sent to model) ──'
    ]));
  if (idx > 0 && !appendOnly) {
    divider.dataset.resetTurnIdx = String(idx);
    const later = Array.from(box.children).find(ch => Number(ch.dataset?.turnIdx || 0) > idx);
    if (later) {
      box.insertBefore(divider, later);
      return;
    }
  }
  if (box.lastElementChild?.classList.contains('context-reset-divider')) return;
  box.append(divider);
  box.scrollTop = box.scrollHeight;
}

export function appendUserBubble(paneUI, role, text, files = [], turnIdx = 0) {
  const box = ensureStreamContainer(paneUI, role);
  const fileRow = files.length
    ? el('div', 'msg-files', ...files.map(f => el('code', 'msg-file-tag', '@' + f)))
    : null;
  const isPeerBus = /^\[[^\]]+→\s*本席\]/.test(text);
  const bubble = el('div', 'msg-user' + (isPeerBus ? ' is-peer-msg' : ''),
    fileRow,
    el('div', 'msg-user-text',
      el('span', 'msg-prompt-chevron', '❯ '),
      text));
  if (turnIdx > 0) bubble.dataset.turnIdx = String(turnIdx);
  box.append(bubble);
  box.scrollTop = box.scrollHeight;
  return { bubble, fileRow };
}

export function createAssistantBlock(paneUI, role, label = '', variant = '', turnIdx = 0) {
  const box = ensureStreamContainer(paneUI, role);
  const reasonWrap = el('div', 'terminal-trace');
  reasonWrap.hidden = true;
  const mdBody = el('div', 'md-body is-streaming');
  const workedFoot = el('div', 'worked-foot');
  workedFoot.hidden = true;

  const metaLabelEl = (variant && label) ? el('span', 'msg-label', label) : null;
  const blkState = { block: null, metaLabelEl, reasonWrap, mdBody, workedFoot, raw: '', reasoning: '' };
  const cls = 'msg-assistant' + (variant ? ' ' + variant : '');
  const metaHeader = metaLabelEl ? el('div', 'msg-meta', metaLabelEl) : null;
  const block = el('article', cls, metaHeader, reasonWrap, mdBody, workedFoot);
  if (turnIdx > 0) block.dataset.turnIdx = String(turnIdx);
  blkState.block = block;
  box.append(block);
  box.scrollTop = box.scrollHeight;
  return blkState;
}

// The server verifies the original bytes. Never promote legacy prefix-only
// records or mixed tickets to a confirmed sign-off on replay.
function acceptedTicket(v, reference, sha16) {
  const ticket = v.ticket;
  return v.verdict === 'ACCEPT' && v.blockers === 0 && ticket?.blockers === 0 &&
    ticket.domain === 'whole_file_vote' && reference &&
    typeof ticket.task_id === 'string' && ticket.task_id.trim() && ticket.task_id === reference.task_id &&
    typeof ticket.version === 'string' && ticket.version.trim() && ticket.version === reference.version &&
    Number.isSafeInteger(ticket.byte_length) && ticket.byte_length > 0 && ticket.byte_length === reference.byte_length &&
    /^[0-9a-f]{64}$/.test(ticket.eof_sha256) && ticket.eof_sha256 === reference.eof_sha256 &&
    ticket.sha256_16 === ticket.eof_sha256.slice(0, 16) && ticket.sha256_16 === v.sha256_16 &&
    ticket.sha256_16 === sha16;
}

/**
 * @param {any[]} votes
 * @param {{ converged?: boolean, persisted?: boolean, evasions?: string[], synthesis_sha256_16?: string }} opts
 */
export function reviewOutcome(votes, { converged, persisted = true, evasions = [], synthesis_sha256_16: sha16 }) {
  const roles = new Set(votes.map(v => v.role).filter(role => ['lead', 'deputy_a', 'deputy_b', 'blade'].includes(role)));
  const reviewers = votes.filter(v => v.author_adopt === false || v.author_adopt === undefined);
  const authors = votes.filter(v => v.author_adopt === true);
  if (converged === true && persisted && !evasions?.length && roles.size === votes.length &&
      authors.length === 1 && reviewers.length + 1 === votes.length &&
      votes.every(v => acceptedTicket(v, authors[0].ticket, sha16))) {
    if (reviewers.length >= 2) {
      return { full: true, label: ['议题一致', 'Topic consensus'], independent: reviewers.length };
    }
    if (reviewers.length === 1) return { full: false, label: ['1 人复核', '1 reviewer'] };
  }
  return { full: false, label: ['复核未齐', 'Review incomplete'] };
}

export function reviewSynthesisLabel({ full, label }) {
  return full
    ? ['第三阶 · 无异议综合定盘', 'Phase 3 · Converged Synthesis']
    : [`第三阶 · 综合草案（${label[0]}）`, `Phase 3 · Synthesis Draft (${label[1]})`];
}

/**
 * @param {any} paneUI
 * @param {string} sha16
 * @param {any[]} [votes]
 * @param {{ converged?: boolean, persisted?: boolean, evasions?: string[], verdictLabel?: string }} [opts]
 */
export function renderVoteStrip(paneUI, sha16, votes = [], opts = {}) {
  const outcome = reviewOutcome(votes, { ...opts, synthesis_sha256_16: sha16 });
  const existing = paneUI.lead.stream.querySelector('.vote-strip-latest');
  if (existing) existing.remove();
  const evasions = Array.isArray(opts.evasions) ? opts.evasions : [];
  const isConfirmedPass = outcome.full;
  const srvLabel = typeof opts.verdictLabel === 'string' ? opts.verdictLabel.trim() : '';
  /** @type {string | string[]} */
  let titleText = outcome.label;
  if (isConfirmedPass) {
    const count = `${outcome.independent}/${outcome.independent} ACCEPT · blockers=0`;
    titleText = [`${srvLabel || titleText[0]} · 主笔确认 · 独立复核 ${count}`,
      `${srvLabel || titleText[1]} · Author confirmed · Independent review ${count}`];
  } else if (opts.persisted === false) {
    titleText = [`${titleText[0]} · 落盘失败`, `${titleText[1]} · Persistence Failed`];
  } else if (evasions.length > 0) {
    const terms = evasions.join(', ');
    titleText = [`${titleText[0]} · 命中回避词 (${terms})`, `${titleText[1]} · Evasion phrase (${terms})`];
  }
  const strip = el('div', 'seal-receipt vote-strip-latest ' + (isConfirmedPass ? 'is-ok' : 'is-warn'),
    el('div', 'row spread wrap',
      el('div', 'row-sm', icon('shield'), el('strong', '', titleText)),
      sha16 ? el('code', 'badge-pill ' + (isConfirmedPass ? 'good' : 'warn'), `sha256_16: ${sha16}`) : null),
    el('div', 'row wrap', ...votes.map(v =>
      el('span', 'status-pill ' + (acceptedTicket(v, votes[0]?.ticket, sha16) ? 'is-ready' : 'is-bad'),
        el('span', 'dot'),
        v.author_adopt ? ['主笔确认 · ', 'Author confirmation · '] : ['复核票 · ', 'Review vote · '],
        `${v.role}: ${v.verdict} (blockers=${v.blockers})`)))) ;
  paneUI.lead.stream.append(strip);
  paneUI.lead.stream.scrollTop = paneUI.lead.stream.scrollHeight;
  return outcome;
}

