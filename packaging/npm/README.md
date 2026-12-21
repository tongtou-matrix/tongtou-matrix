<h1 align="center"><img src="https://tongtoumatrix.com/assets/logo.jpg" alt="" width="36" /> Tongtou Matrix</h1>

[简体中文](https://gitee.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-CN.md) · [繁體中文](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-TW.md) · [English](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.md) · [官网 / Website](https://tongtoumatrix.com/)

通透矩阵是本地三栏工作台，可协同使用不同厂商的 AI 工具，汇总独立复核意见，并用 `tongtou` CLI 封存和验证证据。

Tongtou Matrix is a local three-pane workbench for AI tools from different providers. Coordinate tasks, collect independent reviews, and seal and verify evidence with the `tongtou` CLI.

![Tongtou Matrix three-pane browser workbench](https://tongtoumatrix.com/assets/workbench-en.png)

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
