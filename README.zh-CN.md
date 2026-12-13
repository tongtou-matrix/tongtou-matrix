<div align="center">
  <img src="assets/logo.jpg" width="76" alt="Tongtou Matrix 七瓣光学晶核标志" style="border-radius: 18px;">
  <h1>Tongtou Matrix</h1>
  <p><strong>一窗三屏跨厂商 AI 协同工作台 —— 独立盲写 · 交叉质询 · 归零定盘 · 本机防篡改封存。</strong></p>
  <p>
    <a href="LICENSE"><img alt="Fair Source: FSL-1.1-Apache-2.0" src="https://img.shields.io/badge/Fair%20Source-FSL--1.1--Apache--2.0-10b981"></a>
    <img alt="Go 1.24+" src="https://img.shields.io/badge/Go-1.24%2B-00ADD8">
    <img alt="15+ 模型" src="https://img.shields.io/badge/%E6%A8%A1%E5%9E%8B-5%20%E5%AE%98%E6%96%B9%20CLI%20%2B%2010%20%E4%B8%BB%E6%B5%81%20API-6366f1">
    <img alt="零遥测" src="https://img.shields.io/badge/%E9%9A%90%E7%A7%81-%E4%BB%85%E6%9C%AC%E6%9C%BA%20Loopback%20%C2%B7%20%E9%9B%B6%E9%81%A5%E6%B5%8B-334155">
    <img alt="双语三主题" src="https://img.shields.io/badge/Web%20IDE-%E7%AE%80%E4%BD%93%E4%B8%AD%E6%96%87%20%C2%B7%20EN-a855f7">
  </p>
  <p><a href="README.md">English</a> · <strong>简体中文</strong></p>
</div>

<p align="center">
  <img src="assets/cockpit-preview.jpg" width="100%" alt="Tongtou Matrix 一窗三屏跨厂商交叉定盘工作台实机预览">
</p>

> [!NOTE]
> **许可说明**：Tongtou Matrix 采用 **Fair Source（[FSL-1.1-Apache-2.0](LICENSE)）** 协议发行（非 OSI 认证开源协议；每个版本发布满两年后自动转为 Apache 2.0）。详见 [LICENSE](LICENSE) 与 [NOTICE](NOTICE)。

## 核心亮点

- **真「一窗三屏」可视化驾驶舱**：在浏览器内 1:1 还原高阶终端黄金分屏 —— 左屏主写席（通高 52%）+ 右上架构审席 A + 右下安全审席 B，按需一键唤出 **`+1 第 4 刀刃专席`（2×2 左侧上下分屏）**；支持自由拖拽分屏比例、席位独立字体缩放（`⌘+` / `⌘-`）、单席全屏精读（`⤢`）、`@席位` 定向追问、`⇄` 点对点转交、三套高定主题与 `⌘K` 全局命令面板。
- **五步全自动「互审 → 定盘 → 验真 → 封存」引擎**：突破传统并排聊天各自为战的局限，一键连续流式完成 **`① 多厂独立规划盲写 → ② 多向交叉挑刺漏洞 → ③ 主席归零定盘（sha256_16） → ④ 全席 ACCEPT 零异议表决 → ⑤ 本机 Ed25519 防篡改封存`**。
- **5 大本机官方 CLI 免 Key 直连（原生热会话续接）+ 10 大国内外 API**：自动发现并驱动本机已登录的 **`AGY (Antigravity)`、`Claude Code`、`Grok CLI`、`Codex CLI`、`Gemini CLI`**（三级厂商→型号→推理档位选择 + 第 2 轮起自动复用 CLI 原生热会话 95%+ 缓存命中）；同时内置 **DeepSeek、通义千问 Qwen、Kimi、智谱 GLM、MiniMax、豆包 Doubao、OpenAI、Grok API、Gemini API** 与零 Key **本地 Ollama**。
- **实时 Git Diff 抽屉与安全 `@文件` 上下文**：侧栏直接绑定本地项目目录，实时彩色预览当前分支与未提交 Git Diff，或通过 `+ @文件` 附加源码文件（自动拦截符号链接越界、`.env` 与私钥文件）。
- **静默自动脱敏与本机 Ed25519 防篡改封条**：出站前自动掩码敏感密钥与本机路径；网页会话 API Key 仅驻留当前服务内存（绝不落盘或入 Git）；会话记录（`0600`）与 SHA-256 哈希链审计账本持久保存在本机 `~/.tongtou`，重要决议可一键加盖 Ed25519 数字封条并导出 `.md` 报告。
- **只读本机 MCP 服务**：一键复制配置即可将脱敏检查、审计链巡检与证据包验真接入 Claude Code、Codex CLI 与 Cursor。

## 60 秒快速上手

需要 `go.mod` 指定的 Go 环境。离线演示与可视化驾驶舱无需任何 API Key，零后台联网、零遥测。

```sh
git clone https://github.com/tongtou-matrix/tongtou-matrix.git
cd tongtou-matrix && go build -trimpath -o tongtou ./cmd/tongtou

# 1. 运行 60 秒离线四项真假对比自证（脱敏 / 跨厂防自审 / 1字节篡改拦截 / 签章验真）
./tongtou demo

# 2. 启动本机一窗三屏可视化驾驶舱并自动在浏览器打开
./tongtou web --open --locale zh-CN
```

`tongtou web` 默认固定监听本机回环地址 `http://127.0.0.1:17788/`（严禁非 loopback 暴露），并在 `~/.tongtou/web.token`（`0600` 权限）持久化 256 位随机能力令牌（`#token=...`），升级重启后直接在原标签页刷新即可，浏览器加载后立即从地址栏剥离令牌至 `sessionStorage`。

## 终端 CLI 常用工作流

```sh
export PATH="$PWD:$PATH"

# 只读扫描本机已安装的官方 CLI 与内置厂商预设（绝不自动执行外部程序）
tongtou seats

# 终端离线多席复核与加密会话落盘
tongtou run --route sim:offline --prompt-file go.mod --transcript --seal
tongtou review --prompt-file go.mod --author sim:offline --reviewer sim:offline --reviewer sim:offline

# 为任意本机文件（<= 16 MiB）签发 Ed25519 V2 防篡改证据包（输出至 Git 目录之外）
tongtou pack --artifact go.mod --worktree . --out "$HOME/tongtou-proof" --task release-check

# 校验持久化 SHA-256 审计哈希链与 AEAD 加密会话状态
tongtou observe --json
tongtou transcript status
```

## CLI 命令速查表

| 命令 | 用途 | 退出码 `0` / `1` |
| --- | --- | --- |
| `tongtou web [--open] [--worktree DIR] [--locale en\|zh-CN]` | 启动本机一窗三屏可视化工作台（默认 `127.0.0.1:17788`） | 正常退出 / 非回环地址或参数错误 |
| `tongtou trio [--lead agy] [--deputy-a grok] [--deputy-b codex] [--dry-run]` | 启动终端 `tmux` 一窗三屏工作区（出厂三分屏自检 + 60% 压缩） | 会话结束 / 缺 `tmux` 或缺席位 CLI |
| `tongtou demo [--json]` | 四项离线密码学与防自审真假验证 | 四项全过 / 任一校验失败 |
| `tongtou seats [--json]` | 发现 5 款官方 CLI 与 10 款 API/本地预设 | 输出列表 / 参数错误 |
| `tongtou pack --artifact FILE --out DIR [--worktree DIR]` | 本机签发 V2 证据包并输出验真命令 | 封存成功 / 路径越界或含敏感词 |
| `tongtou verify --dir DIR [--anchor PATH --anchor-sha256 HEX]` | 离线验真本机 Ed25519 证据包 | `LOCAL_PASS` / 篡改或指纹不匹配 |
| `tongtou redact --file PATH`（或 `--stdin`） | 脱敏掩码本机密钥与私有路径 | 净稿校验通过 / 校验未过 |
| `tongtou run --prompt-file FILE [--route ROUTE]` | 终端单席任务预览与确认执行 | 运行完成 / 路由拒绝或票据过期 |
| `tongtou review --prompt-file FILE --author R --reviewer R --reviewer R` | 终端三席或四席协同预览与复核 | 复核完成 / 路由拒绝或票据过期 |
| `tongtou observe [--demo] [--json]` | 校验 `~/.tongtou` 持久化 SHA-256 审计链 | 哈希链完整 / 账本损坏 |
| `tongtou transcript status\|export\|purge-preview\|purge` | 查看、导出或按摘要确认清理加密会话 | 执行完成 / 范围摘要不一致 |
| `tongtou mcp [--state-dir DIR] [--worktree DIR]` | 启动只读本机 stdio MCP 服务 | 正常结束 / 初始化错误 |

> **验真边界说明**：退出码 `0` 或 `LOCAL_PASS`（`official_pass=false`）代表公开离线密码学与结构规则校验通过，**不代表**外部人工签批、上游账号登录/额度核实或生产环境放行授权。

<details>
<summary><strong>架构与首批 12 项公开组件边界</strong></summary>

```text
cmd/tongtou         CLI、离线 Demo、签章验真、只读 MCP 与一窗三屏本机 Web 工作台
    │
    ├── pkg/protocol + contracts     标准信封协议、风险等级与数据分级契约
    ├── internal/seal + evidence     清单哈希与纯标准库 Ed25519 V2 防篡改证据包
    ├── internal/provenance          跨厂商独立复核与防自审判定规则
    ├── internal/redact              密钥与本机路径脱敏及 JSON 结构安全门禁
    ├── internal/transcript          0600 权限 AEAD 本地加密会话存储
    ├── internal/observe             flock + fsync 持久化 SHA-256 审计哈希链
    ├── internal/adapter             加固型 OpenAI 兼容厂商预设与调度窄接口
    ├── internal/ipc                 目录受限的只读 stdio MCP 服务端
    └── internal/brand + i18n + web  品牌配置、双语词典与零外部依赖内嵌前端
```

本仓库首批公开 **12 项高内聚低耦合核心组件**，仅依赖 Go 标准库与 `golang.org/x/sys`（零第三方运行时与数据库依赖膨胀）。后续批次组件将按路线图分批开放；托管云服务属于独立商业边界。

</details>

<details>
<summary><strong>常见问题（FAQ）</strong></summary>

- **`tongtou demo` 会联网或读取真实密钥吗？** 不会。它在 `0700` 临时目录内现签合成样本并当场验真，退出即清理。
- **网页端填入的 API Key 存在哪里？** 在「模型与密钥」面板填入的会话密钥仅驻留当前 `tongtou web` 进程内存，进程关闭即销毁，绝不写入 `threads.json`、`audit.jsonl` 或 Git；长期使用亦可在终端导出 `TONGTOU_<PROVIDER>_API_KEY` 环境变量。
- **工作台能暴露到局域网或公网吗？** 不能。`tongtou web` 拒绝 `0.0.0.0` 及非 loopback 绑定，并同时校验 `Host`、`Origin`、`Sec-Fetch-Site`、`CSP` 与单次启动随机 32 字节令牌。
- **如何升级或卸载？** 替换单个 `tongtou` 二进制即可完成升级；如需彻底清理本机历史记录与证据包，删除 `~/.tongtou` 目录即可。

</details>

安全漏洞披露请参阅 [SECURITY.md](SECURITY.md)。欢迎通过 GitHub Issues 提交问题与建议。
