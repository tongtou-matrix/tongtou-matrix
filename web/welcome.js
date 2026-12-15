import { el, icon, t } from './api.js';

export const SEAT_SPECS = [
  { role: 'lead', accent: 'lead', short: ['主写席', 'Lead'], title: ['主写席 · Lead', 'Lead'], hint: ['单聊直答 + 牵头联动三席盲审定盘', 'Direct chat + lead 3-seat blind review & convergence'] },
  { role: 'deputy_a', accent: 'deputy-a', short: ['审席 A', 'Deputy A'], title: ['审席 A · 架构边界', 'Deputy A · Arch'], hint: ['可单独直聊，亦可接主写席直通盲审与质询', 'Direct chat or live peer blind review & critique'] },
  { role: 'deputy_b', accent: 'deputy-b', short: ['审席 B', 'Deputy B'], title: ['审席 B · 编码安全', 'Deputy B · Code & Sec'], hint: ['可单独直聊写码，亦可接跨席盲审与安全核验', 'Direct coding chat or live peer blind review & audit'] },
  { role: 'blade', accent: 'blade', short: ['第 4 屏', '4th Blade'], title: ['第 4 刀刃 · 冷眼专席', '4th Blade'], hint: ['顶层 Plan 与发版前冷眼安全终审专席', 'Top-level architecture plan & cold-eye release blade'] }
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
    title: ['三席打招呼与直通连通性自检', '3-Seat Live Greeting & Mesh Check'],
    prompt: ['你和右上、右下两位搭档打个招呼，确认三席直通正常。', 'Say hello to your two teammate panes and confirm live 3-seat mesh connectivity.']
  },
  {
    icon: 'git',
    title: ['牵头三席独立盲审与归零定盘', 'Lead 3-Seat Blind Review & Zero-Blocker Convergence'],
    prompt: ['请你牵头带着右上、右下组成三人小组，按一窗三屏工作流程对当前项目的核心架构与安全边界做一次独立盲审、交叉对质与归零定盘。', 'Lead all 3 seats through independent blind review, cross-examination, and zero-blocker convergence on this workspace.']
  },
  {
    icon: 'shield',
    title: ['当前工作区改动跨厂联合挑刺', 'Cross-Vendor Audit of Workspace Changes'],
    prompt: ['你们三一起检查当前工作区的未提交 Git 代码改动：查逻辑缺陷、边界漏判与安全隐患，消解分歧后给出最终修改清单。', 'Work together across all 3 seats to review uncommitted Git changes for bugs, edge cases, and security risks.']
  }
];

export function renderPaneWelcome({ role, mode, ctx, seatConfig, lineup, paneUI, fillLeadInput }) {
  const spec = SEAT_SPECS.find(s => s.role === role);
  if (role !== 'lead') {
    paneUI[role].stream.replaceChildren(
      el('div', 'pane-empty is-compact',
        el('span', 'role-dot role-' + spec.accent),
        el('div', 'pane-empty-title', spec.title),
        el('p', 'pane-empty-hint', spec.hint)));
    return;
  }
  const cliCount = new Set(
    ctx.models
      .filter(m => m.group === 'cli' && m.ready)
      .map(m => (m.name === 'agy-claude' ? 'agy' : m.name))
  ).size;
  const totalCount = ctx.models.filter(m => m.group !== 'simulated' && m.name !== 'agy-claude').length;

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
      chip.onclick = () => fillLeadInput(t(...sc.prompt));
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
        el('h2', 'welcome-heading', ['单屏专注工作台 · 原汁原味极速直连', 'Solo Focus Workbench · Authentic Direct Stream']),
        el('p', 'pane-empty-hint', [
          '直连单一模型极速问答与编码；需要跨厂交叉盲审与三人小组协同推进时，点击顶部「⊞ 一窗三屏」即可无缝切换。',
          'Direct single-model low-latency stream; switch to "⊞ 3-Pane Trio" anytime for cross-vendor blind review & team workflow.'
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
    chip.onclick = () => fillLeadInput(t(...wf.prompt));
    cards.append(chip);
  }
  paneUI.lead.stream.replaceChildren(
    el('div', 'lead-welcome',
      el('div', 'hero-frame', heroImg),
      el('div', 'welcome-pill',
        icon('shield'),
        el('span', '', [
          `${cliCount} 个本机 CLI 已就绪 · ${totalCount} 款国内外模型 · 单聊与三席协同天然合一`,
          `${cliCount} Local CLIs Ready · ${totalCount} Models · Unified Direct Chat & 3-Seat Mesh`
        ])),
      el('h2', 'welcome-heading', ['一窗三屏 · 多人多向通信与交叉盲审工作台', '1-Window 3-Pane · Multi-Directional & Cross-Vendor Blind-Review IDE']),
      el('p', 'welcome-manifesto', [
        '沟通透彻，逻辑通透 —— 以系统性协同弥补单一大模型能力短板；多模型盲审交叉验证，层层抑制幻觉、动态校准方向不跑偏，高自动化归零闭环，大幅减少返工与额度浪费。',
        'Thorough communication, transparent logic — system-level orchestration that overcomes single-model blind spots; cross-vendor blind review suppresses hallucinations and dynamically keeps execution on course, cutting rework and token waste.'
      ]),
      lineup.renderDivisionStrip(),
      cards));
}
