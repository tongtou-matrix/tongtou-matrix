import { api, el, icon, localize, notify, t } from './api.js';
import { evaluateClientHeterogeneity, canSubmitModel } from './pane_helpers.js';

export function isFlagshipLineup(seatConfig) {
  return seatConfig?.lead?.route === 'cli:agy' &&
    seatConfig?.deputy_a?.route === 'cli:grok' &&
    seatConfig?.deputy_b?.route === 'cli:codex';
}

function lineupModalTitles(roles) {
  const n = Array.isArray(roles) ? roles.length : 0;
  if (n === 2) {
    return {
      main: ['双席模式 · 席位分工与推荐阵容', 'Dual Mode · Division of Labor & Lineups'],
      section: ['二、当前双席岗位分工契约（单审边界）', '2. Active 2-Seat Division of Labor (Single Reviewer)'],
    };
  }
  if (n === 1) {
    return {
      main: ['单席模式 · 席位分工与推荐阵容', 'Solo Mode · Division of Labor & Lineups'],
      section: ['二、当前单席岗位分工契约', '2. Active 1-Seat Division of Labor'],
    };
  }
  if (n === 4) {
    return {
      main: ['四席深度模式 · 席位分工总表与推荐阵容', '4-Seat Deep Mode · Division of Labor & Lineups'],
      section: ['二、当前四席岗位分工契约', '2. Active 4-Seat Division of Labor'],
    };
  }
  return {
    main: ['一窗三屏 · 席位分工总表与推荐阵容', '1-Window 3-Pane · Division of Labor & Lineups'],
    section: ['二、当前三席岗位分工契约', '2. Active 3-Seat Division of Labor'],
  };
}

export function roleFitBadge(model, role) {
  if (!model || !role || !Array.isArray(model.recommended_roles)) return '';
  if (!model.recommended_roles.includes(role)) return '';
  if (model.recommended_roles[0] === role && model.role_tag_zh) {
    return ' · ' + t(model.role_tag_zh, model.role_tag_en || '★ Fit');
  }
  return t(' ★推荐', ' ★Fit');
}

export function createLineupController(ctx, hooks) {
  let locked = false;

  const btnText = el('span', '');
  const button = el('button', 'seg-btn lineup-btn', icon('shield'), btnText);
  button.type = 'button';
  localize(button, 'title', [
    '查看默认三席分工表、多向盲审工作流或一键切换推荐阵容',
    'Inspect Trio division-of-labor, multi-seat blind review workflow, or apply lineup presets'
  ]);

  const backdrop = el('div', 'lineup-backdrop');
  backdrop.hidden = true;

  function syncButtonLabel() {
    const sc = hooks.getSeatConfig();
    const roles = hooks.getActiveRoles ? hooks.getActiveRoles() : ['lead', 'deputy_a', 'deputy_b'];
    const isDual = roles.length === 2 && !roles.includes('deputy_b');
    if (isDual) {
      btnText.replaceChildren(el('span', '', ['⚙️ 双席阵容·分工', '⚙️ Dual Lineup · Duties']));
      button.classList.remove('is-flagship');
    } else if (isFlagshipLineup(sc)) {
      btnText.replaceChildren(el('span', '', ['🏆 默认三席·分工', '🏆 Default Trio · Duties']));
      button.classList.add('is-flagship');
    } else {
      btnText.replaceChildren(el('span', '', ['⚙️ 当前阵容·分工', '⚙️ Lineup · Duties']));
      button.classList.remove('is-flagship');
    }
  }

  function setLocked(isLocked) {
    locked = Boolean(isLocked);
    button.disabled = locked;
    if (locked) {
      button.title = t('任务运行中已硬件锁定席位模型，待本轮结束后可切换阵容', 'Seats locked during active run; stop first to switch lineup');
    } else {
      localize(button, 'title', [
        '查看默认三席分工表、多向盲审工作流或一键切换推荐阵容',
        'Inspect Trio division-of-labor, multi-seat blind review workflow, or apply lineup presets'
      ]);
    }
  }

  function openModal() {
    const catalog = ctx.lineup || {};
    const charters = catalog.charters || [];
    const workflow = catalog.workflow || [];
    const presets = catalog.presets || [];
    const sc = hooks.getSeatConfig();
    const roles = hooks.getActiveRoles ? hooks.getActiveRoles() : ['lead', 'deputy_a', 'deputy_b'];
    const activeRoleSet = new Set(roles);
    const flagship = activeRoleSet.has('deputy_b') && isFlagshipLineup(sc);

    const closeBtn = el('button', 'icon-btn', icon('x'));
    closeBtn.type = 'button';
    closeBtn.onclick = () => { backdrop.hidden = true; };

    const presetCards = presets.map(p => {
      const presetSeats = (p.seats || []).filter(s => activeRoleSet.has(s.role));
      const pHet = evaluateClientHeterogeneity(presetSeats, ctx.models);
      const missing = presetSeats.length !== roles.length || roles.some(role =>
        !presetSeats.some(s => s.role === role && canSubmitModel(ctx.models.find(m => m.route === s.route))));
      const conflictLocked = missing || !pHet.allowed || pHet.grade !== 'cross_vendor_independent';
      const applyBtn = el('button', 'btn-sm ' + (conflictLocked ? 'btn-ghost' : (p.default ? 'btn-primary' : 'btn-ghost')),
        locked ? ['运行中已锁定', 'Locked'] : missing ? ['请补齐席位', 'Complete setup'] : (conflictLocked ? ['同源冲突禁套用', 'Vendor Conflict'] : ['一键套用阵容', 'Apply Lineup']));
      applyBtn.type = 'button';
      applyBtn.disabled = locked || conflictLocked;
      if (conflictLocked) localize(applyBtn, 'title', [pHet.reasonZH, pHet.reasonEN]);
      applyBtn.onclick = async () => {
        if (locked || conflictLocked) return;
        const generation = hooks.getGeneration();
        const permission = hooks.getPermission();
        const seq = ctx.curWsSeq();
        const mode = ['', 'solo', 'dual', 'trio', 'quad'][roles.length];
        try {
          const report = await api('/provenance/check', {seats: presetSeats, mode, permission});
          if (!report.allowed) return notify([report.reason_zh, report.reason_en], true);
        } catch (err) { return notify(err.translations || err.message, true); }
        if (locked || generation !== hooks.getGeneration() || permission !== hooks.getPermission() ||
            !ctx.isCurrentWsSeq(seq) || roles.join() !== hooks.getActiveRoles().join()) return;
        const messages = [];
        if (!await hooks.applyPreset(presetSeats, (msg, warn) => messages.push({ msg, warn }))) return;
        backdrop.hidden = true;
        const label = [`已切换至 ${p.badge_zh}`, `Applied ${p.badge_en}`];
        notify(label.map((text, i) => [text, ...messages.map(m => m.msg[i])].join(' · ')), messages.some(m => m.warn));
      };
      return el('div', 'lineup-preset-row',
        el('div', 'lineup-preset-info',
          el('strong', '', [p.badge_zh, p.badge_en]),
          el('p', 'muted xs', [p.desc_zh, p.desc_en])),
        applyBtn
      );
    });

    const charterRows = charters.filter(ch => activeRoleSet.has(ch.role)).map(ch => {
      const cur = sc[ch.role] || {};
      const m = ctx.models.find(x => x.route === cur.route);
      const toolTag = m?.has_local_tools
        ? t('本机 CLI · 受控读写', 'Local CLI · Controlled R/W')
        : t('云端只读审查 API', 'Cloud Read-Only Advisory API');
      return el('div', 'lineup-charter-item',
        el('div', 'lineup-charter-head',
          el('strong', '', [ch.position_zh + ' — ' + ch.title_zh, ch.position_en + ' — ' + ch.title_en]),
          el('span', 'duty-model-tag', `${m?.label || cur.route} (${toolTag})`)),
        el('div', 'row wrap xs',
          el('span', '', [
            `当前：${cur.model || m?.label || cur.route} · ${cur.effort || '默认'}`,
            `Current: ${cur.model || m?.label || cur.route} · ${cur.effort || 'default'}`]),
          el('span', 'muted', [
            `推荐：${ch.default_model} · ${ch.default_effort || '默认'}`,
            `Recommended: ${ch.default_model} · ${ch.default_effort || 'default'}`])),
        el('p', 'xs', flagship ? [ch.default_duty_zh, ch.default_duty_en] : [ch.universal_duty_zh, ch.universal_duty_en])
      );
    });

    const wfItems = workflow.map(w => el('div', 'lineup-wf-step',
      el('strong', '', [w.name_zh, w.name_en]),
      el('span', 'muted xs', [w.desc_zh, w.desc_en])
    ));

    const ruleBox = el('div', 'lineup-rules-box',
      el('strong', '', ['三态模型切换门禁（可视化 + 终端通用）', '3-State Mid-Task Switching Gate']),
      el('p', 'xs', [
        '🔴 流式执行中 / 多向互审在途：硬件级锁定下拉框，禁止在途切换模型（防止证据链与会话串号，需先停止当前回合）；\n' +
        '🟢 回合空闲 · 同厂升降档（如 AGY Neon 升 Carbon）：随时可切，100% 继承上下文记忆；\n' +
        '🟡 回合空闲 · 跨厂切换席位（如某厂商额度耗尽切换他厂）：自动复核异源独立性（防范同源伪独立审查）、预置 sha256_16 交接简报保持上下文连续，并记入防篡改审计账本。',
        '🔴 Active Streaming / Converge: Dropdowns hardware-locked; stop active turn first.\n' +
        '🟢 Idle · Same-Vendor Tier Shift: Seamless warm context inheritance.\n' +
        '🟡 Idle · Cross-Vendor Swap: Re-verifies independence, stages sha256_16 handoff brief, and logs SEAT_SWAP in audit chain.'
      ])
    );

    const titles = lineupModalTitles(roles);
    const card = el('div', 'lineup-modal-card',
      el('div', 'lineup-modal-header',
        el('h3', '', titles.main),
        closeBtn),
      el('div', 'lineup-section-title', ['一、一键推荐阵容预设', '1. Recommended Lineup Presets']),
      el('div', 'lineup-preset-list', ...presetCards),
      el('div', 'lineup-section-title', titles.section),
      el('div', 'lineup-charter-list', ...charterRows),
      el('div', 'lineup-section-title', ['三、多向盲审闭环与切换门禁', '3. Multi-Seat Blind Review & Switching Gate']),
      el('div', 'lineup-wf-list', ...wfItems),
      ruleBox
    );
    card.onclick = e => e.stopPropagation();
    backdrop.replaceChildren(card);
    backdrop.hidden = false;
  }

  backdrop.onclick = () => { backdrop.hidden = true; };
  button.onclick = () => openModal();

  async function handleSwap({ role, prevCfg, nextCfg, threadId, hasHistory, isBusy, permission, activeSeats, onRevert, onEnvelope, announce = notify }) {
    if (isBusy) {
      onRevert(prevCfg);
      notify(['任务运行中已硬件锁定席位模型；如需更换请先点击停止当前回合', 'Active run in progress; stop the seat first before switching models'], true);
      return false;
    }
    syncButtonLabel();
    if (prevCfg.route === nextCfg.route && prevCfg.model === nextCfg.model) return true;
    const gen = hooks.getGeneration();
    let res = {};
    if (threadId && (hasHistory || hooks.hasContext())) {
      hooks.setSwapping(true);
      try {
        res = await api('/seat/swap', {
          thread_id: threadId,
          role,
          from_route: prevCfg.route,
          from_model: prevCfg.model || '',
          to_route: nextCfg.route,
          to_model: nextCfg.model || '',
          to_effort: nextCfg.effort || '',
          permission,
          seats: activeSeats
        });
      } catch (err) {
        if (gen !== hooks.getGeneration()) return false;
        onRevert(prevCfg);
        syncButtonLabel();
        notify(err.translations || err.message, true);
        return false;
      } finally {
        hooks.setSwapping(false);
      }
      if (gen !== hooks.getGeneration()) return false;
      if (res.envelope) onEnvelope?.(res.envelope);
      if ((res.swap_state || res.swap_kind) === 'cross_vendor_handoff') ctx.refreshHistory?.();
    }
    hooks.onSeatChanged(role);
    if (role === 'lead') {
      const notice = hooks.onLeadSwap(res);
      const label = ctx.models.find(x => x.route === nextCfg.route)?.label || nextCfg.route;
      const sha = res.handoff_sha16 || res.handoff_sha256_16;
      const msg = sha
        ? [`主写席已无损切换至 ${label} · 交接封印 sha256_16=${sha}`, `Lead switched to ${label} · Handoff sha256_16=${sha}`]
        : [res.message_zh || `主写席已切换至 ${label}`, res.message_en || `Lead switched to ${label}`];
      announce(notice ? msg.map((line, i) => line + ' · ' + notice[i]) : msg, Boolean(notice));
    } else if (res.warning_zh) {
      announce([res.warning_zh, res.warning_en], true);
    } else if (res.message_zh) {
      announce([res.message_zh, res.message_en]);
    }
    return true;
  }

  return { button, backdrop, syncButtonLabel, setLocked, handleSwap, openModal };
}
