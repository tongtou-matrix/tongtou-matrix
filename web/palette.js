import { el, icon, localize, t } from './api.js';

export function renderGuideDrawer(container) {
  const stepCard = (num, title, desc) => el('div', 'drawer-card stack-xs',
    el('div', 'row-sm', el('span', 'step-num', num), el('strong', '', title)),
    el('p', 'muted small no-margin', desc));

  const btnRow = (label, desc) => el('div', 'list-row',
    el('strong', 'small', label),
    el('span', 'muted small', desc));

  const kbdRow = (keys, desc) => el('div', 'list-row',
    el('span', 'small', desc),
    el('div', 'row-sm', ...keys.map(k => el('kbd', 'kbd', k))));

  container.replaceChildren(
    el('p', 'drawer-lead', [
      'Tongtou Matrix 单文件同时内置「一窗三屏可视化工作台 (tongtou web，默认固定 127.0.0.1:17788)」与「12 项终端 CLI 命令行工具」，共享 ~/.tongtou 加密会话库、SHA-256 审计哈希链与 Ed25519 数字封条。',
      'Tongtou Matrix ships both the 1-Window 3-Pane loopback workbench (default 127.0.0.1:17788) and a 12-command terminal CLI in one binary, sharing ~/.tongtou encrypted transcripts, SHA-256 audit chains, and Ed25519 seals.'
    ]),
    el('div', 'drawer-section stack-sm',
      el('h3', '', ['五步严谨协同闭环（① 规划 › ② 互审 › ③ 定盘 › ④ 验真 › ⑤ 封存）', '5-Step Collaborative Verification Loop']),
      stepCard('1',
        ['① 双轨输入 · 底部全员广播 + 每屏独立直聊（多屏异步并行不互锁）', '① Dual Input · Master Broadcast + Per-Pane Direct Chat (Async)'],
        ['底部总控栏一键向三屏齐发盲审；同时每个分屏底部自带 24px 独立直聊条，指哪打哪、各屏完全异步并行（左席慢跑写代码时，右上 Grok / 右下 Codex 随时可独立发问查资料，互不卡死）。每个席位独立选「厂商 → 型号 → 档位」，第 2 轮起自动命中 95%+ 热会话缓存。',
         'Use the bottom Master Bar to broadcast across all panes at once, or type directly inside any pane footer for independent async chat without blocking other running panes.']),
      stepCard('2',
        ['② 互审 › ③ 定盘 › ④ 验真（零异议 ACCEPT 签批）', '② Review › ③ Converge › ④ Verify (Zero-Blocker Vote)'],
        ['点顶部“互审定盘”（或提前打开底部“自动定盘”），各席自动交叉挑刺漏洞、由主写席消解分歧生成带 sha256_16 指纹的综合稿，并由全体席位逐一验真表决 ACCEPT (blockers=0)。单条消息亦可点“⇄ 转交他席”点对点派工。',
         'Click Converge (or toggle Auto-Converge) to run all-to-all peer critique, Caliber-A sha256_16 synthesis, and all-seat ACCEPT (blockers=0) sign-off. Use ⇄ Handoff on any turn for point-to-point routing.']),
      stepCard('3',
        ['+1 第 4 屏（区分 AGY内置Claude 与 官方独立Claude）· 分步拆刀与收口清屏', '+1 4th Blade (AGY Built-in vs Official Claude) · Step Decompose'],
        ['点“+1 第4屏”默认选用【Claude (AGY 内置额度) · Sonnet 5.5】（直接用 AGY 自带配额，好钢用在刀刃）；若用户有独立 Anthropic 订阅，也可切为【Claude Code (官方独立订阅)】，两通道严格区分绝不混淆。每步收口自动清屏两审席(/new)，主写席满 60% 自动压缩。',
         'The 4th Blade defaults to Claude (AGY Built-in Quota · Sonnet 5.5) while keeping Claude Code (Official Standalone Subscription) as a distinct choice. Closing each slice resets deputies (/new) and compacts Lead at >=60%.'])),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['界面按钮速查表', 'Button Cheat Sheet']),
      btnRow(['⚡ 互审定盘', '⚡ Converge'], ['自动执行：② 各席互相挑刺 → ③ 主写席归零定盘 → ④ 全席 ACCEPT 验真 → 收口清屏副席', 'Run peer critique → synthesis → ACCEPT vote → reset deputies']),
      btnRow(['🧩 大任务分步', '🧩 Decompose'], ['把大任务自动拆为 3–5 个顺序子步骤，逐刀推进、按步清屏副席并携带交接指纹续接', 'Split large tasks into 3–5 sequential slices with automatic handoffs']),
      btnRow(['✨ 仅合并', '✨ Quick Merge'], ['跳过互审辩论，直接由主写席把当前各屏发言汇总成一份结论（省时省额度）', 'Merge current pane replies directly without extra debate']),
      btnRow(['🛡 封存证明', '🛡 Seal Proof'], ['第 ⑤ 步：给当前决议加盖本机 Ed25519 数字封条（改 1 字节即验真失败）', 'Stamp local Ed25519 tamper-evident evidence pack']),
      btnRow(['⬇ 导出 .md', '⬇ Export .md'], ['把本轮全部席位发言、互审挑刺与最终定盘决议下载为 Markdown 报告', 'Download full multi-seat session & verdict as Markdown']),
      btnRow(['⇄ 转交他席 / ⏹', '⇄ Handoff / ⏹'], ['把某席输出点对点发给另一席复核；流式生成中点 ⏹ 可单独急停该席进程', 'Point-to-point seat handoff; click ⏹ to stop a single seat']),
      btnRow(['⚡ 自动定盘（底部）', '⚡ Auto-Converge'], ['开启后按一次发送即可全自动连跑“盲写 → 互审 → 定盘 → 验真”全流程', 'Automatically chain draft → critique → synthesis → vote on send']),
      btnRow(['+ @文件 / 附带改动', '+ @File / Git Diff'], ['安全附加项目内源码文件或当前未提交的 Git 代码改动供各席联合审查', 'Attach confined project files or live uncommitted Git diff']),
      btnRow(['🔒 只读安全 / 脱敏', '🔒 Read-Only / Redact'], ['默认锁定只读不改磁盘代码，并在发送前自动掩码 API 密钥、私钥与本机路径', 'Lock seats to read-only inspection and auto-mask secrets/paths']),
      btnRow(['⚡ 极速 / ⚖ 标准 / 🧠 深思', 'Speed Bar'], ['顶部一键统调全席推理深度档位；也可在各席标题栏单独微调型号与档位', 'Switch all seats between Fast / Standard / Deep reasoning effort'])),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['高效快捷键', 'Keyboard Shortcuts']),
      kbdRow(['⌘', 'K'], ['唤出全局命令面板（秒切模式、主题、模型、功能）', 'Open global Command Palette']),
      kbdRow(['control', 'T'], ['在浏览器新标签页打开独立并行窗口（继承当前单屏/三屏模式）', 'Open an independent parallel workbench tab']),
      kbdRow(['⌘', '/'], ['随时打开 / 关闭本快速指南抽屉', 'Toggle this Quick Guide drawer']),
      kbdRow(['⌘', 'B'], ['折叠 / 重新展开左侧边栏（折叠后左上角亦会出现“侧栏”按钮）', 'Collapse / Expand left sidebar']),
      kbdRow(['⌘', '+ / - / 0'], ['单独缩放当前鼠标点击席位面板的字体大小（⌘0 复位）', 'Zoom font size of the focused pane (⌘0 reset)']),
      kbdRow(['↑ / ↓'], ['在底部指令栏调出上一条 / 下一条历史发送命令', 'Recall previous / next command in composer']),
      kbdRow(['Enter'], ['向当前选中席位并发发送指令（Shift+Enter 换行）', 'Send prompt to active seats (Shift+Enter for newline)']),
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
