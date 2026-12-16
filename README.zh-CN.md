<p align="center">
  <img src="web/logo.jpg" alt="Tongtou Matrix" width="76" />
</p>

<h1 align="center">Tongtou Matrix · 通透矩阵</h1>

<p align="center">
  <strong>同一道难题，三家官方模型一个窗里互相挑刺，辩到零阻断才交给你。</strong>
</p>

<p align="center">
  <a href="README.md">English</a> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img alt="Version" src="https://img.shields.io/badge/version-v0.7.0-0f172a?style=flat-square" />
  <img alt="Go" src="https://img.shields.io/badge/Go-纯单文件-00add8?style=flat-square" />
  <img alt="Platform" src="https://img.shields.io/badge/macOS-深度实测-111827?style=flat-square" />
  <img alt="Telemetry" src="https://img.shields.io/badge/零遥测-0%20上传-16a34a?style=flat-square" />
</p>

<p align="center">
  <img src="web/hero.jpg" alt="Tongtou Matrix 一窗三屏工作台" width="100%" />
</p>

---

## 为什么做这个工具

- **一个模型既写又审，洞还在。** 你让单个模型写完代码再给自己打分，它多半顺着你点头。通透矩阵把 Google（AGY）、xAI（Grok）、OpenAI（Codex）——高难问题按需再加第 4 屏 Claude——按在同一份改动上，各自先盲审，再互相挑刺，阻断项没归零绝不放行。
- **别再用鼠标在三个终端之间当搬运工。** 一行 `tongtou trio` 直接接管你现成的 iTerm2、Ghostty 或 tmux；或者一行 `tongtou web --open` 打开本机浏览器三屏工作台。小问题主写席直接答，大活自动拉三席并跑，不用你切窗复制粘贴。
- **周五的周额度，不该死在第八轮「再看一眼」。** 默认强制首轮一次性列全问题，后续只验闭合与新回归，杜绝 AI 挤牙膏来回拉扯。空开窗 0 消耗，等队友走本地总线 0 消耗，各家剩余额度与水位底栏一眼可见。
- **直接用你已经付过钱的官方 CLI。** 无中转、无二次会员、零遥测，纯 Go 单文件二进制，工作台只监听本机 `127.0.0.1`。代码、密钥与本地会话全部留在你电脑里。*（调用云端模型时，你发送的提示词与上下文直连所选官方服务商。）*
- **长活敢放心离开座位。** 只要 CLI 还在吐字或跑工具，这一轮就自动续命不被超时砍死（连续静默 8 分钟 / 主写席 15 分钟才停）。可选按目录开启「受控自主模式」，`rm -rf`、`sudo`、`git push`、`git commit`、信任陌生目录和登录付费一律硬停等你确认。

> **和多开 Agent 工具相比有什么不同？**  
> 通透矩阵同样支持多标签页并开多个独立三屏（Web 端 `Ctrl+T` 或终端多标签，各自绑定不同项目并行跑）；不同在于，在*每一个*窗口里，它都让不同厂商的主力模型盯死同一道硬骨头、互相挑刺辩到零阻断才定稿。

---

## 30 秒上手

**前提条件**：macOS（日常深度实机验证；Linux/Windows 已通过交叉编译，实验支持），本机已登录至少一个官方 CLI（`agy`、`grok`、`codex` 或 `claude`）。

```bash
# 1. 离线 4 秒自证（无需任何 API Key，不联网）
tongtou demo

# 2. 方式 A — 打开本机三屏浏览器工作台（自动弹出浏览器）
tongtou web --open

# 3. 方式 B — 直接在 iTerm2 / Ghostty / tmux 里开原生一窗三屏
tongtou trio
```

**拿手边下一份改动试试：**
> *请你们三个审这份 diff：超时重试会不会导致重复扣款？指出具体代码路径、边界漏洞和能抓出问题的测试用例。*

---

## 默认三席阵容（全部可自由替换）

| 席位 | 默认 CLI | 分工 |
| --- | --- | --- |
| **左席 · 主写统帅** | `agy`（Gemini 4 Neon） | 统筹拆步、前端交互主写、汇总定盘与收敛把关 |
| **右上 · 审席 A** | `grok`（Grok 4.7） | 独立架构盲审、协议边界与漏洞挑刺 |
| **右下 · 审席 B** | `codex`（GPT-6.3-Astra） | 后端底层/并发主写与冷眼攻防复审 |
| **扩展 · 第 4 屏（按需唤起）** | `claude`（Sonnet / Opus 5.5） | 通过 `tongtou blade` 按需唤起，专做顶层 Plan 首稿与发版前冷眼终审 |

*无厂商绑定：任意席位随时可切为 Claude、Gemini、Qwen、Kimi 或任意 OpenAI 兼容接口。*

---

## 常用命令速查

| 命令 | 用途 |
| --- | --- |
| `tongtou web [--open] [--worktree DIR] [--locale zh-CN\|en]` | 启动本机三屏可视化工作台（`127.0.0.1:17788`，自动识别浏览器语言） |
| `tongtou trio [-c] [--backend auto\|iterm2\|tmux] [--autonomous]` | 在 iTerm2 / Ghostty / tmux 启动或 `-c` 续接原生一窗三屏（空开窗 0 消耗） |
| `tongtou watch --session SID [--autonomous \| --no-autonomous]` | 零 Token 纯 Go 本会话看门狗 |
| `tongtou bus <send\|read\|wait\|seal\|status> [--session SID]` | 零 Token 本地多向通信总线与口径 A `sha256_16` 封印 |
| `tongtou peer [--to all\|lead\|deputy_a\|deputy_b\|blade] [--converge] "<题面>"` | 席位间直连快询（标「未表决」）或 `--converge` 升档五步交叉盲审 |
| `tongtou blade [--mode audit\|plan] [--diff]` | 按需唤起第 4 屏冷眼复核/起草 Plan（自动瘦身 diff 喂料） |
| `tongtou demo [--json]` | 4 项离线验真（脱敏、跨厂校验、1 字节篡改拦截、签名包校验） |
| `tongtou update [--check] [--source auto\|global\|cn]` | 全球 + 国内镜像 Ed25519 验签一键自升级 |

---

<details>
<summary><strong>三档自然对话与诚实票型规则</strong></summary>

- **单聊直答**：问事实、查代码、改明确小点 → 主写席自己答，0 副席消耗。
- **快问一轮**：说「问问另外两位」（`tongtou peer`）→ 征询一轮意见，界面明确标注 **「未表决」**，绝不冒充共识。
- **正式盲审定盘**：下达正式研发/架构任务或说「审完定稿」（`tongtou peer --converge`）→ 盲写 → 交叉质询 → 集中修平 → 同份摘要全票 `ACCEPT (blockers=0)`。Web 仅在主写采纳且两席复核俱全时显示 **「主写采纳 + 两席复核」**，缺席则如实显示 **「复核未齐」**。

</details>

<details>
<summary><strong>受控自主模式与省额度纪律</strong></summary>

- **默认安全档（`自主: 关`）**：看门狗严格只读守望，发现崩溃、等待确认、压缩或卡死只记事件告警，绝不代按键。
- **可选自主档（`--autonomous` / 顶栏 `自主: 开`）**：严格按当前工作目录生效（换目录自动失效）。仅对本地只读与单测单次确认框按各 CLI 快捷键放行（Codex `y+Enter`、Claude `1`；AGY/Grok 走工作区受控模式；严禁发 `2`/永久授权）。遇到 `rm -rf`、`sudo`、`chmod`、`chown`、`curl | sh`、`git push`、`git reset`、`git clean`、`git rebase`、`git commit`、`git add`、`tmux kill-session`、信任陌生目录、登录付费一律硬停等人。裸壳崩溃自愈每席最多 2 次。
- **省额度纪律**：空开窗 0 Token、本地等待 0 Token（最长支持 60m）、主写席 60% 自动压缩、按 CLI 清屏（Codex/AGY 用 `/new`，Grok/Claude 用 `/clear`）、首轮全要素提清禁挤牙膏。

</details>

<details>
<summary><strong>开发背景与后续路线图</strong></summary>

- **开发背景**：本工具用我们实战打磨数月的多模型协作方法论，仅用一周写就。采用纯 Go 单文件 + 零构建原生 JS/CSS 嵌入架构，不依赖 Node、Python 或任何外部运行时，涉及你本机的每一行代码都透明可审计。
- **路线图（`v0.7.1+`）**：主写席卡死时的三席对称互查互救（硬上限 `max_checkin=1` 防烧额）、用户自定义 `.tongtou/charter.toml`、Windows/Linux 深度实机适配、可选 Git Worktree 隔离分叉模式。

</details>

---

## 许可证

详见 [LICENSE](LICENSE)。
