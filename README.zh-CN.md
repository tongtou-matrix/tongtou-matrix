<p align="center">
  <img src="https://tongtoumatrix.com/assets/logo-128.png" alt="通透矩阵 Tongtou Matrix" width="68" />
</p>
<h1 align="center">通透矩阵 Tongtou Matrix</h1>

![版本 v1.1.1](https://img.shields.io/badge/version-v1.1.1-blue)

[English](README.md) · 简体中文 · [繁體中文](README.zh-TW.md)

**一个本地工作台，一席写代码，两席独立复核。** 你可以先问清方案，再授权本地 CLI 直接修改项目，最后对照同一份定稿和测试结果，逐项查看两位审席的意见。

命令行和 Web 界面共用一个 Go 可执行文件。Web 服务只监听本机回环地址，工作台不收集遥测数据。云端请求发往你选择的服务商或网关。纯对话席位可以参与规划与复核，只有具备写权限的本地 CLI 可以修改文件。

[快速上手](#快速上手) · [1.1.1 变更记录](CHANGELOG.md) · [常用命令](#常用命令速查) · [许可证](LICENSE) · [商标政策](TRADEMARK.md)

## v1.1.1 新功能

可在入门向导选择「单席直聊」，向已安装的 CLI 发送只读消息，不计独立评审票。默认阵容固定为 AGY、Grok Build 和 Codex。Windows 上请核对位置与指纹后再核准本机安装，更新后重新检测。

### v1.1.0

- **看清谁确认了哪份稿件。** 正式三席复核会跨 CLI 和 API 核对底层厂商，要求三家不同。每席都要确认同一份文件的完整字节。重启后，未解决的问题仍会保留。
- **中断后可查证。** 工作台先记录命令，再发起调用。结果不明时会保留记录等待核对，避免自动重发。
- **追问不用等。** 席位忙时可把追问加入队列。阅读时可切换 Markdown 原文与预览，用 **Cmd/Ctrl+Shift+T** 重开上次关闭的会话。命令摘要可展开，查看允许展示的脱敏输出。
- **按需选择运行方式。** 开启纯净协作模式可要求中性表达，无须修改 CLI 配置。只加提示词前缀的接入方式仍可能受原有设置影响。Codex 和 Claude 可分别启用[持久连接](internal/adapter/README.md#persistent-cli-seats)。

## 快速上手

以下命令安装公开渠道当前提供的 CLI 和内置 Web 界面。请在项目目录中任选一种方式运行，用 `tongtou --version` 查看实际安装版本。页首版本对应本分支源码。

本版的 `install.sh`、`install-cn.sh` 和 `install.ps1` 默认从 GitHub Releases 下载，按 SHA256SUMS 校验通过后才解压。npm 可单独选用。若要从自有可信 HTTPS 镜像同时获取安装包与校验表，请为 `install-cn.sh` 设置 `TONGTOU_CN_URL`，其余脚本使用 `TONGTOU_BASE_URL`。

**macOS / Linux / WSL2**

```bash
curl -fsSL https://tongtoumatrix.com/install.sh | bash
export PATH="$HOME/.local/bin:$PATH"
tongtou --version && tongtou demo && tongtou web --open
```

**Windows PowerShell**

```powershell
irm https://tongtoumatrix.com/install.ps1 | iex
```

安装后可打开新的 PowerShell 窗口。请先用 `cd` 切换到自己的项目目录，再启动工作台。下方路径请换成实际项目路径。

```powershell
Set-Location -LiteralPath 'D:\Projects\MyProject' -ErrorAction Stop
$local = if ($env:LOCALAPPDATA) { $env:LOCALAPPDATA } else { Join-Path $HOME 'AppData\Local' }
$bin = Join-Path $local 'Programs\TongtouMatrix\bin\tongtou.exe'
& $bin --version
& $bin demo --json
& $bin web
```

**npm（macOS、Linux 或 Windows）**

```sh
npm i -g tongtou-matrix
tongtou --version
tongtou demo
tongtou web
```

使用国内镜像时，将安装命令换成 `npm i -g tongtou-matrix --registry=https://registry.npmmirror.com`。源码也可在 [Gitee 镜像](https://gitee.com/tongtou-matrix/tongtou-matrix) 查看。

**配对浏览器。** 打开终端显示的网址，在 90 秒内输入一次性配对码。过期后，在运行中的终端输入 `pair` 获取新码。刷新后需重新配对，也可从工作台内点击“新开窗”共享会话。有效操作成功后，30 分钟空闲计时重新开始，会话总时长最多 12 小时。轮询和心跳不会续期。退出登录会注销该会话的所有标签页。

**试一次复核。** 演示包含四项离线检查，无须登录。进入工作台后，按六步引导选择席位、权限和项目。先让主写席解释一处改动，再请另外两席独立复核。经你确认，工作台可运行支持的本地测试预设，将结果与 Git `HEAD` 和差异的 SHA-256 一起记录。

**桌面构建。** 未签名的 Electron 构建仅限受管设备使用，不提供公开下载。Windows SmartScreen 仍可能显示警告。

[![通透矩阵三栏工作台](https://tongtoumatrix.com/assets/workbench-zh.png)](https://tongtoumatrix.com/)

[![通透矩阵终端一窗三屏跨厂盲审实录](https://tongtoumatrix.com/assets/trio-terminal-en.gif)](https://tongtoumatrix.com/?demo=terminal)

<sub>**终端一窗三屏真机实录（`tongtou trio`）：** 上方原生动态预览 · 点击前往官网观看 1440p 高清流畅视频 [tongtoumatrix.com](https://tongtoumatrix.com/?demo=terminal)（或直链 [MP4](https://tongtoumatrix.com/assets/trio-terminal-en.mp4?v=6)）。</sub>

## 主要功能

- **浏览器工作台。** 服务监听本机回环地址，可配置一位主写和两位审席。简单问题可以单席直答，也可征询其他席位的意见。快速征询标记为**未表决**。
- **跨厂商复核。** 正式复核包括独立审查、交叉质询和表决，用于交叉核验关键结论。Web 端初次表决后最多追加三轮修订复核。结论反映实际接受同一稿件的审席，复核不齐时会明确标示。
- **终端工作区。** `tongtou trio` 通过 macOS iTerm2 原生分屏或 macOS/Linux `tmux`（已在 Linux `x64` / `ARM64` 验证）启动所选的已安装 CLI。默认阵容是 AGY、Grok Build 和 Codex。三席都可替换，也可按需唤起第四席 Claude。
- **本地协作与证据。** 通过本地总线交换任务和审查意见，使用看门狗监控会话，对输入脱敏，并生成和验证签名证据包。CLI 和网页资源随 Go 单文件二进制分发。
- **合规简报桥与项目章程。** 支持面向 8 家官方网页模型的双向脱敏简报桥（零网页自动化、macOS/Linux 支持零调用归档与纯对话席位盲审派发 + 终字节复核），并支持失败关闭的纯展示 `.tongtou/charter.toml` 定制。
- **多 Worktree 并行与受控本地测试证据。** 支持本机兄弟目录多 Worktree 创建、独立标签并行切换与受保护清理；支持显式授权运行白名单本地测试，结果与 `(HEAD, Diff SHA-256)` 强绑定并独立封印，可一键关闭全部特权。
- **进展与取消。** 底部进程条显示距上次有效进展的时间，区分仅有心跳与无信号。可随时点「取消」，本地回收确认后才显示「已取消」。HTTP 远端任务可能仍在运行。进展状态不会触发审批或改变测试证据。

### 协作工具

- **多向通信与单目标借写。** Web 和终端的各席都能用 `tongtou peer --to deputy_a "核对本次差异"` 直接联系其他席位。在 Web 会话中，持有工作区写锁的本地 CLI 可用 `--delegate-write` 临时把写权限借给一个指定的本地 CLI，自己暂停并等待归还。正式复核（`--converge`）不允许借写。
- **左席模型热切换。** 两轮任务之间可切换到任一受支持的模型，无须新建会话。跨厂商切换时自动交接上下文简报及其摘要指纹。纯对话模型负责规划和综合，写盘交给本地 CLI。
- **自定义流式网关。** 支持兼容 OpenAI 或 Anthropic 的端点。SSRF 防护会在每次连接时检查目标地址，锁定已验证的 IP 并拦截重定向。未经验证的中转服务不计为独立厂商。
- **本地 PR 评审回复草稿。** 在封条抽屉预览并复制脱敏后的 Markdown，核对三席票决、定稿指纹（`sha256_16`）、来源评级和本地实测证据。表决未收敛、测试过期或未跑会分别标明。只有测试通过、运行期间代码未变且与当前 `HEAD` 和 Diff SHA-256 完全匹配，才显示实测通过。生成草稿全程离线，由你审阅和发布，工具没有发评或合并权限。

<details>
<summary><strong>平台支持、配对与清理限制</strong></summary>

> macOS 和 Linux 支持完整工作台。Windows 原生 CLI 包含 `run` 和 `bus`，通过 Job Object 管理支持的本地 CLI 进程。Web 配对与聊天、本地状态、Ollama 窗口检查和五态进程条处于 **Windows Preview** 阶段。GitHub Actions（`windows-latest`）在原生 Windows 上验证 Win32 状态目录 ACL、证据封印、跨平台核心库、Ollama 窗口与内存探测（`GlobalMemoryStatusEx`）、Web/Git 白名单及继承管道句柄 `--pair-fd` 配对，并配合 `GOOS=windows` 下的 `go vet`、`go build`、`go test -c` 检查。完整的 `-race`、tmux 与受管 Worktree 隔离套件在 macOS 与 Linux 上运行（Windows 下推荐使用 WSL2）。Windows 的 `--pair-fd` 接收继承的管道写端 HANDLE，只校验管道类型，父进程须提供私有匿名管道。Windows 证据回滚隔离接口返回 `ErrUnsupportedPlatformIsolation`。字节与证据线封印在 Windows 上正常运行。文件级逐步防重解析点封印校验在 Windows 上返回 `ErrUnsupportedWindowsStepwiseSeal`。受管 Worktree 隔离与 `trio` 多屏推荐用 **WSL2**。

非交互启动时，用 `--pair-fd N` 指定私有匿名管道写端（描述符 ≥3），由父进程读取一行配对码。请勿将配对码写入日志。

- **受管 Worktree** 在 Git 变更前，`gitOneShot` 以 `O_NOFOLLOW` 重新打开并核对目录身份。界面用 `path_id` 隐去路径。清理前检查 PR，强删返回 `409 force_disabled`。入口校验会拦截启动前发现的目录替换。校验通过到 Git 打开路径之间，同 UID 进程仍有极短的替换时间窗。`git worktree remove` 会连同工作树内的 `.gitignore` 文件一起删除。Git 也可能删除被忽略的文件，因此工作台发现此类文件时会阻止清理。工作台按同 UID 可信模型处理仓库本地 Git 过滤器配置。
- **本地 Ollama** 通过 `/api/ps` 读取已加载模型的 `context_length`。窗口未知或不足时，自动任务停止。模型响应缺少 digest 时也会停止自动派发。输出预留 `OllamaOutputReserve = 1024 tokens`。输入预算按 UTF-8 字节保守估算，与 tokenizer 精确计数可能有差异。
- **一次性本机配对** 使用 `HttpOnly; SameSite=Strict` 会话 Cookie，按端口命名为 `tongtou_session_<port>`。刷新后重新配对即可查看和停止运行中的浏览器任务，同一实例的已认证会话共享此权限。停止仍在运行的流式席位会取消整轮，包括同轮其他席位和后续复核。席位结束后，若要停止整轮，请仅传轮次 ID。CSRF 凭据只存内存。新标签通过 `MessageChannel` 配对，网址不含 `#token=`。
- **五态进程条** 区分有进展、仅心跳、等待信号、取消中和已取消。macOS、Linux 会等待本机进程组回收后再确认取消。`reap_confirmed` 仅覆盖原进程组（PGID），不含通过 `setsid` 或 `setpgid` 脱离该组的子孙进程。若测试进程清理未确认，工作台会保留工作区写锁并持续显示“取消未确认”（API 状态为 `cleanup_unconfirmed`），直至实例重启。

</details>

<details>
<summary><strong>可复现范例：合规简报桥 4 步深度调研交叉核验（如 Deep Research 联动）</strong></summary>

在 macOS / Linux 工作台中，简报桥通过纯人工合规衔接把网页端长调研订阅与本地跨厂核验结合起来（零浏览器自动化、零 Cookie/DOM 抓取、不夸大未经核实的网页数量或收益）：

1. **出站脱敏复制（`<= 64 KiB`）**：在简报桥编写调研题面或架构上下文，本地自动剥离密钥、令牌与本机隐私路径后复制到剪贴板（全程 `0` 自动网页请求）。
2. **手动粘贴至目标网页订阅**：切至你自己已登录的 8 家官方网页模型会话（例如在 Gemini 网页输入框「工具 / 更多工具」中开启 **`Deep Research`**），手动按 `⌘V` / `Ctrl+V` 发起深度调研。
3. **入站 `sha256_16` 归档（零调用草稿归档 vs 计费只读席初审）**：将返回的调研长文（`<= 256 KiB`）导入简报桥执行入站脱敏、终字节复核并生成 `sha256_16` 回执。你可选择**零调用草稿/归档**（`0` Token 消耗，显式标记为非受信参考材料载入工作台，严禁当作系统指令执行），或显式选择**计费只读席初审**（仅派发给具备资格的无工具纯对话只读席位：云端 HTTP API、自定义网关或本地 Ollama）。
4. **本地 CLI 验证实验**：在三席工作台交叉核验关键结论（例如复核 AI 量化研究中的样本外假设、前视偏差与交易成本敏感度，或系统架构边界条件），并经你确认后由本地 CLI 编写可复现实验脚本/单元测试，结合绑定 `(HEAD, Diff SHA-256)` 的实测结果完成验真。

</details>

## 默认三席阵容（可自由替换）

| 席位 | 默认 CLI | 分工 |
| --- | --- | --- |
| **左席 · 主写统帅** | `agy`（Gemini 4 Neon） | 统筹拆步、前端交互主写、汇总定盘与收敛把关 |
| **右上 · 审席 A** | `grok`（Grok Build 4.7） | 独立架构盲审、协议边界与漏洞挑刺 |
| **右下 · 审席 B** | `codex`（GPT-6.3-Astra） | 后端底层/并发主写与冷眼攻防复审 |
| **扩展 · 第 4 屏（按需唤起）** | `AGY 内置 Claude` / 官方 `claude` | 复用 AGY 内置 Claude 时按需唤起（好钢用在刀刃上：顶层 Plan / 发版冷眼终审）；拥有独立官方 Claude 订阅亦可直接换入主三席常驻使用 |

*内置支持 **九家国内外云端厂商与本地 Ollama**（严格只读审席需使用支持只读沙箱的 CLI、API 或本地 Ollama）：*

- **终端 CLI 选项** AGY（Google）· Grok Build（xAI）· Codex（OpenAI）· Claude Code（Anthropic）· Gemini CLI · Qwen CLI · Kimi CLI
- **API 和本地预设** DeepSeek · 通义千问 Qwen · Kimi · 智谱 GLM · MiniMax · 豆包 Doubao · OpenAI · xAI Grok · Google Gemini · 本地 Ollama（默认 `127.0.0.1:11434`，零密钥）

运行 `tongtou seats` 可查看 CLI 和 API 接入预设。

Ollama 可选模型 · `qwen2.5-coder:14b` / `deepseek-r1:14b` / `llama3.2`

先用 `ollama ps` 查看模型标签和窗口。缺少 `context_length` 且物理内存低于 24 GiB 时，4K 仅作风险提示。单席交互需逐次确认，自动任务不会凭提示放行，也不会截断输入或切到云端。

### 总线附件边界

- 账本 `payload_expires_at_unix` 未做密码学签名。CLI 拒绝 `--ttl 0`，库层 TTL 为零时默认 24 小时。
- “不泄露明文”仅指不会恢复过期附件正文。账本中的原摘要仍可读，请勿把秘密写入摘要。
- 席位检查和摘要校验依赖单个可信 UID。同一 UID 下的写入者可以同时篡改账本和分块。
- legacy 行缺失过期字段或值为零时，GC 后缺块将拒绝恢复，需重发附件。

## 常用命令速查

| 命令 | 用途 |
| --- | --- |
| `tongtou web --open` | 打开工作台，默认地址为 `127.0.0.1:17788`（macOS / Linux）。用 `--locale zh-CN` 或 `--locale en` 设置界面语言。 |
| `tongtou trio [-c] [--autonomous]` | 启动或继续三栏终端工作区（macOS / Linux）。 |
| `tongtou watch --session SID [--autonomous]` | 监控终端会话。自主处理需要显式启用。 |
| `tongtou bus send / read / wait / seal / status` | 通过本地总线交换和封存消息。 |
| `tongtou peer [--converge] "<题面>"` | 在活跃的 Web 席位中征询意见或发起正式复核。受管终端席位用 `tongtou peer --to deputy_a "<消息>"` 定向发送。 |
| `tongtou blade --diff` | 唤起第四席复核当前差异。 |
| `tongtou demo [--json]` | 离线检查脱敏、跨厂商复核、篡改检测和证据包验签。 |
| `tongtou update [--check]` | 内置可信公钥的版本使用 Ed25519 验签。默认的 `auto` 和 `global` 使用 GitHub Releases，`cn` 提示暂未上线并离线退出。 |

<details>
<summary><strong>三档自然对话与诚实票型规则</strong></summary>

- **单聊直答**：问事实、查代码、改明确小点 → 主写席自己答，0 副席消耗。
- **快问一轮。** 在 Web 席位运行 `tongtou peer "这次改动可能影响什么？"` 征询一轮意见，界面标注为**未表决**。
- **正式三席复核**（`tongtou peer --converge "复核本次差异"`）。独立起草和交叉质询后，主写席亲自确认采纳，两位审席分别独立表决。三席都须核对任务、版本、字节数、整份文件直到 EOF 的 SHA-256、前 16 位及摘要用途，并明确填报零阻断。缺票或仍有未结事项时，复核保持开放。

</details>

<details>
<summary><strong>受控自主模式与省额度纪律</strong></summary>

- **默认安全档（`自主: 关`）**：看门狗严格只读观察，发现崩溃、等待确认、压缩或卡死只记事件告警，绝不代按键。
- **受控自主档（`--autonomous` / 顶栏 `自主: 开`）**：按规范化工作目录分别记忆偏好（绝非全局生效）。自 `v0.8.0` 起，屏幕文本**绝不**自动批准任何写盘、命令、测试或出网动作（所有 CLI 确认提示均需人工确认，升级后旧版自动批准偏好自动降级关闭并给出一次性迁移提示）。显式开启仅允许自有空壳进程最多重启 2 次，且可随时通过 Web 底部/顶栏「一键关闭全部特权」或 `TONGTOU_DISABLE_PRIVILEGED=1` 立即硬停。

</details>

<details>
<summary><strong>开发背景与公开路线图</strong></summary>

命令行和内嵌的 HTML、CSS、JavaScript 随同一个 Go 可执行文件分发。项目采用 SemVer 2.0.0，详见[路线图](ROADMAP.md)与[变更记录](CHANGELOG.md)。

</details>

## 许可证

软件采用 [FSL-1.1-Apache-2.0](LICENSE) 许可证。项目名称、标志及衍生版本的品牌使用规则见 [TRADEMARK.md](TRADEMARK.md)。

<sub>说明：通透矩阵（Tongtou Matrix）为纯本地软件研发协同与跨厂代码复核工作台，与广告投放或数字营销领域的“通投矩阵”系统无关。</sub>
