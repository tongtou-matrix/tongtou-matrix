import { el, icon, localize } from './api.js';

export const SEAT_SPECS = [
  { role: 'lead', accent: 'lead', short: ['主写席', 'Lead'], title: ['主写席 · 统筹/前端', 'Lead · Frontend'], hint: ['单席直答 + 统筹拆步/前端主写与三席盲审定盘', 'Direct chat + lead coordination, frontend edits & 3-seat convergence'] },
  { role: 'deputy_a', accent: 'a', short: ['审席 A', 'Critic A'], title: ['右上席 · 架构与边界复审', 'Right-Top · Architecture & Boundary'], hint: ['异源跨厂独立盲审 · 架构缺陷/协议边界交叉质询', 'Cross-vendor blind critique on architecture & protocol boundaries'] },
  { role: 'deputy_b', accent: 'b', short: ['审席 B', 'Reviewer B'], title: ['右下席 · 后端主写与安全复审', 'Right-Bottom · Backend Writer & Security'], hint: ['本机 CLI 可后端主写 + 安全竞态复审；云端 API 自动锁定只读', 'Backend core/race writer + security audit via CLI; read-only via cloud API'] },
  { role: 'blade', accent: 'blade', short: ['扩展屏', 'Extension'], title: ['左下扩展屏 · 规划与独立终审', 'Left-Bottom Extension · Planning & Independent Audit'], hint: ['顶层方案首稿、复杂架构难题与发版安全终审按需唤起', 'On-demand top-level Plan, complex architecture & release security audit'] }
];

const DISMISSED_KEY = 'tongtou.onboarding_dismissed';
let dismissed = false;
try { dismissed = localStorage.getItem(DISMISSED_KEY) === '1'; } catch {}

export function heroSrcForTheme(theme) {
  if (theme === 'light') return '/hero-light.jpg';
  if (theme === 'morandi') return '/hero-morandi.jpg';
  return '/hero.jpg';
}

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

  const theme = document.documentElement.dataset.theme || 'dark';
  const hero = mode !== 'solo'
    ? el('div', 'hero-frame', Object.assign(el('img', 'hero-prism'), { src: heroSrcForTheme(theme), alt: '' }))
    : null;

  if (dismissed) {
    if (hero) {
      stream.replaceChildren(el('div', 'lead-welcome is-hero-only', hero));
    } else {
      stream.replaceChildren();
    }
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
    renderPaneWelcome({ role, mode, lineup, paneUI, focusLeadInput });
    focusLeadInput();
  };

  const reviewHint = mode === 'solo'
    ? ['单席直聊不计独立评审票。切换到一窗三屏，邀请不同厂商的模型独立复核。检查票决后点击「封存证明」。', 'Solo chat casts no independent review vote. Switch to 3-Pane Trio for independent reviews by different vendors. Check the votes, then choose Seal Proof.']
    : ['邀请不同厂商的模型独立复核。检查票决后点击「封存证明」。', 'Ask models from different vendors for independent reviews. Check the votes, then choose Seal Proof.'];

  const guide = el('div', 'welcome-card',
    el('div', 'welcome-header', el('h2', 'welcome-heading', ['快速上手', 'Getting Started']), dismiss),
    el('ol', 'welcome-steps',
      el('li', '', choose,
        el('p', 'pane-empty-hint', ['只装了一家？在入门向导选择单席直聊。', 'Only one CLI? Choose solo chat in Setup.'])),
      el('li', '', run,
        el('p', 'pane-empty-hint', ['在主写席输入任务并发送。', 'Enter and send a task in the Lead pane.'])),
      el('li', '',
        el('strong', 'welcome-step-title', ['跨厂复核与封存', 'Cross-Vendor Review & Seal']),
        el('p', 'pane-empty-hint', reviewHint))));

  stream.replaceChildren(
    el('div', mode === 'solo' ? 'solo-welcome' : 'lead-welcome', hero, guide));
}
