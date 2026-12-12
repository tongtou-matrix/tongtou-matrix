import { api, el, icon, localize, setLanguage, t } from './api.js';
import { workbench } from './workbench.js';
import { evidence } from './evidence.js';
import { history } from './history.js';
import { connect } from './connect.js';

const find = id => document.getElementById(id);
const pages = [
  ['workbench', 'workbench', ['工作台', 'Workbench'], workbench],
  ['evidence', 'box', ['证据', 'Evidence'], evidence],
  ['history', 'history', ['记录', 'History & Audit'], history],
  ['connect', 'plug', ['连接', 'Models & MCP'], connect]
];
const states = {
  idle: ['空闲', 'Idle'],
  simulated: ['演练', 'Simulated'],
  local: ['本机 Ollama', 'Local Ollama'],
  metered: ['计量出站已武装', 'Metered Armed']
};

function status(value) {
  const badge = find('status');
  badge.dataset.state = value;
  badge.replaceChildren(el('span', '', states[value]));
}

function chooseTheme(theme) {
  document.documentElement.dataset.theme = theme;
  const button = find('theme');
  const dark = theme === 'dark';
  const label = dark ? ['切换到亮色', 'Use light theme'] : ['切换到暗色', 'Use dark theme'];
  localize(button, 'aria-label', label);
  localize(button, 'title', label);
  button.replaceChildren(icon(dark ? 'sun' : 'moon'));
  button.onclick = () => chooseTheme(dark ? 'light' : 'dark');
}

function navigate(name) {
  find('toast').hidden = true;
  for (const button of document.querySelectorAll('nav button')) {
    const selected = button.dataset.page === name;
    find(button.dataset.page).hidden = !selected;
    if (selected) button.setAttribute('aria-current', 'page');
    else button.removeAttribute('aria-current');
  }
  window.scrollTo(0, 0);
}

async function readState() {
  const [history, snapshot] = await Promise.all([
    api('/history'), api('/snapshot').catch(error => ({ error }))
  ]);
  // A broken journal can make the snapshot fail. Show the failed chain explicitly.
  if (snapshot.error && history.audit.valid) throw snapshot.error;
  return { history, snapshot };
}

const subscriptions = [];
let revision = 0;
async function refresh() {
  const current = ++revision;
  const state = await readState();
  if (current !== revision) return;
  Object.assign(ctx, state);
  subscriptions.forEach(update => update());
}
const ctx = { status, refresh };

function mount(nav, [name, glyph, label, initialize]) {
  const button = el('button', '', icon(glyph), label);
  button.dataset.page = name;
  button.setAttribute('aria-controls', name);
  button.onclick = () => navigate(name);
  nav.append(button);
  const section = find(name);
  const update = initialize(section, ctx);
  if (update) subscriptions.push(update);
}

// A fine, local line drawing. Each curve is an interpolation between the two outer ribbons.
function ribbon() {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 460 144');
  svg.setAttribute('aria-hidden', 'true');
  for (let i = 0; i <= 32; i++) {
    const curve = document.createElementNS(svg.namespaceURI, 'path');
    const k = i / 32;
    curve.setAttribute('d', `M0 90 C80 ${135 - 100*k} 110 ${-30 + 235*k} 218 ${75 + 10*k}
      S350 ${175 - 200*k} 460 ${16 + 95*k}`);
    curve.setAttribute('stroke', `hsl(${203 + k*64} 94% 70%)`);
    svg.append(curve);
  }
  return svg;
}

async function start() {
  const nav = document.querySelector('nav');
  localize(nav, 'aria-label', ['工作区', 'Workspaces']);
  localize(find('locale'), 'aria-label', ['切换到英文', 'Switch to Chinese']);
  find('locale').onclick = () => setLanguage(t('en', 'zh-CN'));
  chooseTheme('dark');
  const [catalog, state] = await Promise.all([api('/catalog'), readState()]);
  Object.assign(ctx, state, { catalog });
  setLanguage(ctx.snapshot.locale || 'en');
  find('version').textContent = ctx.snapshot.version || '—';
  pages.forEach(page => mount(nav, page));
  const heading = document.querySelector('#workbench h1');
  const intro = el('div', 'intro', ribbon());
  heading.replaceWith(intro);
  intro.append(heading, el('p', 'muted', [
    '运行前，先核对脱敏后的内容、目标主机与费用。',
    'Review the sanitized prompt, destination and cost before running.'
  ]));
  navigate('workbench');
}

start().catch(error => {
  const box = find('error');
  box.append(el('span', '', error.translations || error.message));
  box.hidden = false;
});
