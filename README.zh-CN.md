<h1 align="center"><img src="web/logo.jpg" alt="Tongtou Matrix" width="36" valign="bottom" />&nbsp;Tongtou Matrix · 通透矩阵</h1>

<p align="center"><strong>人机协同、多模型优势互补，用方法论把复杂工程真正做通、做透。</strong><br/>用系统性思维解决开发中的痛点、堵点与断点——沟通透彻、逻辑通透，帮助普通人稳稳做出完整项目。</p>

<p align="center">
  <a href="README.md">English</a> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img alt="Version" src="https://img.shields.io/badge/version-v0.7.0-0f172a?style=flat-square" />
  <img alt="License" src="https://img.shields.io/badge/license-FSL--1.1--Apache--2.0-2563eb?style=flat-square" />
  <img alt="Go" src="https://img.shields.io/badge/Go-纯单文件-00add8?style=flat-square" />
  <img alt="Platform" src="https://img.shields.io/badge/macOS-深度实测-111827?style=flat-square" />
  <img alt="Telemetry" src="https://img.shields.io/badge/零遥测-zero%20telemetry-16a34a?style=flat-square" />
</p>

<p align="center">
  <a href="docs/media/workbench-zh.mp4">
    <img src="docs/media/workbench-zh.png" alt="Tongtou Matrix 一窗三屏工作台" width="100%" />
  </a>
</p>

<p align="center"><a href="docs/media/workbench-zh.mp4">观看中文界面演示</a></p>

---

## 为什么做这个工具

- **一个模型既写又审，幻觉在，方向偏，洞还在。** 你让单个模型写完代码再给自己打分，它多半顺着你点头。通透矩阵把 Google（AGY）、xAI（Grok）、OpenAI（Codex）——高难问题按需再加第 4 屏 Claude——组合成一把屠龙刀，各自先盲审，再交叉验证（Web 端初次表决后最多追加 3 轮修订复核），阻断项没归零闭合绝不放行，未收敛则如实上报待裁。
- **别再用鼠标在三个终端之间当搬运工。** 一行 `tongtou trio` 直接接管你现成的 iTerm2、Ghostty、系统终端等各类终端；或者一行 `tongtou web --open` 打开本机浏览器三屏工作台。小问题主写席直接答，大活自动拉三席并跑，不用你切窗复制粘贴。
- **周五的周额度，不该死在第八轮「再看一眼」。** 默认要求首次列全问题，后续只核对修复闭合与新增回归，杜绝挤牙膏拉扯。空闲零待机消耗，长任务按步轻装上阵，支持统计的厂商剩余额度与倒计时底栏一眼可见（Grok 总额可查 `/usage`）。
- **直接复用你已有的官方订阅 CLI、API Key 或本地 Ollama。** 无中转、无二次会员、零遥测，纯 Go 单文件二进制，工作台只监听本机 `127.0.0.1`、密钥与本地记录仅存本机。*（调用云端模型时，你发送的提示词与随附上下文直连所选官方服务商。）*
- **大任务敢放心离开座位。** Web 端 CLI 持续输出时自动续命不被总时长掐断（静默工具与 HTTP API/Ollama 仍受各自超时保护）；终端看门狗遇卡死只告警不误杀，按目录开启「受控自主模式」后裸壳退出每席最多重启 2 次，遇到 `rm -rf`、`sudo`、`git push`、`git commit`、信任陌生目录和登录付费一律 0 发键等你确认。

> **和多开 Agent 工具相比有什么不同？**  
> 通透矩阵同样支持多标签页并开多个独立三屏（Web 端 `Ctrl+T` 或终端多标签，各自绑定不同项目并行跑）；不同在于，在*每一个*窗口里，它都让不同厂商的主力模型聚焦同一道难题，独立盲审、交叉互审直至零阻断才定稿。

---

## 快速上手

**前提条件**：macOS（日常深度实机验证；Linux/Windows 已通过交叉编译，实验支持）。`tongtou demo` 免登录离线运行；`tongtou trio` 需本机已装 `tmux` 及所选 CLI（iTerm2 需从未分屏标签启动）；`tongtou web` 支持受支持的已装 CLI、API Key 或本地 Ollama。

```bash
# 1. 运行 4 项离线自证（免登录、不联网）
tongtou demo

# 2. 方式 A — 打开本机三屏浏览器工作台（尝试自动弹出浏览器）
tongtou web --open

# 3. 方式 B — 直接在 iTerm2 / Ghostty / 系统终端等各类终端里开原生一窗三屏
tongtou trio
```

**开箱第一句示范（打开工作台后直接发给三席）：**
> *请你们三个联合审查当前项目：找出最严重的架构、安全或逻辑隐患，各自独立列出问题清单并交叉互审，最后给我一份零分歧的修复方案。*

---

## 默认三席阵容（可自由替换）

| 席位 | 默认 CLI | 分工 |
| --- | --- | --- |
| **左席 · 主写统帅** | `agy`（Gemini 4 Neon） | 统筹拆步、前端交互主写、汇总定盘与收敛把关 |
| **右上 · 审席 A** | `grok`（Grok 4.7） | 独立架构盲审、协议边界与漏洞挑刺 |
| **右下 · 审席 B** | `codex`（GPT-6.3-Astra） | 后端底层/并发主写与冷眼攻防复审 |
| **扩展 · 第 4 屏（按需唤起）** | `AGY 内置 Claude` / 官方 `claude` | 复用 AGY 内置 Claude 时按需唤起（好钢用在刀刃上：顶层 Plan / 发版冷眼终审）；拥有独立官方 Claude 订阅亦可直接换入主三席常驻使用 |

*内置支持 **10 家国内外主流云端厂商 + 本地 Ollama**（严格只读审席需使用支持只读沙箱的 CLI、API 或本地 Ollama）：*  
- **官方订阅 CLI**：AGY（Google）· Grok（xAI）· Codex（OpenAI）· Claude Code（Anthropic）· Gemini CLI · Qwen CLI · Kimi CLI  
- **国内外 API 与本地模型**：DeepSeek · 通义千问 Qwen · Kimi · 智谱 GLM · MiniMax · 豆包 Doubao · OpenAI · xAI Grok · Google Gemini · 本地 Ollama（默认 `127.0.0.1:11434`，零密钥）

---

## 常用命令速查

| 命令 | 用途 |
| --- | --- |
| `tongtou web --open` | 启动本机三屏可视化工作台（默认 `127.0.0.1:17788`；可选 `--locale zh-CN` 或 `en`，优先记忆设置） |
| `tongtou trio [-c] [--autonomous]` | 在 iTerm2 / Ghostty / 系统终端等各类终端启动或 `-c` 续接原生一窗三屏（启动零消耗） |
| `tongtou watch --session SID [--autonomous]` | 零 Token 纯 Go 本会话看门狗 |
| `tongtou bus send / read / wait / seal / status` | 零 Token 本地多向通信总线（`send --summary`、`seal --file`、`wait --timeout` 最长 60m） |
| `tongtou peer "<题面>" [--converge]` | 活跃 Web 多席会话内直连快询（标「未表决」）或 `--converge` 升档五步交叉盲审 |
| `tongtou blade --diff` | 按需唤起第 4 屏冷眼复核/起草 Plan（需提供 `--diff`、`--prompt`、`--prompt-file` 或 `--target-file`） |
| `tongtou demo [--json]` | 4 项离线验真（脱敏、跨厂校验、1 字节篡改拦截、签名包校验） |
| `tongtou update [--check]` | 全球 + 国内镜像 Ed25519 验签一键自升级 |

---

<details>
<summary><strong>三档自然对话与诚实票型规则</strong></summary>

- **单聊直答**：问事实、查代码、改明确小点 → 主写席自己答，0 副席消耗。
- **快问一轮**：说「问问另外两位」（`tongtou peer`）→ 征询一轮意见，界面明确标注 **「未表决」**，绝不冒充共识。
- **正式盲审定盘**：下达正式研发/架构任务或说「审完定稿」（`tongtou peer --converge`）→ 盲写 → 交叉质询 → 初次表决后最多追加 3 轮修订复核 → 核对规范化定盘稿的 16 位 SHA-256 摘要签收 `ACCEPT (blockers=0)`（仍未通过则如实报未收敛）。Web 仅在主写采纳且两席复核俱全时显示 **「主写采纳 + 两席复核」**，缺席或未通过则如实显示 **「复核未齐」**。

</details>

<details>
<summary><strong>受控自主模式与省额度纪律</strong></summary>

- **默认安全档（`自主: 关`）**：看门狗严格只读观察，发现崩溃、等待确认、压缩或卡死只记事件告警，绝不代按键。
- **可选自主档（`--autonomous` / 顶栏 `自主: 开`）**：按规范化工作目录分别记忆偏好（绝非全局生效）。仅对本地只读与单测单次确认框按各 CLI 快捷键放行（Codex `y+Enter`、Claude `1`；AGY/Grok 走工作区受控模式；严禁发 `2`/永久授权）。屏幕命中 `rm -rf`、`sudo`、`chmod`、`chown`、`curl | sh`、`git push`、`git reset`、`git clean`、`git rebase`、`git commit`、`git add`、`tmux kill-session`、信任陌生目录、登录付费时看门狗 0 发键等人。裸壳崩溃自愈每席最多重启 2 次。
- **省额度纪律**：启动零消耗、本地等待零消耗（最长 60m）、主写席 60% 自动压缩、按 CLI 清屏（Codex/AGY 用 `/new`，Grok/Claude 用 `/clear`）、首次列全问题禁挤牙膏。

</details>

<details>
<summary><strong>开发背景与后续路线图</strong></summary>

- **开发背景**：本工具用我们实战打磨数月的多模型协作方法论，仅用一周写就。采用纯 Go 单文件 + 零构建原生 JS/CSS 嵌入架构，不依赖 Node、Python 或任何外部运行时，涉及你本机的每一行代码都透明可审计。
- **路线图（`v0.7.1+`）**：主写席卡死时的三席对称互查互救（硬上限 `max_checkin=1` 防烧额）、用户自定义 `.tongtou/charter.toml`、Windows/Linux 深度实机适配、可选 Git Worktree 隔离分叉模式。

</details>

---

## 许可证

详见 [LICENSE](LICENSE)（`FSL-1.1-Apache-2.0`）。
