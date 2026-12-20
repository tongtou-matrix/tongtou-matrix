<h1 align="center"><img src="https://tongtoumatrix.com/assets/logo.jpg" alt="" width="36" /> Tongtou Matrix</h1>

Run AI tools from different providers side by side in one three-pane workbench. Coordinate implementation, get independent reviews, and verify evidence locally with the `tongtou` CLI.

[Website](https://tongtoumatrix.com/) · [简体中文文档](https://gitee.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-CN.md) · [GitHub](https://github.com/tongtou-matrix/tongtou-matrix)

![Tongtou Matrix three-pane browser workbench](https://tongtoumatrix.com/assets/workbench-en.png)

## Install

**Global (npm)**

```bash
npm install -g tongtou-matrix
```

**Mainland China (npmmirror)**

```bash
npm install -g tongtou-matrix --registry=https://registry.npmmirror.com
```

## Quickstart

```bash
tongtou --version && tongtou demo  # Run the offline checks with no sign-in
tongtou web --open                # Open the local browser workbench
tongtou trio                      # Launch the three-pane terminal workspace
```

Use your own supported provider CLIs, API keys, or local Ollama with the browser workbench. For the terminal workspace, install the CLIs you want to run and use tmux or native iTerm2 on macOS.

## Capabilities

- **Cross-provider review.** Give reviewers separate seats for independent findings, cross-examination, and sign-off.
- **Local coordination.** Exchange briefs and findings between terminal seats through the local message bus.
- **Evidence verification.** Redact sensitive content, seal signed evidence packs, and verify their integrity offline.

## License

FSL-1.1-Apache-2.0. See the license in the [source repository](https://github.com/tongtou-matrix/tongtou-matrix).
