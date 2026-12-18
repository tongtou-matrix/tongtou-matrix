import { api, el, icon, localize, notify, t } from './api.js';

export function isFlagshipLineup(seatConfig) {
  return seatConfig?.lead?.route === 'cli:agy' &&
    seatConfig?.deputy_a?.route === 'cli:grok' &&
    seatConfig?.deputy_b?.route === 'cli:codex';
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
    if (isFlagshipLineup(sc)) {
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

  function renderDivisionStrip() {
    const sc = hooks.getSeatConfig();
    const flagship = isFlagshipLineup(sc);
    const shortLabel = role => {
      const cur = sc[role] || {};
      const m = ctx.models.find(x => x.route === cur.route);
      return (m?.label || cur.route || role).replace(/\s*\([^)]*\)\s*/g, '').trim();
    };
    const summary = flagship
      ? [
          '默认阵容：AGY 统筹/前端 · Grok 4.7 架构复审 · Codex 后端/安全 ＋ 扩展屏 AGY 内置 Claude 规划/终审',
          'Default Lineup: AGY Lead/Frontend · Grok 4.7 Architecture · Codex Backend/Security + Ext. AGY Built-in Claude Plan/Audit'
        ]
      : [
          `当前阵容：${shortLabel('lead')} 统筹 · ${shortLabel('deputy_a')} 架构复审 · ${shortLabel('deputy_b')} 工程/安全 ＋ 扩展屏 ${shortLabel('blade')} 规划/终审`,
          `Active Lineup: ${shortLabel('lead')} Lead · ${shortLabel('deputy_a')} Architecture · ${shortLabel('deputy_b')} Engineering/Sec + Ext. ${shortLabel('blade')} Plan/Audit`
        ];
    const more = el('button', 'duty-more-btn', ['查看分工 ›', 'View Duties ›']);
    more.type = 'button';
    more.onclick = () => openModal();
    return el('div', 'duty-strip-compact',
      el('span', 'duty-compact-text', summary),
      more);
  }

  function openModal() {
    const catalog = ctx.lineup || {};
    const charters = catalog.charters || [];
    const workflow = catalog.workflow || [];
    const presets = catalog.presets || [];
    const sc = hooks.getSeatConfig();
    const flagship = isFlagshipLineup(sc);

    const closeBtn = el('button', 'icon-btn', icon('x'));
    closeBtn.type = 'button';
    closeBtn.onclick = () => { backdrop.hidden = true; };

    const presetCards = presets.map(p => {
      const applyBtn = el('button', 'btn-sm ' + (p.default ? 'btn-primary' : 'btn-ghost'),
        locked ? ['运行中已锁定', 'Locked'] : ['一键套用阵容', 'Apply Lineup']);
      applyBtn.type = 'button';
      applyBtn.disabled = locked;
      applyBtn.onclick = async () => {
        if (locked) return;
        await hooks.applyPreset(p.seats);
        backdrop.hidden = true;
        notify([`已切换至：${p.badge_zh}`, `Applied: ${p.badge_en}`]);
      };
      return el('div', 'lineup-preset-row',
        el('div', 'lineup-preset-info',
          el('strong', '', [p.badge_zh, p.badge_en]),
          el('p', 'muted xs', [p.desc_zh, p.desc_en])),
        applyBtn
      );
    });

    const charterRows = charters.map(ch => {
      const cur = sc[ch.role] || {};
      const m = ctx.models.find(x => x.route === cur.route);
      const toolTag = m?.has_local_tools
        ? t('本机 CLI · 受控读写', 'Local CLI · Controlled R/W')
        : (m?.custom
          ? (m.trust === 'custom_local' ? t('本地自定义 API', 'Local Custom API') : t('自定义网关 API', 'Custom Gateway API'))
          : t('云端只读审查 API', 'Cloud Read-Only Advisory API'));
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

    const card = el('div', 'lineup-modal-card',
      el('div', 'lineup-modal-header',
        el('h3', '', ['一窗三屏 · 席位分工总表与推荐阵容', '1-Window 3-Pane · Division of Labor & Lineups']),
        closeBtn),
      el('div', 'lineup-section-title', ['一、一键推荐阵容预设', '1. Recommended Lineup Presets']),
      el('div', 'lineup-preset-list', ...presetCards),
      el('div', 'lineup-section-title', ['二、当前四席岗位分工契约', '2. Active 4-Seat Division of Labor']),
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

  async function handleSwap({ role, prevCfg, nextCfg, threadId, hasHistory, isBusy, permission, activeSeats, onRevert, onEnvelope }) {
    if (isBusy) {
      onRevert(prevCfg);
      notify(['任务运行中已硬件锁定席位模型；如需更换请先点击停止当前回合', 'Active run in progress; stop the seat first before switching models'], true);
      return false;
    }
    syncButtonLabel();
    const nextM = ctx.models.find(x => x.route === nextCfg.route);
    if (role === 'lead' && permission === 'workspace' && nextM && !nextM.has_local_tools) {
      notify([
        '提示：当前左席选为纯云端 API（无本机写文件工具），改代码任务推荐左席使用本机 CLI（AGY / Claude / Codex）或切为只读讨论',
        'Note: Cloud API Lead has no local file-write tools; use a local CLI Lead for code edits or switch to read-only'
      ], true);
    }
    if (!threadId || !hasHistory || (prevCfg.route === nextCfg.route && prevCfg.model === nextCfg.model)) {
      return true;
    }
    try {
      const res = await api('/seat/swap', {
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
      if (res.envelope) onEnvelope?.(res.envelope);
      if (res.swap_kind === 'cross_vendor_handoff') {
        ctx.refreshHistory?.();
        notify([res.message_zh, res.message_en]);
      } else if (prevCfg.model !== nextCfg.model) {
        notify([res.message_zh, res.message_en]);
      }
      if (res.warning_zh) notify([res.warning_zh, res.warning_en], true);
      return true;
    } catch (err) {
      onRevert(prevCfg);
      syncButtonLabel();
      notify(err.translations || err.message, true);
      return false;
    }
  }

  return { button, backdrop, syncButtonLabel, setLocked, renderDivisionStrip, handleSwap, openModal };
}
