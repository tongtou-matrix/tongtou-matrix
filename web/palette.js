import { el, icon, localize, t } from './api.js';

export function renderGuideDrawer(container) {
  const stepCard = (num, title, desc) => el('div', 'drawer-card stack-xs',
    el('div', 'row-sm', el('span', 'step-num', num), el('strong', '', title)),
    el('p', 'muted small no-margin', desc));

  const kbdRow = (keys, desc) => el('div', 'list-row',
    el('span', 'small', desc),
    el('div', 'row-sm', ...keys.map(k => el('kbd', 'kbd', k))));

  container.replaceChildren(
    el('p', 'drawer-lead', [
      'Tongtou Matrix 把终端里最强大的“一窗三屏跨厂商交叉盲审”变成了零门槛的可视化工作台。',
      'Tongtou Matrix brings 1-Window 3-Pane cross-vendor collaborative review into a zero-friction visual IDE.'
    ]),
    el('div', 'drawer-section stack-sm',
      el('h3', '', ['30 秒上手一窗三屏', 'How 1-Window 3-Pane Works']),
      stepCard('1',
        ['左席主写 · 右上/右下双盲挑刺', 'Left Lead Drafts · Right Pair Blind-Reviews'],
        ['左屏负责主方案与最终综合（如 AGY），右上审架构边界（如 Grok），右下审安全落地（如 Codex）。三家不同厂商同时作答，彻底消灭单一模型幻觉与自审盲区。',
         'Left Lead drafts the core solution while Right-Top and Right-Bottom independently review architecture and security across distinct vendors.']),
      stepCard('2',
        ['16 大国内外模型随切随用（免重复配 Key）', '16 Global & Domestic Models Ready'],
        ['已安装的本机官方 CLI（AGY / Grok / Codex / Claude / Gemini）直接复用现有订阅；DeepSeek、通义千问、Kimi、智谱、MiniMax、豆包等 10 家 API 支持面板内即填即跑，若缺少某 CLI 可一键复制官方命令安装并点“重新检测”。',
         'Installed local CLIs work out of the box with zero extra keys; 10 built-in APIs can be enabled in memory in 2 seconds.']),
      stepCard('3',
        ['好钢用在刀刃：+1 第 4 屏 · 一键综合 · 防篡改封条', '+1 4th Blade · Synthesize · Ed25519 Seal'],
        ['遇到重大架构或安全难题时点顶部“+1 第4屏”唤出专席冷眼把关；跑完点“三席综合”合并一致结论，点“封存证明”加盖本机 Ed25519 数字封条。',
         'Summon the 4th Challenger Blade for high-stakes architecture, click Synthesize to merge consensus, and Seal Proof locally.'])),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['高效快捷键', 'Keyboard Shortcuts']),
      kbdRow(['⌘', 'K'], ['唤出全局命令面板（秒切模式、主题、模型、功能）', 'Open global Command Palette']),
      kbdRow(['⌘', 'B'], ['折叠 / 重新展开左侧边栏', 'Collapse / Expand left sidebar']),
      kbdRow(['⌘', '+ / - / 0'], ['单独缩放当前鼠标点击席位面板的字体大小（⌘0 复位）', 'Zoom font size of the focused pane (⌘0 reset)']),
      kbdRow(['↑ / ↓'], ['在底部指令栏调出上一条 / 下一条历史发送命令', 'Recall previous / next command in composer']),
      kbdRow(['Enter'], ['向当前选中席位并发发送指令', 'Send prompt to active seats']),
      kbdRow(['Shift', 'Enter'], ['输入框内换行', 'Insert newline in composer']),
      kbdRow(['Esc'], ['退出单屏放大 / 关闭抽屉或命令面板', 'Unzoom pane / Close drawer or palette']))
  );
}

export function createCommandPalette(getCommands) {
  const backdrop = el('div', 'palette-backdrop');
  backdrop.hidden = true;
  const search = el('input', 'palette-input');
  search.type = 'text';
  localize(search, 'placeholder', ['输入命令、模型、布局或主题（↑↓ 选择，Enter 执行）…', 'Type a command, model, layout or theme…']);
  const list = el('div', 'palette-list');
  const modal = el('div', 'palette-modal',
    el('div', 'palette-head', icon('search'), search, el('kbd', 'kbd', 'ESC')),
    list);
  backdrop.append(modal);
  document.body.append(backdrop);

  let visible = [];
  let activeIdx = 0;

  const close = () => { backdrop.hidden = true; };
  const runSelected = () => {
    const item = visible[activeIdx];
    if (!item) return;
    close();
    item.run();
  };

  function render() {
    const q = search.value.trim().toLowerCase();
    const all = getCommands();
    visible = all.filter(cmd => {
      if (!q) return true;
      const hay = `${t(...cmd.label)} ${cmd.keywords || ''}`.toLowerCase();
      return hay.includes(q);
    });
    if (activeIdx >= visible.length) activeIdx = 0;
    if (!visible.length) {
      list.replaceChildren(el('div', 'palette-empty', ['没有匹配的命令', 'No matching commands']));
      return;
    }
    list.replaceChildren(...visible.map((cmd, idx) => {
      const row = el('button', 'palette-item' + (idx === activeIdx ? ' is-active' : ''),
        icon(cmd.icon || 'zap'),
        el('span', 'palette-item-label', cmd.label),
        cmd.badge ? el('span', 'palette-badge', cmd.badge) : null);
      row.type = 'button';
      row.onmouseenter = () => {
        activeIdx = idx;
        for (const [i, child] of [...list.children].entries()) {
          child.classList.toggle('is-active', i === activeIdx);
        }
      };
      row.onclick = () => {
        activeIdx = idx;
        runSelected();
      };
      return row;
    }));
  }

  const open = () => {
    backdrop.hidden = false;
    search.value = '';
    activeIdx = 0;
    render();
    setTimeout(() => search.focus(), 10);
  };

  backdrop.onclick = e => { if (e.target === backdrop) close(); };
  search.oninput = () => { activeIdx = 0; render(); };
  search.onkeydown = e => {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      if (visible.length) activeIdx = (activeIdx + 1) % visible.length;
      render();
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      if (visible.length) activeIdx = (activeIdx - 1 + visible.length) % visible.length;
      render();
    } else if (e.key === 'Enter') {
      e.preventDefault();
      runSelected();
    } else if (e.key === 'Escape') {
      e.preventDefault();
      close();
    }
  };

  window.addEventListener('keydown', e => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      if (backdrop.hidden) open();
      else close();
    }
  });

  return { open, close, isOpen: () => !backdrop.hidden };
}
