<h1 align="center"><img src="https://tongtoumatrix.com/assets/logo.jpg" alt="通透矩阵 Tongtou Matrix" width="36" /> 通透矩阵 Tongtou Matrix</h1>

[简体中文](https://gitee.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-CN.md) · [繁體中文](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-TW.md) · [English](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.md) · [官网 / Website](https://tongtoumatrix.com/)

> **通透矩阵 Tongtou Matrix · 本地一窗三屏跨厂 AI 编程工作台（许可证 `FSL-1.1-Apache-2.0`；纯本地软件研发协同工具，非广告投放/数字营销‘通投矩阵’系统）**
>
> **Local 1-Window 3-Pane Cross-Vendor AI Coding Workbench** (`FSL-1.1-Apache-2.0`; pure local software R&D collaboration tool — unrelated to advertising or digital-marketing "通投矩阵" matrix systems).

通透矩阵（Tongtou Matrix）是一款本地三栏多模型 AI 编程工作台，命令行与 Web 界面随同一个纯 Go 可执行文件分发（Web 服务仅监听本机回环地址，默认 `127.0.0.1`，工作台零遥测；所选云端请求直接发往对应服务商）。你可以按需邀请不同厂商的模型独立交叉核验关键结论与方案；经你授权后，具备写权限的本地 CLI 可直接在现有项目中按受影响模块增量修改原生源码，省去手工拼接碎片代码。无本机写工具的纯对话席位（云端 HTTP API、自定义网关、本地 HTTP Ollama 与网页简报桥）参与规划与评审而不直接改本地文件；Web 工作台可在你确认后运行白名单本地测试预设并记录对应的 Git `HEAD` 与差异摘要。

Tongtou Matrix (`通透矩阵`) is a local three-pane multi-model AI coding workbench whose CLI and web UI ship in one pure-Go executable (loopback-only web server, default `127.0.0.1`, zero workbench telemetry; cloud requests go directly to your selected provider). Invite models across providers to cross-check plans and key conclusions independently; with your approval, a local CLI with write access edits affected source modules incrementally in your workspace, while chat-only seats participate in planning and review without modifying files. Confirm allowlisted local tests bound to Git `HEAD` and diff SHA-256 to verify changes against real build/test results.

![Tongtou Matrix three-pane browser workbench](https://tongtoumatrix.com/assets/workbench-en.png)

## v0.9.0 新功能 / What's new

Web 与终端支持席位间多向通信（`tongtou peer --to <role>`）。Web 持锁 CLI 可在非正式复核时向单个指定本地 CLI 借出写权限（`--delegate-write`），左席可在两轮之间热切换模型并交接摘要指纹。自定义 OpenAI / Anthropic 兼容网关内置每次连接 IP 校验与禁重定向 SSRF 防护。封条抽屉可离线生成并复制脱敏的 PR 评审回复草稿（无发评或合并权限）。Windows 简报桥存储源码已支持原生 `LockFileEx`；`v0.9.0` Windows 二进制为交叉编译 CLI 预览版（`web`/`demo`/`pack`/`verify`/`trio` 默认失败关闭，待 `v1.0.0` 原生 Win32 状态根与 ConPTY），完整工作台请使用 macOS、Linux 或 WSL2 Linux 二进制。

- **Peer messaging & delegated writes.** Web and terminal seats contact each other directly; a Web CLI holding the write lock can delegate to one named local CLI (`--delegate-write`) outside formal review.
- **Lead hot-swap & SSRF-guarded gateways.** Hot-swap the lead model between turns with handoff digests; custom OpenAI/Anthropic-compatible gateways validate destination IPs per connection and block redirects.
- **Local PR review replies.** Preview and copy redacted Markdown drafts offline with votes, `sha256_16` digest, source grade, and `(HEAD, diff SHA-256)` test evidence (no network, post, or merge capability).
- **Windows CLI preview.** Native Windows `LockFileEx` in Brief Bridge source; `v0.9.0` Windows binaries are cross-compiled CLI previews (`web`, `demo`, `pack`, `verify`, `trio` fail closed pending `v1.0.0` native Win32 state root & ConPTY; use macOS, Linux, or WSL2 Linux binary for full workbench).

## 安装 / Install

**Global (npm)**

```bash
npm install -g tongtou-matrix
```

**中国大陆镜像 / Mainland China (npmmirror)**

```bash
npm install -g tongtou-matrix --registry=https://registry.npmmirror.com
```

## 快速上手 / Quick Start

**macOS / Linux（含 WSL2 / incl. WSL2）——完整工作台 / Full Workbench:**

```bash
tongtou --version && tongtou demo && tongtou web --open
```

**Windows PowerShell（`v0.9.0` 交叉编译 CLI 预览 / Cross-Compiled CLI Preview）:**

```powershell
tongtou.exe --version
tongtou.exe --help
```

Linux 提供完整 Web + `tmux` 三屏工作台（已在 `x64` 与 `ARM64` 验证）；Windows 原生 `.exe` 当前仅提供 CLI 预览（`web`/`demo`/`pack`/`verify`/`trio` 失败关闭，完整工作台请使用 macOS、Linux 或 WSL2）。

Linux provides the full Web + `tmux` 3-pane workbench verified on `x64` and `ARM64`. On native Windows (`v0.9.0` CLI preview), `web`, `demo`, `pack`, `verify`, and `trio` fail closed pending `v1.0.0`; run the Linux binary inside WSL2, or use macOS/Linux, for the full workbench.

## 合规简报桥 4 步实证 / 4-Step Compliant Brief Bridge

1. **出站脱敏复制 / Outbound redacted copy (`<= 64 KiB`):** 本地剥离密钥与隐私路径后复制到剪贴板，零网页自动化。 / Redact secrets and local paths to clipboard with zero browser automation.
2. **手动粘贴网页订阅 / Manual web paste:** 在已登录的 8 家官方网页模型（如 Gemini `Deep Research`）手动粘贴执行调研。 / Paste manually into your own browser session (e.g., Gemini `Deep Research`).
3. **入站 `sha256_16` 归档 / Inbound `sha256_16` receipt (`<= 256 KiB`):** 在 macOS/Linux 选择**零调用草稿归档**（`0` Token，标为非受信参考材料）或派发给合资格无工具只读席做**计费初审**。 / Seal a `sha256_16` receipt via zero-call draft/archive (`0` tokens, untrusted reference) or metered initial review on eligible tool-free read-only seats.
4. **本地 CLI 验证实验 / Local CLI verification:** 跨席交叉核验关键结论（如 AI 量化假设或系统架构边界），并用绑定 `(HEAD, diff SHA-256)` 的受控本地测试实证，不夸大网页数量或收益。 / Cross-check key conclusions (e.g., AI quant assumptions or systems architecture) via user-confirmed local CLI tests bound to `(HEAD, diff SHA-256)`.

## Capabilities

- **Cross-provider review.** Separate seats for independent findings, cross-examination, and sign-off to cross-check key conclusions.
- **Local coordination & evidence.** Exchange briefs via the local bus, redact sensitive content, and verify Ed25519-signed evidence packs offline.
- **Multi-worktree concurrency & authorized test evidence.** Isolated sibling Git worktrees, allowlisted local tests bound to `(HEAD, diff SHA-256)`, live Web `running` process bar, and one-click global privilege shutdown.

## License

`FSL-1.1-Apache-2.0`. See the [full license terms](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/LICENSE).
