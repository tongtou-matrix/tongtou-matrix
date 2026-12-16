import { el, icon, t } from './api.js';

export const SEAT_SPECS = [
  { role: 'lead', accent: 'lead', short: ['主写席', 'Lead'], title: ['主写席 · 统筹/前端', 'Lead · Frontend'], hint: ['单席直答 + 统筹拆步/前端主写与三席盲审定盘', 'Direct chat + lead coordination, frontend edits & 3-seat convergence'] },
  { role: 'deputy_a', accent: 'deputy-a', short: ['审席 A', 'Deputy A'], title: ['审席 A · 架构复审', 'Deputy A · Arch'], hint: ['支持单席直答，亦可独立盲审排查架构与协议漏洞', 'Direct chat or independent architecture & protocol blind review'] },
  { role: 'deputy_b', accent: 'deputy-b', short: ['审席 B', 'Deputy B'], title: ['审席 B · 后端/安全', 'Deputy B · Backend & Sec'], hint: ['支持单席直答编写后端核心，亦可承担安全边界与竞态复审', 'Direct backend coding or independent security & race audit'] },
  { role: 'blade', accent: 'blade', short: ['扩展屏', 'Extension'], title: ['左下扩展屏 · 规划与独立终审', 'Left-Bottom Extension · Planning & Independent Audit'], hint: ['顶层方案首稿、复杂架构难题与发版安全终审按需唤起', 'On-demand top-level Plan, complex architecture & release security audit'] }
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
    title: ['三席连通性自检与协同握手', '3-Seat Live Handshake & Mesh Check'],
    prompt: ['请向右上、右下两位协同席位发起连通性握手，确认三席直通正常。', 'Perform a live handshake with your two teammate panes and confirm 3-seat mesh connectivity.']
  },
  {
    icon: 'git',
    title: ['牵头三席独立盲审与归零定盘', 'Lead 3-Seat Blind Review & Zero-Blocker Convergence'],
    prompt: ['请你牵头带着右上、右下组成三人小组，按一窗三屏工作流程对当前项目的核心架构与安全边界做一次独立盲审、交叉对质与归零定盘。', 'Lead all 3 seats through independent blind review, cross-examination, and zero-blocker convergence on this workspace.']
  },
  {
    icon: 'shield',
    title: ['当前工作区改动跨厂联合审查', 'Cross-Vendor Audit of Workspace Changes'],
    prompt: ['请三席协同审查当前工作区的未提交 Git 代码改动：排查逻辑缺陷、边界漏判与安全隐患，消解分歧后给出最终修改清单。', 'Work together across all 3 seats to review uncommitted Git changes for bugs, edge cases, and security risks.']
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
        el('h2', 'welcome-heading', ['单屏专注工作台 · 原生低延迟直连', 'Solo Focus Workbench · Native Direct Stream']),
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
      el('h2', 'welcome-heading', ['一窗三屏/扩展屏 · 工作台', '1-Window 3-Pane / Extension · Workbench']),
      el('p', 'welcome-manifesto', [
        '沟通透彻，逻辑通透 —— 以系统性协同弥补单一大模型能力短板；多模型盲审首轮全要素一次性提清、集中根因修平、单次闭合核验，层层抑制幻觉，杜绝多轮挤牙膏返工与额度浪费。',
        'Thorough communication, transparent logic — system-level orchestration that overcomes single-model blind spots; single-pass full-element blind review enumerates all blockers in Round 1, fixes root causes in one pass, and runs closure-only verification to eliminate multi-round drip-feeding and token waste.'
      ]),
      lineup.renderDivisionStrip(),
      cards));
}
