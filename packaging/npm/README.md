<h1 align="center"><img src="https://tongtoumatrix.com/assets/logo.jpg" alt="" width="36" /> Tongtou Matrix</h1>

[简体中文](https://gitee.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-CN.md) · [繁體中文](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-TW.md) · [English](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.md) · [官网 / Website](https://tongtoumatrix.com/)

通透矩阵是轻量的纯 Go 单文件工作台，只监听本机回环地址，零遥测。先由不同厂商的模型盲审定稿，再由获授权的本地 CLI 将完整、可编译的源码写入工作区，最后按 Git 提交和差异核对本地实测结果。

Tongtou Matrix is a lightweight, pure Go workbench in one executable. Its web server listens only on loopback and collects no telemetry. Agree on a plan through cross-provider blind review, authorize a local CLI to write buildable source in your workspace, then check test results against the exact Git commit and diff.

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
