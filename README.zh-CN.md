<div align="center">
  <img src="assets/logo.jpg" width="84" alt="Tongtou Matrix 七瓣琉璃标志" style="border-radius: 20px;">
  <h1>Tongtou Matrix</h1>
  <p><strong>预览 AI 任务，查看多席复核的独立性，验真本地证据。</strong></p>
  <p><a href="LICENSE"><img alt="Fair Source: FSL-1.1-Apache-2.0" src="https://img.shields.io/badge/Fair%20Source-FSL--1.1--Apache--2.0-2f7d73"></a></p>
  <p><a href="README.md">English</a> · <strong>简体中文</strong></p>
</div>

Tongtou Matrix 采用 **Fair Source (FSL-1.1-Apache-2.0)** 许可。
该许可未获 OSI 开源认证。完整条款和第三方声明见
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
本次服务的能力令牌后立即从 URL 移除，并通过当前标签页的 `sessionStorage`
在刷新时复用。若浏览器禁用该存储，请重新打开原链接。页面不持久保存任务和布局偏好。

## 四个工作区

打开页面只读取路由目录、快照和历史。运行前须手动确认，切换语言或主题不会重发任务。

- **工作台**支持单席，也可由主写席和两个审席并行处理，按需增设第四席。
  先试 `sim:offline`，检查脱敏后的提示词、目标主机和费用，120 秒内确认运行，
  再查看独立性判定并封存结果。
- **证据**可打包最大 16 MiB 的文件。请单独保存信任锚 SHA-256，用它验真历史包。
  1 字节篡改实验只改动临时样本。
- **记录**展示持久化 SHA-256 审计链事件与 AEAD 加密会话。可脱敏导出记录、
  预览清理范围后确认删除，或在内存中脱敏日志。
- **连接**按类型列出 16 条路由，可复制 CLI 安装命令，以及 Claude Code、
  Codex（TOML）和 Cursor 的客户端配置。本地 MCP 自检调用 `initialize` 和
  `tools/list`。自定义模型草稿仅在当前页面暂存，不参与运行。

## 离线运行与复核

构建完成后，在仓库根目录执行下列命令。

```sh
export PATH="$PWD:$PATH"
printf 'Check the release notes for omissions.\n' | tongtou run --stdin
tongtou run --route sim:offline --prompt-file go.mod --transcript --seal
tongtou review --prompt-file go.mod --author sim:offline --reviewer sim:offline --reviewer sim:offline
tongtou observe --json
tongtou transcript status
```

`--stdin` 和 `--preview` 只生成预览。使用文件运行时，请核对计划再输入一次性的
`preview_id`。多席各自收到相同的脱敏任务与对应角色前缀，演练结果不构成独立审批。
`--transcript` 保存加密会话，`--seal` 封存已完成的运行结果。

默认状态目录为 `~/.tongtou`，可用 `--state-dir DIR` 选择 Git 之外的私有目录（0700）。
通过 `tongtou transcript export --session ID` 导出脱敏记录。
执行 `tongtou transcript purge-preview --session ID` 核对清理范围后，
将返回的摘要填入 `tongtou transcript purge --session ID --scope-digest HEX --confirm`
确认删除。范围变化后需要重新预览。

`local:ollama` 要求本机服务正在运行且模型可用。计量出站的 `api:*` 路由要求
`run`、`review` 或 `web` 显式开启 `--allow-metered`，同时设置对应的厂商环境变量，
并在状态目录的 `rates.json` 中指定路由费率。格式见 `tongtou run --help`。
切勿在页面输入密钥。本地估算不限制厂商实际收费。

## 封存一个文件

二进制已在 PATH 中时，签章后可直接复制执行输出的 `tongtou verify` 命令。

```sh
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
| `tongtou --help` | 仅输出用法 | `0` | — |
| `tongtou --version` | 版本与构建身份 | `0` | — |
| `tongtou demo [--json]` | 四项离线真假验证 | `0` | `1` |
| `tongtou pack --artifact FILE --out DIR [--task ID] [--worktree DIR] [--json]` | 本地签章并打印验真命令 | `0` | `1` |
| `tongtou verify --dir DIR [--anchor PATH --anchor-sha256 HEX] [--json]` | 验真本地证据包 | `0` | `1` |
| `tongtou redact --file PATH` 或 `--stdin` | 脱敏本地输入 | `0` | `1` |
| `tongtou seats [--json]` | 发现 5 个 CLI 和 10 个预设 | `0` | `1` |
| `tongtou run --prompt-file FILE [--route ROUTE] [--model OLLAMA_MODEL]` | 单席预览与确认 | `0` | `1` |
| `tongtou review --prompt-file FILE --author ROUTE --reviewer ROUTE --reviewer ROUTE [--blade ROUTE]` | 三席或四席复核同一任务 | `0` | `1` |
| `tongtou observe [--demo] [--json]` | 验证持久审计链或运行独立示例 | `0` | `1` |
| `tongtou transcript status` | 查看加密存储，导出和清理可选 `--session ID` 或 `--all` | `0` | `1` |
| `tongtou transcript --demo [--json]` | 临时加密记录演示 | `0` | `1` |
| `tongtou mcp` | 只读本地 MCP stdio 服务 | `0` | `1` |
| `tongtou web --open [--addr 127.0.0.1:0] [--locale en\|zh-CN]` | 启动本机工作台，省略 `--open` 可手动打开 | `0` | `1` |

退出码 `0` 表示命令完成或按公开规则验真通过。`1` 表示命令失败或用法错误，
具体原因见诊断输出。本地通过不代表外部人工审批、服务商登录、可用额度或真实业务授权。
`seats` 只检查 PATH 和预设环境变量是否存在，Ollama 免密钥。
发现过程不会运行或安装外部 CLI，`--check-version` 已禁用。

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

首批发行展示 12 项可见源码组件。其他组件计划后续分批开放，不属于当前发行包。
商业托管云服务有独立产品边界。本仓不包含私有引擎模块。

</details>

<details>
<summary>常见问题</summary>

**Demo 会连接服务商或使用真实密钥吗？** 不会。它在临时目录中现签合成证据，
退出时清理。

**发现 `claude`、`codex` 等 CLI 就代表就绪吗？** 不代表。发现路径只是文件
系统观察。登录、额度和上游路由均为 `unverified`，需要使用者另行核实。

**工作台可以暴露到局域网吗？** Web 命令只接受 loopback 地址，调用 API
还需要本次服务启动时生成的能力令牌。

**FSL 是 Open Source 许可吗？** 不是。它是 Fair Source 许可，未来 Apache 2.0
授权见 [LICENSE](LICENSE)。

</details>

漏洞报告见 [SECURITY.md](SECURITY.md)。普通问题可通过 GitHub Issues 反馈。
