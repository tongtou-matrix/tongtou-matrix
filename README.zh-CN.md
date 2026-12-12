<div align="center">
  <img src="assets/logo.jpg" width="84" alt="Tongtou Matrix 七瓣琉璃标志" style="border-radius: 20px;">
  <h1>Tongtou Matrix</h1>
  <p><strong>让多席 AI 工作可查验：验真证据、呈现复核来源，并诚实展示本机状态。</strong></p>
  <p><a href="LICENSE"><img alt="Fair Source: FSL-1.1-Apache-2.0" src="https://img.shields.io/badge/Fair%20Source-FSL--1.1--Apache--2.0-2f7d73"></a></p>
  <p><a href="README.md">English</a> · <strong>简体中文</strong></p>
</div>

Tongtou Matrix 以 **FSL-1.1-Apache-2.0** 授权，属于 Fair Source，
**不是** OSI 认可的 Open Source 许可。完整条款和第三方声明见
[LICENSE](LICENSE) 与 [NOTICE](NOTICE)。

## 60 秒上手

需要 `go.mod` 指定的 Go 版本。Demo 不需要 API Key，也不发出网络请求。

```sh
git clone https://github.com/tongtou-matrix/tongtou-matrix.git
cd tongtou-matrix && go build -trimpath -o tongtou ./cmd/tongtou
./tongtou demo
./tongtou web --open --locale zh-CN
```

在 macOS 和 Linux 的交互终端中，`--open` 会尝试打开浏览器。设置
`CI=true` 或重定向输入输出时，只打印本机链接。请保管好链接，浏览器读取
本次服务的 capability token 后会清除 URL 片段，刷新后可从终端重新打开。

- **实弹验真台**自动执行四项离线检查。篡改按钮对新签的清单改动一个字节，
  展示失配片段和 SHA-256。恢复按钮另签新包。
- **隐私脱敏**仅在本机内存处理日志，JSON 请求体上限为 64 KiB。
  请勿粘贴真实密钥，复制前核对脱敏结果。
- **模型编组与 MCP**列出 5 个官方 CLI 候选和 10 个内置预设。用 Solo 或
  Multi-Seat 预演主写、双审及可选第四席的跨厂判定，不调用模型或改变 CLI 默认值。
  自定义模型只填写环境变量名，配置保留在标签页会话内。可复制 Claude Code、
  Codex、Cursor 的本机 MCP 配置，Codex 用户配置请选 TOML。
- **打包与审计链**提供终端命令并现场验证内存中的 SHA-256 示例链。
  示例链不记录用户操作。

## 封存一个文件

在仓库根目录执行下列命令。把当前二进制目录加入本次终端的 PATH，
即可复制执行输出的完整 `tongtou verify` 命令。

```sh
export PATH="$PWD:$PATH"
tongtou pack --artifact go.mod --worktree . --out "$HOME/tongtou-proof" --task example
```

输入为不超过 16 MiB 的普通文件。`--worktree` 可限定输入根目录。
输出须为 Git 工作树外的新目录或空目录，路径不得含符号链接，输出目录及祖先
不可由组或其他用户写入。临时 Ed25519 测试密钥签发 V2 包，私钥不落盘。
请单独保存原始命令中的信任锚摘要。验真返回 `LOCAL_PASS` 和
`official_pass=false` 表示本地签章有效，未授予独立复核或生产审批。

## CLI 速查

| 命令 | 用途 | 成功 | 失败 |
| --- | --- | ---: | ---: |
| `tongtou --help` | 输出用法；**不代表验真通过** | `0` | — |
| `tongtou --version` | 版本与构建身份 | `0` | — |
| `tongtou demo [--json]` | 四项离线真假验证 | `0` | `1` |
| `tongtou pack --artifact FILE --out DIR [--task ID] [--worktree DIR] [--json]` | 本地签章并打印验真命令 | `0` | `1` |
| `tongtou verify --dir DIR [--anchor PATH --anchor-sha256 HEX] [--json]` | 验真本地证据包 | `0` | `1` |
| `tongtou redact --file PATH` 或 `--stdin` | 脱敏本地输入 | `0` | `1` |
| `tongtou seats [--check-version] [--json]` | 发现 5 个 CLI 和 10 个预设 | `0` | `1` |
| `tongtou observe [--json]` | 查看本地审计链样例 | `0` | `1` |
| `tongtou transcript --demo [--json]` | 临时加密记录演示 | `0` | `1` |
| `tongtou mcp` | 只读本地 MCP stdio 服务 | `0` | `1` |
| `tongtou web [--open] [--addr 127.0.0.1:0] [--locale en\|zh-CN]` | 启动本机工作台 | `0` | `1` |

退出码只有 `0` 和 `1`：`0` 表示命令完成或按公开规则验真通过；`1` 表示
校验未通过或用法错误，具体原因见诊断输出。本地通过**不等于**外部人工审批、
服务商登录、可用额度或真实业务授权。`seats` 默认只检查 PATH 和预设环境变量是否存在，Ollama 免密钥；只有显式
传入 `--check-version` 才执行外部 CLI 的版本命令，且绝不自动安装。
PATH 候选返回的版本是程序自报，不能据此证明它来自官方供应商。

<details>
<summary>架构与发行边界</summary>

```text
cmd/tongtou         CLI、Demo、验真、MCP、本机 Web
    │
    ├── evidence + seal + provenance  签名证据与复核规则
    ├── redact + transcript           本地隐私与加密记录
    ├── observe + ipc                  审计快照与只读 MCP
    ├── adapter + protocol + i18n      公开集成契约
    └── brand + web                    品牌身份与内嵌工作台
```

首批发行展示 12 项可见源码组件。其他组件计划后续分批开放，不属于当前发行包；
商业托管云服务有独立产品边界。本仓不包含私有引擎模块。

</details>

<details>
<summary>常见问题</summary>

**Demo 会连接服务商或使用真实密钥吗？** 不会。它在临时目录中现签合成证据，
退出时清理。

**发现 `claude`、`codex` 等 CLI 就代表就绪吗？** 不代表。发现路径只是文件
系统观察；登录、额度和上游路由均为 `unverified`，需要使用者另行核实。

**工作台可以暴露到局域网吗？** Web 命令只接受 loopback 地址，API 还需要
单次 token。

**FSL 是 Open Source 许可吗？** 不是。它是 Fair Source 许可，未来 Apache 2.0
授权见 [LICENSE](LICENSE)。

</details>

漏洞报告见 [SECURITY.md](SECURITY.md)。普通问题可通过 GitHub Issues 反馈。
