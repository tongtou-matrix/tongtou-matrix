<h1 align="center"><img src="web/logo.jpg" alt="Tongtou Matrix" width="36" valign="bottom" />&nbsp;Tongtou Matrix · 通透矩阵</h1>

![版本 v0.8.0](https://img.shields.io/badge/version-v0.8.0-blue)

[English](README.md) · 简体中文 · [繁體中文](README.zh-TW.md)

通透矩阵（Tongtou Matrix）是一款本地三栏多模型 AI 编程工作台，命令行与 Web 界面随同一个纯 Go 可执行文件分发（Web 服务仅监听本机回环地址，默认 127.0.0.1，工作台零遥测；所选云端请求发往对应服务商）。你可以按需邀请不同厂商的模型独立复核方案；经你授权后，具备写权限的本地 CLI 可直接在现有项目中按受影响模块增量修改原生源码，省去手工拼接碎片代码的步骤。无本机写工具的纯对话席位（云端 HTTP API、自定义网关、本地 HTTP Ollama 与网页简报桥）可参与规划与评审，不直接改动本地文件。Web 工作台可在你确认后运行支持的白名单本地测试预设并记录对应的 Git HEAD 与差异摘要；请按实际构建与测试结果验收。

## v0.9.0 新功能

- **多向通信与单目标借写。** Web 和终端的各席都能用 `tongtou peer --to <role>` 直接联系其他席位。在 Web 会话中，持有工作区写锁的本地 CLI 可用 `--delegate-write` 临时把写权限借给一个指定的本地 CLI，自己暂停并等待归还。正式复核（`--converge`）不允许借写。
- **左席模型热切换。** 两轮任务之间可切换到任一受支持的模型，无须新建会话。跨厂商切换时自动交接上下文简报及其摘要指纹。纯对话模型负责规划和综合，写盘交给本地 CLI。
- **自定义流式网关。** 支持兼容 OpenAI 或 Anthropic 的端点。SSRF 防护会在每次连接时检查目标地址，锁定已验证的 IP 并拦截重定向。未经验证的中转服务不计为独立厂商。
- **本地 PR 评审回复草稿。** 在封条抽屉预览并复制脱敏后的 Markdown，核对三席票决、定稿指纹（`sha256_16`）、来源评级和本地实测证据。表决未收敛、测试过期或未跑会分别标明。只有测试通过、运行期间代码未变且与当前 `HEAD` 和 Diff SHA-256 完全匹配，才显示实测通过。生成草稿全程离线，由你审阅和发布，工具没有发评或合并权限。
- **Windows 预览。** 简报桥存储代码已支持 Windows 原生 `LockFileEx` 文件锁。Windows 二进制仍为交叉编译预览版，依赖 `state_dir` 持久化的完整工作台请使用 macOS 或 Linux。

## 快速上手

任选一种安装方式。国内可指定 npmmirror 镜像安装，无须配置代理即可改用该镜像。源码也可在 [Gitee 镜像](https://gitee.com/tongtou-matrix/tongtou-matrix)查看。

**macOS / Linux**

```bash
curl -fsSL https://tongtoumatrix.com/install.sh | bash
```

**Windows PowerShell**（交叉编译预览）

```powershell
irm https://tongtoumatrix.com/install.ps1 | iex
```

**npm（国内 npmmirror 镜像）**

```bash
npm i -g tongtou-matrix --registry=https://registry.npmmirror.com
```

**npm（默认源）**

```bash
npm i -g tongtou-matrix
```

将 `tongtou` 加入 `PATH` 后，查看版本、运行离线演示，再打开浏览器工作台。

```bash
tongtou --version && tongtou demo && tongtou web --open
```

安装脚本会输出安装目录。Windows PowerShell 找不到 `tongtou` 时，可将 `$HOME\.tongtou\bin` 加入 `PATH`，或从该目录运行 `tongtou.exe`。使用 Windows PowerShell 5.1 时，请逐条运行上述三个命令。

演示包含四项离线检查，无需登录或联网。进入工作台后，可用已安装且受支持的 CLI、API Key 或本地 Ollama 选定阵容，运行任务，再按需进行跨厂商复核和封存。

[![通透矩阵三栏工作台](docs/media/workbench-zh.png)](docs/media/workbench-zh.mp4)

## 主要功能

- **浏览器工作台。** 服务监听本机回环地址，可配置一位主写和两位审席。简单问题可以单席直答，也可征询其他席位的意见。快速征询标记为**未表决**。
- **跨厂商复核。** 正式复核包括独立审查、交叉质询和表决。Web 端初次表决后最多追加三轮修订复核。结论反映实际接受同一稿件的审席，复核不齐时会明确标示。
- **终端工作区。** `tongtou trio` 通过 iTerm2 原生分屏或 tmux 启动所选的已安装 CLI。默认阵容是 AGY、Grok 和 Codex。三席都可替换，也可按需唤起第四席 Claude。
- **本地协作与证据。** 通过本地总线交换任务和审查意见，使用看门狗监控会话，对输入脱敏，并生成和验证签名证据包。CLI 和网页资源随 Go 单文件二进制分发。
- **合规简报桥与项目章程。** 支持面向 8 家官方网页模型的双向脱敏简报桥（零网页自动化、macOS/Linux 支持零 Token 归档与纯对话席位盲审派发 + 终字节复核），并支持失败关闭的纯展示 `.tongtou/charter.toml` 定制。
- **多 Worktree 并行与受控本地测试证据（`v0.8.0`）。** 支持本机兄弟目录多 Worktree 创建、独立标签并行切换与受保护清理；支持显式授权运行白名单本地测试，结果与 `(HEAD, Diff SHA-256)` 强绑定并独立封印，配套 Web 底部 `running` 进程条与一键关闭全部特权。

## 默认三席阵容（可自由替换）

| 席位 | 默认 CLI | 分工 |
| --- | --- | --- |
| **左席 · 主写统帅** | `agy`（Gemini 4 Neon） | 统筹拆步、前端交互主写、汇总定盘与收敛把关 |
| **右上 · 审席 A** | `grok`（Grok 4.7） | 独立架构盲审、协议边界与漏洞挑刺 |
| **右下 · 审席 B** | `codex`（GPT-6.3-Astra） | 后端底层/并发主写与冷眼攻防复审 |
| **扩展 · 第 4 屏（按需唤起）** | `AGY 内置 Claude` / 官方 `claude` | 复用 AGY 内置 Claude 时按需唤起（好钢用在刀刃上：顶层 Plan / 发版冷眼终审）；拥有独立官方 Claude 订阅亦可直接换入主三席常驻使用 |

*内置支持 **九家国内外云端厂商与本地 Ollama**（严格只读审席需使用支持只读沙箱的 CLI、API 或本地 Ollama）：*

- **终端 CLI 选项** AGY（Google）· Grok（xAI）· Codex（OpenAI）· Claude Code（Anthropic）· Gemini CLI · Qwen CLI · Kimi CLI
- **API 和本地预设** DeepSeek · 通义千问 Qwen · Kimi · 智谱 GLM · MiniMax · 豆包 Doubao · OpenAI · xAI Grok · Google Gemini · 本地 Ollama（默认 `127.0.0.1:11434`，零密钥）

运行 `tongtou seats` 可查看 CLI 和 API 接入预设。

## 常用命令速查

| 命令 | 用途 |
| --- | --- |
| `tongtou web --open` | 打开工作台，默认地址为 `127.0.0.1:17788`。用 `--locale zh-CN` 或 `--locale en` 设置界面语言。 |
| `tongtou trio [-c] [--autonomous]` | 启动或继续三栏终端工作区。 |
| `tongtou watch --session SID [--autonomous]` | 监控终端会话。自主处理需要显式启用。 |
| `tongtou bus send / read / wait / seal / status` | 通过本地总线交换和封存消息。 |
| `tongtou peer "<题面>" [--converge]` | 向活跃会话征询意见，或用 `--converge` 发起正式复核。 |
| `tongtou blade --diff` | 唤起第四席复核当前差异。 |
| `tongtou demo [--json]` | 离线检查脱敏、跨厂商复核、篡改检测和证据包验签。 |
| `tongtou update [--check]` | 检查更新，或安装通过 Ed25519 验签的更新。 |

<details>
<summary><strong>三档自然对话与诚实票型规则</strong></summary>

- **单聊直答**：问事实、查代码、改明确小点 → 主写席自己答，0 副席消耗。
- **快问一轮**：说「问问另外两位」（`tongtou peer`）→ 征询一轮意见，界面明确标注 **「未表决」**，绝不冒充共识。
- **正式盲审定盘**：下达正式研发/架构任务或说「审完定稿」（`tongtou peer --converge`）→ 盲写 → 交叉质询 → 初次表决后最多追加 3 轮修订复核 → 核对规范化定盘稿的 16 位 SHA-256 摘要签收 `ACCEPT (blockers=0)`（仍未通过则如实报未收敛）。完整复核需要主写采纳且两位审席均通过，缺票时明确标示复核未齐。

</details>

<details>
<summary><strong>受控自主模式与省额度纪律</strong></summary>

- **默认安全档（`自主: 关`）**：看门狗严格只读观察，发现崩溃、等待确认、压缩或卡死只记事件告警，绝不代按键。
- **受控自主档（`--autonomous` / 顶栏 `自主: 开`）**：按规范化工作目录分别记忆偏好（绝非全局生效）。自 `v0.8.0` 起，屏幕文本**绝不**自动批准任何写盘、命令、测试或出网动作（所有 CLI 确认提示均需人工确认，升级后旧版自动批准偏好自动降级关闭并给出一次性迁移提示）。显式开启仅允许自有空壳进程最多重启 2 次，且可随时通过 Web 底部/顶栏「一键关闭全部特权」或 `TONGTOU_DISABLE_PRIVILEGED=1` 立即硬停。

</details>

## 许可证

`FSL-1.1-Apache-2.0` 条款见 [LICENSE](LICENSE)。
