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
      'Tongtou Matrix 单文件内置「一窗三屏可视化工作台 (tongtou web · 默认 127.0.0.1:17788)」与「原生 iTerm2 / tmux 终端三屏 (tongtou trio) + 左下扩展屏 (tongtou blade)」。旗舰默认：左席 AGY（统筹/前端）+ 右上 Grok Build 4.7 · medium（架构盲审，旧 CLI 可选 grok-4.6）+ 右下 Codex（后端/安全），可手选三个不同厂商，或选择单席直聊（不计独立评审票）。',
      'Tongtou Matrix ships the 1-Window 3-Pane browser workbench (127.0.0.1:17788), native iTerm2/tmux CLI (`tongtou trio`), and on-demand Left-Bottom Extension seat (`tongtou blade`). Flagship default: Left AGY (Lead/Frontend) + Right-Top Grok Build 4.7 · medium (Arch Critic; grok-4.6 fallback) + Right-Bottom Codex (Backend/Security); choose three distinct vendors or solo chat without a review vote.'
    ]),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['v1.1.1 使用提示', 'Using v1.1.1']),
      btnRow(['本机配对', 'Local pairing'], [
        '90 秒内输入终端配对码，输入 pair 可补发。会话使用 HttpOnly、SameSite=Strict Cookie，CSRF 仅存内存。新标签通过 MessageChannel 配对，网址无 #token=。',
        'Enter the terminal code within 90 seconds or type pair for another. The session uses an HttpOnly, SameSite=Strict cookie and in-memory CSRF. New tabs pair via MessageChannel without #token= URLs.']),
      btnRow(['工作树', 'Worktrees'], [
        '用 path_id 标识目录。清理前核对合并状态和 PR，强删返回 409 force_disabled。',
        'Identify folders by path_id. Cleanup checks merges and PRs. Forced removal returns 409 force_disabled.']),
      btnRow(['模型与窗口', 'Models and context'], [
        '默认 AGY、Grok Build、Codex。九家云 API 外可选本机 Ollama。/api/ps 窗口未知或不足时自动任务停止。',
        'Start with AGY, Grok Build and Codex. Choose among nine cloud APIs or local Ollama. Automation stops if /api/ps reports an unknown or insufficient window.']),
      btnRow(['进程与取消', 'Processes and cancellation'], [
        '进程条区分有进展、仅心跳、等待信号、取消中、已取消。Windows 原生支持配对和聊天。受管工作树、进程组回收和 trio 请用 macOS、Linux 或 WSL2。',
        'The bar distinguishes progress, heartbeat only, no signal, cancelling and cancelled. Windows supports pairing and chat. Use macOS, Linux or WSL2 for managed worktrees, process-group cleanup and trio.'])),
    el('div', 'drawer-section stack-sm',
      el('h3', '', ['简洁操作：单席直答与三席协同无缝切换', 'Unified Direct Chat & 3-Seat Team Workflow']),
      stepCard('1',
        ['与任意单席独立对话（互不干扰、异步并行）', '1-on-1 Direct Chat in Any Pane (Async & Non-Blocking)'],
        ['直接在左屏、右上或右下分屏底部的 `❯` 输入框输入并发送，即仅与当前席位独立对话，其余席位保持静默不消耗额度；三屏可同时并行处理不同问题，互不阻塞。',
         'Type in any pane’s `❯` prompt bar to talk strictly 1-on-1 with that model without disturbing or locking the other panes.']),
      stepCard('2',
        ['零开关自然升档：单席直答 → 轻咨询 → 五步盲审定盘', 'Zero-Switch Natural Escalation: Direct → Consult → 5-Step Sign-Off'],
        ['无需预先拨动任何模式开关，直接在主写席自然表达即可：单席问题直接回答；打招呼或快速核对通过 `tongtou peer` 一轮直通队友分屏；正式三席盲审、架构方案或一致性定盘由主写席自动通过 `tongtou peer --converge` 升档，进入 Go 服务端强控的盲写 → 交叉质询 → 最多 3 轮有界续商 → 口径 A `sha256_16` 全票 `ACCEPT blockers=0` 收口重置（如需 Ed25519 证据包，点击顶部「封存证明」）。',
         'Zero manual mode switches — just type naturally in Lead: single-seat questions answer directly; greetings or quick checks consult teammates in 1 round via `tongtou peer`; formal 3-seat reviews, plans, or consensus decisions automatically escalate via `tongtou peer --converge` into Go-enforced blind drafts → cross-exam → up to 3 bounded reconciliation rounds → Caliber-A `sha256_16` unanimous `ACCEPT blockers=0` sign-off & slice close (click Seal Proof to emit an Ed25519 evidence pack).']),
      stepCard('3',
        ['+1 扩展屏 Claude 终审 · 收口压缩与 /clear vs /new 区分', '+1 Extension Claude Audit · Slice-Close Compaction & /clear vs /new'],
        ['点击顶部“+1 扩展屏”按需唤起 Claude（内置 5 分钟提示缓存 TTL 倒计时，3:20 琥珀预警）；主写席上下文于分步收口时压缩（或由宿主客户端自动压缩）。严格区分三种重置：Web 分屏输入 `/clear` 为单席软清屏（仅重置该席模型上下文并保留滚屏回看）；Web 输入 `/new` 为新建/重置整条多席会话；终端 `tongtou trio` 中向空闲 Codex 发送 `/new` 为重置该终端 Codex 会话。',
         'Toggle `+1 Extension` on demand for Claude Plans or release audits (5-min prompt-cache TTL with 3:20 amber alert); Lead context compacts on slice close (or via host client auto-compact). Reset semantics are distinct: Web `/clear` soft-clears a single seat (keeps scrollback visible); Web `/new` starts a fresh full-thread session across all panes; Terminal `tongtou trio` Codex `/new` resets the idle Terminal Codex CLI session.'])),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['顶栏与分屏按钮速查', 'Toolbar & Pane Controls']),
      btnRow(['📁 项目名 (含改动数)', '📁 Project (Dirty Count)'], ['点击可视化浏览绑定本窗项目目录、查看实时 Git Diff 或一键撤销单文件修改', 'Pick project folder visually, inspect live Git diff, or discard file edits']),
      btnRow(['✎ 可写 / 🔒 只读', '✎ Writable / 🔒 Read-Only'], ['控制是否允许本机 CLI 修改项目文件（多席并发盲审时自动锁定单写手，防止并发写入冲突；云端出站永久自动脱敏密钥）', 'Toggle workspace file edits (peer blind reviews always run read-only; cloud outbound secrets are always scrubbed)']),
      btnRow(['🧩 大任务分步', '🧩 Decompose'], ['将复杂工程拆分为 3–5 个顺序子步骤分步收口推进，自动重置审席防止上下文膨胀', 'Decompose large tasks into 3–5 sequential slices with automatic deputy resets']),
      btnRow(['🛡 封存证明 / ⬇ 导出 .md', '🛡 Seal / ⬇ Export .md'], ['任务完成后加盖本机 Ed25519 防篡改数字封条，或一键导出完整 Markdown 纪要', 'Stamp local Ed25519 tamper-evident seal or export full Markdown transcript']),
      btnRow(['@ 附加源码文件（分屏输入栏）', '@ Attach Files (Pane Input)'], ['在任意分屏输入框右侧点击 `@` 即可精确勾选项目内文件附加至当前席位上下文', 'Click `@` inside any pane prompt bar to attach workspace files'])),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['高效快捷键', 'Keyboard Shortcuts']),
      kbdRow(['⌘', 'K'], ['唤出全局命令面板（秒切模式、主题、模型、功能）', 'Open global Command Palette']),
      kbdRow(['control', 'T'], ['在浏览器新标签页打开独立并行窗口（继承当前单屏/三屏模式）', 'Open an independent parallel workbench tab']),
      kbdRow(['⌘', '/'], ['随时打开 / 关闭本快速指南抽屉', 'Toggle this Quick Guide drawer']),
      kbdRow(['⌘', 'B'], ['折叠 / 重新展开左侧边栏（折叠后左上角亦会出现“侧栏”按钮）', 'Collapse / Expand left sidebar']),
      kbdRow(['⌘', '+ / - / 0'], ['按分屏独立缩放对话内容与底部额度条（⌘0 复位）', 'Per-pane zoom scaling both content and bottom quota bar (⌘0 reset)']),
      kbdRow(['↑ / ↓'], ['在当前分屏输入框调出上一条 / 下一条历史指令', 'Recall previous / next command in the active pane input']),
      kbdRow(['Enter'], ['向当前分屏发送指令（Shift+Enter 换行；Web `/clear` 单席软清屏保留滚屏，Web `/new` 重置整条会话；终端 Codex `/new` 为空闲重置终端单席会话）', 'Send to focused pane (Shift+Enter newline; Web `/clear` soft-clears single seat keeping scrollback, Web `/new` resets full Web thread; Terminal Codex `/new` resets idle Codex CLI session)']),
      kbdRow(['Esc'], ['退出单席放大精读 / 关闭抽屉或命令面板', 'Unzoom pane / Close drawer or palette'])),
    el('div', 'drawer-section stack-xs',
      el('h3', '', ['配套终端 CLI 常用命令（同一个 tongtou 二进制）', 'Companion Terminal CLI Commands']),
      el('pre', 'code-block small',
        'tongtou --help                        # 查看全部 CLI 子命令说明\n' +
        'tongtou web --open --locale zh-CN     # 启动本机 17788 可视化一窗三屏\n' +
        'tongtou trio                          # 启动原生 iTerm2/tmux 三屏 (AGY + Grok Build 4.7 medium + Codex)\n' +
        'tongtou blade --mode audit --diff     # 按需唤起扩展屏 Claude 独立安全审计\n' +
        'tongtou bus status                    # 检查多向 pkg/protocol.Envelope 通信总线\n' +
        'tongtou update --check                # GitHub Releases (Ed25519)\n' +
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
