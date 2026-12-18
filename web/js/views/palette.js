import { buildNewTabHref } from '../api.js';
import { closeOverlay, el, icon, openModal } from '../dom.js';
import { localize, t } from '../i18n.js';
import { exportThreadMarkdown } from '../utils/export.js';

export function openCommandPalette(store, { streamCtrl, autoCtrl, onOpenDrawer }) {
  const commands = [
    { icon: 'plus', label: ['新建对话', 'New conversation'], kw: 'new thread chat', run: () => store.startNewThread() },
    { icon: 'sliders', label: ['打开模型与订阅', 'Open Models & Keys'], kw: 'models keys api cli provider', run: () => onOpenDrawer('models') },
    { icon: 'folder', label: ['切换项目目录 / Git Diff', 'Workspace & Git Diff'], kw: 'workspace folder git diff', run: () => onOpenDrawer('workspace') },
    { icon: 'shield', label: ['防篡改与审计', 'Trust & Audit'], kw: 'seal verify mcp audit', run: () => onOpenDrawer('trust') },
    { icon: 'play', label: ['运行 2 席离线演示', 'Run offline demo'], kw: 'demo offline simulate', run: () => streamCtrl.runOfflineDemo() },
    { icon: 'shield', label: ['切换受控自主模式', 'Toggle autonomous mode'], kw: 'autonomous watchdog', run: () => autoCtrl.promptToggle() },
    { icon: 'shield', label: ['封存当前结论 (Ed25519)', 'Seal current run'], kw: 'seal proof', run: () => streamCtrl.sealCurrentRun() },
    { icon: 'download', label: ['导出 Markdown', 'Export Markdown'], kw: 'export md download', run: () => exportThreadMarkdown(store.state.activeThread) },
    { icon: 'external', label: ['新开独立标签页', 'Open new tab'], kw: 'tab window', run: () => window.open(buildNewTabHref(), '_blank', 'noopener') },
    { icon: 'sun', label: ['切换主题：极简亮色', 'Theme: Light'], kw: 'theme light', run: () => store.applyTheme('light') },
    { icon: 'moon', label: ['切换主题：黑曜暗色', 'Theme: Dark'], kw: 'theme dark', run: () => store.applyTheme('dark') },
    { icon: 'palette', label: ['切换主题：莫兰迪', 'Theme: Morandi'], kw: 'theme morandi', run: () => store.applyTheme('morandi') },
    { icon: 'sliders', label: ['重新运行首次配置引导', 'Re-run setup wizard'], kw: 'onboarding setup', run: () => store.setView('onboarding') },
    { icon: 'help', label: ['帮助与快捷键', 'Help & shortcuts'], kw: 'help guide shortcuts', run: () => onOpenDrawer('guide') }
  ];

  const input = el('input', 'palette-input');
  input.type = 'text';
  localize(input, 'placeholder', ['输入命令或搜索…', 'Type a command…']);
  const list = el('div', 'palette-list');
  let activeIdx = 0;
  let filtered = commands;

  const render = () => {
    const q = input.value.trim().toLowerCase();
    filtered = q ? commands.filter(c => `${c.label[0]} ${c.label[1]} ${c.kw}`.toLowerCase().includes(q)) : commands;
    activeIdx = Math.max(0, Math.min(activeIdx, filtered.length - 1));
    if (!filtered.length) {
      list.replaceChildren(el('div', 'text-sm text-muted picker-section-title', t('无匹配命令', 'No matching commands')));
      return;
    }
    list.replaceChildren(...filtered.map((c, i) => {
      const b = el('button', 'menu-item' + (i === activeIdx ? ' is-active' : ''),
        icon(c.icon, 'icon-sm'),
        el('span', 'flex-1', c.label));
      b.type = 'button';
      b.onclick = () => { closeOverlay(); c.run(); };
      return b;
    }));
  };

  input.oninput = () => { activeIdx = 0; render(); };
  input.onkeydown = e => {
    if (e.key === 'ArrowDown') { e.preventDefault(); activeIdx = (activeIdx + 1) % Math.max(1, filtered.length); render(); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); activeIdx = (activeIdx - 1 + filtered.length) % Math.max(1, filtered.length); render(); }
    else if (e.key === 'Enter' && filtered[activeIdx]) { e.preventDefault(); closeOverlay(); filtered[activeIdx].run(); }
  };

  render();
  openModal({
    body: el('div', '',
      el('div', 'palette-input-wrap', icon('search'), input),
      list),
    className: 'palette-modal'
  });
  setTimeout(() => input.focus(), 20);
}
