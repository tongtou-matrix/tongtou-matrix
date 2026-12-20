import { el, icon, localize } from './api.js';

export const SEAT_SPECS = [
  { role: 'lead', accent: 'lead', short: ['主写席', 'Lead'], title: ['主写席 · 统筹/前端', 'Lead · Frontend'], hint: ['单席直答 + 统筹拆步/前端主写与三席盲审定盘', 'Direct chat + lead coordination, frontend edits & 3-seat convergence'] },
  { role: 'deputy_a', accent: 'deputy-a', short: ['审席 A', 'Deputy A'], title: ['审席 A · 架构复审', 'Deputy A · Arch'], hint: ['支持单席直答，亦可独立盲审排查架构与协议漏洞', 'Direct chat or independent architecture & protocol blind review'] },
  { role: 'deputy_b', accent: 'deputy-b', short: ['审席 B', 'Deputy B'], title: ['审席 B · 后端/安全', 'Deputy B · Backend & Sec'], hint: ['支持单席直答编写后端核心，亦可承担安全边界与竞态复审', 'Direct backend coding or independent security & race audit'] },
  { role: 'blade', accent: 'blade', short: ['扩展屏', 'Extension'], title: ['左下扩展屏 · 规划与独立终审', 'Left-Bottom Extension · Planning & Independent Audit'], hint: ['顶层方案首稿、复杂架构难题与发版安全终审按需唤起', 'On-demand top-level Plan, complex architecture & release security audit'] }
];

const DISMISSED_KEY = 'tongtou.onboarding_dismissed';
let dismissed = false;
try { dismissed = localStorage.getItem(DISMISSED_KEY) === '1'; } catch {}

export function renderPaneWelcome({ role, mode, lineup, paneUI, focusLeadInput }) {
  const spec = SEAT_SPECS.find(s => s.role === role);
  const stream = paneUI[role].stream;
  if (role !== 'lead') {
    stream.replaceChildren(
      el('div', 'pane-empty is-compact',
        el('span', 'role-dot role-' + spec.accent),
        el('div', 'pane-empty-title', spec.title),
        el('p', 'pane-empty-hint', spec.hint)));
    return;
  }
  if (dismissed) {
    stream.replaceChildren();
    return;
  }

  const choose = el('button', 'btn-ghost btn-sm', ['选择阵容', 'Choose Lineup']);
  choose.type = 'button';
  choose.onclick = lineup.openModal;

  const run = el('button', 'btn-ghost btn-sm', ['运行任务', 'Run Task']);
  run.type = 'button';
  run.onclick = focusLeadInput;

  const dismiss = el('button', 'icon-btn', icon('x'));
  dismiss.type = 'button';
  const dismissLabel = ['关闭入门指南', 'Dismiss Getting Started'];
  localize(dismiss, 'title', dismissLabel);
  localize(dismiss, 'aria-label', dismissLabel);
  dismiss.onclick = () => {
    dismissed = true;
    try { localStorage.setItem(DISMISSED_KEY, '1'); } catch {}
    stream.replaceChildren();
    focusLeadInput();
  };

  const reviewHint = mode === 'solo'
    ? ['切换到一窗三屏，邀请不同厂商的模型独立复核。检查票决后点击「封存证明」。', 'Switch to 3-Pane Trio for independent reviews by different vendors. Check the votes, then choose Seal Proof.']
    : ['邀请不同厂商的模型独立复核。检查票决后点击「封存证明」。', 'Ask models from different vendors for independent reviews. Check the votes, then choose Seal Proof.'];
  stream.replaceChildren(
    el('div', mode === 'solo' ? 'solo-welcome' : 'lead-welcome',
      el('div', 'welcome-header', el('h2', 'welcome-heading', ['快速上手', 'Getting Started']), dismiss),
      el('ol', 'welcome-steps',
        el('li', '', choose,
          el('p', 'pane-empty-hint', ['为各席选择已就绪的模型。', 'Select a ready model for each seat.'])),
        el('li', '', run,
          el('p', 'pane-empty-hint', ['在主写席输入任务并发送。', 'Enter and send a task in the Lead pane.'])),
        el('li', '',
          el('strong', 'welcome-step-title', ['跨厂复核与封存', 'Cross-Vendor Review & Seal']),
          el('p', 'pane-empty-hint', reviewHint)))));
}
