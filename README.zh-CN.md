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
./tongtou web
```

Web 命令会打印含单次 capability token 的本机 loopback 链接。浏览器读取
URL fragment 中的 token 后会清除 fragment。Solo / Multi-Seat 只改变页面视图，
不改变 CLI 默认行为。

## 六项核心能力

- **运行时现签离线 Demo**：临时生成 Ed25519 密钥和当前时间戳，实证合法包
  通过、篡改包被拒绝。
- **复核来源判定**：按公开规则区分同厂自审与跨厂独立复核。
- **本地强制脱敏**：输出前清除凭据与宿主机路径片段。
- **证据包验真**：离线检查结构、哈希、签名及可选的 pinned trust anchor。
- **只读可观测性**：显示本地健康快照，验证 SHA-256 审计链。
- **本机驾驶舱**：内嵌静态资源、仅 loopback 监听、API capability token，
  明确区分 CLI 文件存在与账户状态未核实。

## CLI 速查

| 命令 | 用途 | 成功 | 失败 |
| --- | --- | ---: | ---: |
| `tongtou --help` | 输出用法；**不代表验真通过** | `0` | — |
| `tongtou --version` | 版本与构建身份 | `0` | — |
| `tongtou demo [--json]` | 四项离线真假验证 | `0` | `1` |
| `tongtou verify --dir DIR [--anchor PATH --anchor-sha256 HEX] [--json]` | 验真本地证据包 | `0` | `1` |
| `tongtou redact --file PATH` 或 `--stdin` | 脱敏本地输入 | `0` | `1` |
| `tongtou seats [--check-version] [--json]` | 发现官方 CLI 候选 | `0` | `1` |
| `tongtou observe [--json]` | 查看本地审计链样例 | `0` | `1` |
| `tongtou transcript --demo [--json]` | 临时加密记录演示 | `0` | `1` |
| `tongtou mcp` | 只读本地 MCP stdio 服务 | `0` | `1` |
| `tongtou web [--addr 127.0.0.1:0] [--locale en\|zh-CN]` | 启动本机驾驶舱 | `0` | `1` |

退出码只有 `0` 和 `1`：`0` 表示命令完成或按公开规则验真通过；`1` 表示
校验未通过或用法错误，具体原因见诊断输出。本地通过**不等于**外部人工审批、
服务商登录、可用额度或真实业务授权。`seats` 默认仅检查文件系统；只有显式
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
    └── brand + web                    品牌身份与内嵌驾驶舱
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

**驾驶舱可以暴露到局域网吗？** Web 命令只接受 loopback 地址，API 还需要
单次 token。

**FSL 是 Open Source 许可吗？** 不是。它是 Fair Source 许可，未来 Apache 2.0
授权见 [LICENSE](LICENSE)。

</details>

漏洞报告见 [SECURITY.md](SECURITY.md)。普通问题可通过 GitHub Issues 反馈。
