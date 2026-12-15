import { el, icon, localize, t } from './api.js';

export function renderGuideDrawer(container, ctx = null) {
  const stepCard = (num, title, desc) => el('div', 'drawer-card stack-xs',
    el('div', 'row-sm', el('span', 'step-num', num), el('strong', '', title)),
    el('p', 'muted small no-margin', desc));

  const btnRow = (label, desc) => el('div', 'list-row',
    el('strong', 'small', label),
    el('span', 'muted small', desc));

  const kbdRow = (keys, desc) => el('div', 'list-row',
    el('span', 'small', desc),
    el('div', 'row-sm', ...keys.map(k => el('kbd', 'kbd', k))));

  const demoBtn = el('button', 'btn-primary btn-sm', icon('play'), el('span', '', ['▷ 运行离线五步协同演示（免配 Key）', '▷ Run 5-Step Offline Convergence Demo']));
  demoBtn.type = 'button';
  demoBtn.onclick = () => {
    ctx?.drawer?.close?.();
    ctx?.runDemo?.();
  };

  container.replaceChildren(
    el('div', 'drawer-card row spread wrap',
      el('span', 'small', ['初次体验？免配任何密钥即可离线观看三席盲审与封存演示：', 'First time here? Preview 3-seat blind review & sealing offline:']),
      demoBtn),
    el('p', 'drawer-lead', [
      'Tongtou Matrix 单文件同时内置「一窗三屏可视化工作台 (tongtou web，默认固定 127.0.0.1:17788)」与「终端一窗三屏 (tongtou trio) + 12 项 CLI 工具」，操作直觉与 iTerm2 一窗三屏完全一致：单屏独立聊天与三人小组多向盲审天然集成在同一界面。',
      'Tongtou Matrix ships both the 1-Window 3-Pane browser IDE (127.0.0.1:17788) and terminal CLI (`tongtou trio`), integrating independent per-pane chat and 3-seat blind-review workflows in one clean view.'
    ]),
    el('div', 'drawer-section stack-sm',
      el('h3', '', ['极简操作：单聊与三人小组协同天然合一', 'Unified Direct Chat & 3-Seat Team Workflow']),
      stepCard('1',
        ['单独跟任意一席聊天（互不干扰、异步并行）', '1-on-1 Direct Chat in Any Pane (Async & Non-Blocking)'],
        ['直接在左屏、右上或右下分屏底部的 `❯` 输入框打字回车，就只跟这一席单独对话，其他两屏完全安静不耗额度；三屏可同时各自跑不同问题，互不卡死。',
         'Type in any pane’s `❯` prompt bar to talk strictly 1-on-1 with that model without disturbing or locking the other panes.']),
      stepCard('2',
        ['一句话唤醒三席互通、独立盲审与工作流归零', 'Zero-Switch A ↔ B ↔ C Mesh & Blind Review'],
        ['直接对主写席（或任意席）说“你和他俩打个招呼”或“你牵头带着他俩推进/审查这个任务”，底座自动通过 `tongtou peer` 零开关直通队友分屏：先发无选项中立题面让队友背靠背独立盲审，再当轮交叉核对直至分歧归零。',
         'Ask Lead (or any seat) to greet teammates or lead a 3-seat review/task: `tongtou peer` lights up teammate panes live for zero-spoiler blind review and same-turn conflict resolution.']),
      stepCard('3',
        ['+1 第 4 屏 Claude 刀刃 · 按步清屏省额度', '+1 4th Claude Blade · Slice Context Hygiene'],
        ['点顶部“+1 第4屏”按需唤起 Claude（严格区分 AGY 内置 Claude 与官方独立订阅 Claude）做顶层 Plan 或发版安全终审；任意分屏输入 `/clear` 即可 0 Token 秒清该屏上下文。',
         'Toggle `+1 Blade` on demand for top-level Claude Plans or cold-eye audits; type `/clear` in any pane for an instant 0-token context reset.'])),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['顶栏与分屏按钮速查', 'Toolbar & Pane Controls']),
      btnRow(['📁 项目名 (含改动数)', '📁 Project (Dirty Count)'], ['点击可视化浏览绑定本窗项目目录、查看实时 Git Diff 或一键撤销单文件修改', 'Pick project folder visually, inspect live Git diff, or discard file edits']),
      btnRow(['✎ 可写 / 🔒 只读', '✎ Writable / 🔒 Read-Only'], ['控制是否允许本机 CLI 修改项目文件（多席并发盲审时自动锁定单写手防撞车；云端出站永久自动脱敏密钥）', 'Toggle workspace file edits (peer blind reviews always run read-only; cloud outbound secrets are always scrubbed)']),
      btnRow(['🧩 大任务分步', '🧩 Decompose'], ['将复杂大工程拆分为 3–5 个顺序子步骤逐刀收口推进，自动清屏副席防额度膨胀', 'Decompose large tasks into 3–5 sequential slices with automatic deputy resets']),
      btnRow(['🛡 封存证明 / ⬇ 导出 .md', '🛡 Seal / ⬇ Export .md'], ['任务完成后加盖本机 Ed25519 防篡改数字封条，或一键导出完整 Markdown 纪要', 'Stamp local Ed25519 tamper-evident seal or export full Markdown transcript']),
      btnRow(['@ 附加源码文件（分屏输入栏）', '@ Attach Files (Pane Input)'], ['在任意分屏输入框右侧点 `@` 即可精确勾选项目内文件喂给当前席位', 'Click `@` inside any pane prompt bar to attach workspace files'])),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['高效快捷键', 'Keyboard Shortcuts']),
      kbdRow(['⌘', 'K'], ['唤出全局命令面板（秒切模式、主题、模型、功能）', 'Open global Command Palette']),
      kbdRow(['control', 'T'], ['在浏览器新标签页打开独立并行窗口（继承当前单屏/三屏模式）', 'Open an independent parallel workbench tab']),
      kbdRow(['⌘', '/'], ['随时打开 / 关闭本快速指南抽屉', 'Toggle this Quick Guide drawer']),
      kbdRow(['⌘', 'B'], ['折叠 / 重新展开左侧边栏（折叠后左上角亦会出现“侧栏”按钮）', 'Collapse / Expand left sidebar']),
      kbdRow(['⌘', '+ / - / 0'], ['单独缩放当前鼠标点击席位面板的字体大小（⌘0 复位）', 'Zoom font size of the focused pane (⌘0 reset)']),
      kbdRow(['↑ / ↓'], ['在当前分屏输入框调出上一条 / 下一条历史指令', 'Recall previous / next command in the active pane input']),
      kbdRow(['Enter'], ['向当前所在分屏发送指令（Shift+Enter 换行；输 /clear 秒清本屏）', 'Send prompt to the focused pane (Shift+Enter for newline; /clear resets pane)']),
      kbdRow(['Esc'], ['退出单席放大精读 / 关闭抽屉或命令面板', 'Unzoom pane / Close drawer or palette'])),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['配套终端 CLI 常用命令（同一个 tongtou 二进制）', 'Companion Terminal CLI Commands']),
      el('pre', 'code-block small',
        'tongtou --help                        # 查看全部 13 项 CLI 子命令说明\n' +
        'tongtou web --open --locale zh-CN     # 启动本机 17788 可视化一窗三屏\n' +
        'tongtou trio                          # 启动终端 tmux 版一窗三屏 (AGY+Grok+Codex)\n' +
        'tongtou demo                          # 60 秒离线四项密码学与防自审自证\n' +
        'tongtou seats                         # 只读扫描本机 5 大 CLI 与 10 大 API 预设\n' +
        'tongtou redact --file note.txt        # 终端脱敏过滤密钥与本机私有路径\n' +
        'tongtou pack --artifact f --out DIR   # 终端签发 Ed25519 V2 证据包\n' +
        'tongtou verify --dir DIR ...          # 终端离线验真证据包\n' +
        'tongtou observe                       # 校验 ~/.tongtou SHA-256 审计哈希链\n' +
        'tongtou mcp                           # 启动只读 stdio MCP 接入 Claude/Codex/Cursor'))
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
