<h1 align="center"><img src="https://tongtoumatrix.com/assets/logo.jpg" alt="" width="36" /> Tongtou Matrix</h1>

[简体中文](https://gitee.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-CN.md) · [繁體中文](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-TW.md) · [English](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.md) · [官网 / Website](https://tongtoumatrix.com/)

通透矩阵（Tongtou Matrix）是一款本地三栏多模型 AI 编程工作台，命令行与 Web 界面随同一个纯 Go 可执行文件分发（Web 服务仅监听本机回环地址，默认 127.0.0.1，工作台零遥测；所选云端请求发往对应服务商）。你可以按需邀请不同厂商的模型独立复核方案；经你授权后，具备写权限的本地 CLI 可直接在现有项目中按受影响模块增量修改原生源码，省去手工拼接碎片代码的步骤。无本机写工具的纯对话席位（云端 HTTP API、自定义网关、本地 HTTP Ollama 与网页简报桥）可参与规划与评审，不直接改动本地文件。Web 工作台可在你确认后运行支持的白名单本地测试预设并记录对应的 Git HEAD 与差异摘要；请按实际构建与测试结果验收。

Tongtou Matrix is a local three-pane multi-model AI coding workbench whose CLI and web UI ship in one pure-Go executable (loopback-only web server, default 127.0.0.1, zero workbench telemetry; cloud requests go to your selected provider). You can invite models from different providers to review plans independently; with your approval, a local CLI with write access edits affected source modules incrementally in your existing project, saving manual fragment stitching. Chat-only seats without local file-write tools (cloud HTTP APIs, custom gateways, local HTTP Ollama, and the Brief Bridge) participate in planning and review without modifying local files. With your confirmation, the web workbench runs supported allowlisted local test presets and records the corresponding Git HEAD and diff digest — verify every change against actual build and test results.

![Tongtou Matrix three-pane browser workbench](https://tongtoumatrix.com/assets/workbench-en.png)

## v0.9.0 新功能 / What's new

Web 与终端支持席位间多向通信。Web 持锁 CLI 可向单个本地 CLI 借出写权限，左席可在两轮之间热切换模型。自定义 OpenAI / Anthropic 兼容网关内置 SSRF 防护。封条抽屉可离线生成并复制脱敏的 PR 评审回复草稿，未收敛或缺少匹配实测时会标明，无发评或合并权限。Windows 简报桥存储代码已支持原生 `LockFileEx`，二进制仍为交叉编译预览版。依赖 `state_dir` 的完整工作台请使用 macOS 或 Linux。

- **Peer messaging.** Web and terminal seats can contact each other directly. A Web CLI holding the write lock can delegate to one named local CLI with `--delegate-write` outside formal review.
- **Model choice.** Hot-swap the lead model between turns. Custom OpenAI- and Anthropic-compatible gateways check destinations on every connection and block redirects to prevent SSRF.
- **Local PR review replies.** Preview and copy redacted Markdown with votes, the synthesis digest, source grade and test evidence. Drafts flag incomplete reviews and missing or stale test results. Drafting works offline and cannot post or merge.
- **Windows preview.** Brief Bridge storage code now supports native Windows `LockFileEx`. Windows binaries remain cross-compiled previews. Use macOS or Linux for the full workbench with persistent `state_dir` support.

## 安装 / Install

**Global (npm)**

```bash
npm install -g tongtou-matrix
```

**中国大陆镜像 / Mainland China (npmmirror)**

```bash
npm install -g tongtou-matrix --registry=https://registry.npmmirror.com
```

Windows (cross-compiled preview) / Windows（交叉编译预览）

## 快速上手 / Quick Start

```bash
tongtou --version && tongtou demo && tongtou web --open
```

离线演示无需登录。浏览器工作台支持已安装且受支持的 CLI、API Key 和本地 Ollama。

The offline demo needs no sign-in. Use supported installed CLIs, API keys, or local Ollama with the browser workbench. Run `tongtou trio` for terminal panes in tmux or native iTerm2 on macOS.

## Capabilities

- **Cross-provider review.** Give reviewers separate seats for independent findings, cross-examination, and sign-off.
- **Local coordination.** Exchange briefs and findings between terminal seats through the local message bus.
- **Evidence verification.** Redact sensitive content, seal signed evidence packs, and verify their integrity offline.
- **Compliant Brief Bridge & charter.** Bidirectional redaction bridge for 8 official web models (macOS/Linux archive & tool-free blind review, zero browser automation) plus fail-closed `.tongtou/charter.toml` display copy.
- **Multi-worktree concurrency & authorized test evidence (`v0.8.0`).** Create, switch, and safely clean sibling Git worktrees with isolated write locks; run allowlisted local test commands bound to `(HEAD, diff SHA-256)` with a live Web `running` process bar and one-click global privilege shutdown.

## License

FSL-1.1-Apache-2.0. See the license in the [full license terms](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/LICENSE).
