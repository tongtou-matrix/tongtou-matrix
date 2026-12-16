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

- **一窗三屏 + 左下扩展屏工作台（`web` · `trio` · `blade`）**：浏览端固定回环端口 `127.0.0.1:17788`（`tongtou web`），终端端原生支持 macOS iTerm2 分屏与 `tmux` 三屏（`tongtou trio`），并可按需唤起左下扩展屏（`tongtou blade`，规划与独立终审）。支持拖拽分屏比例、席位独立 `⌘+` / `⌘-` / `⌘0` 缩放（同步等比缩放对话内容与底部额度条）、单席精读（`⤢`）、`@席位` 追问、`⇄` 点对点转交、三套主题与 `⌘K` 命令面板。
- **零开关自然升档五步定盘与诚实裁决标签**：无需拨动任何模式开关，在主写席自然表达即可——单席问题直接回答；`tongtou peer` 快速征询显式标为 **「未表决」**（绝不冒充共识）；正式三席盲审由主写席经 `tongtou peer --converge` 自动升档走完五步定盘，仅当主写采纳且两审席均通过时才输出 **「主写采纳 + 两席复核」**（否则标为「复核未齐」）。
- **按工作区隔离的零 Token 守望与受控自主模式（`tongtou watch` · Web 顶部开关）**：纯 Go 零 Token 会话守望默认只读观察；通过 CLI `tongtou watch --autonomous` 或 Web 顶部 **守望 / 自主开** 鉴权开关（`GET/POST /api/autonomous`，按规范化工作区路径独立持久化且需二次弹窗确认）开启受控自主模式，严守按键白名单（`Claude: 1`、`Codex: y+Enter`）、硬拒绝黑名单（`rm -rf`、`sudo`、`git push`、`git commit`、信任目录、登录计费）与最多 2 次崩溃自愈上限。
- **无损软重置分隔线与缓存 TTL 倒计时**：输入 `/clear` 触发**无损软重置分隔线**——0 Token 清空模型上下文，同时在本地保留上限内（最多保留 50 条会话，合计上限 12 MiB，超限时可能提前淘汰旧会话或旧轮次）保留上方历史对话方便随时回看复盘；Claude 席位内置 **5 分钟提示缓存 TTL 倒计时**（到期前 `3:20` 琥珀色提醒）；主写席达 60% 自动压缩、Grok 监测 300k 上下文水位（达 300k 建议收口清屏）、Codex 监测 3× 缓存倍率并支持单步收口重置。
- **5 大本机官方 CLI 免 Key 直连 + 10 大国内外 API**：自动发现并驱动本机已登录的 **`AGY`、`Claude Code`、`Grok CLI`、`Codex CLI`、`Gemini CLI`**（厂商→型号→档位三级联动 + 热会话续接），同时内置 **DeepSeek、通义千问 Qwen、Kimi、智谱 GLM、MiniMax、豆包 Doubao、OpenAI、Grok API、Gemini API** 与零 Key **本地 Ollama**。
- **实时 Git Diff 抽屉与安全 `@文件` 上下文**：侧栏直接绑定本地项目目录，实时预览分支与未提交 Diff，或通过 `@文件` 精准附加源码（自动拒绝符号链接越界、`.env` 与私钥）。
- **自动脱敏、本机 Ed25519 封存与只读 MCP**：出站前自动掩码密钥与本机路径，会话 Key 仅驻留内存；`0600` 会话记录与 SHA-256 哈希链审计账本持久化在 `~/.tongtou`，支持离线可验真 Ed25519 证据包，并一键将只读 stdio MCP 接入 Claude Code、Codex CLI 与 Cursor。

## 默认旗舰三席分工宪章与通用三席模式

| 席位位置 | 默认旗舰配置 | 职责分工与上下文防膨胀守则 |
| --- | --- | --- |
| **左席 · 牵头统筹（Lead）** | `AGY` · `Gemini 4 Neon High` *（疑难可升档 `Carbon High`）* | 全局统筹、任务分步、**前端 UI / 交互 / 视觉主写**（严格单写手互斥）、口径 A `sha256_16` 综合定盘、60% 自动压缩。 |
| **右上 · 审席 A（Critic A）** | `Grok 4.7 · medium` *（支持一键升档 `high`/`xhigh`；旧版 CLI 可回退 `grok-4.6`）* | 架构与协议边界独立盲审、交叉质询表决、300k 上下文水位监测（达线建议收口清屏）。 |
| **右下 · 主写/审席 B（Builder/Critic B）** | `Codex` · `GPT-6.3-Astra High` | **后端核心算法、并发边界主写与安全复审验证**（严格单写手接棒互斥）、竞态单测、3× 缓存倍率提醒与单步收口重置。 |
| **左下扩展屏 · 规划与独立终审（Extension）** | `Claude Sonnet 5.5` / `Opus 5.5` | 默认休眠零消耗；按需唤起以精炼上下文单次成稿，执行顶层方案首稿与发版安全终审（带 5 分钟缓存 TTL 倒计时，`3:20` 琥珀预警）。 |

- **内置一次性全要素复审纪律（`trio` · `web` · `blade` 全端生效）**：首轮复审必须在当前冻结基线上一次性列清全部已知阻断项与同类边界攻击面，主写席集中从根因修平，二轮起仅做旧项闭合核验与新引入回归检查，从源头杜绝同主题多轮挤牙膏与无谓额度消耗。
- **通用自定义三席模式**：替换为任意 3 家不同厂商（本机 CLI 或云端 API）即可自动按席位位置与工具能力匹配分工角色，并无缝继承完整五步定盘流程，无需用户写任何脚本。
- **`grok` CLI 兼容提示**：若旧版本机 `grok` CLI 提示 `grok-4.7` 不可用，执行 `grok update` 升级，或在右上席位下拉菜单切换 `grok-4.6` 即可。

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
| `tongtou web [--open] [--worktree DIR] [--locale en\|zh-CN]` | 启动本机一窗三屏可视化工作台（固定 `127.0.0.1:17788`，内置 5 步定盘） | 正常退出 / 非回环地址或参数错误 |
| `tongtou trio [-c] [--backend auto\|iterm2\|tmux] [--lead agy] [--deputy-a grok] [--deputy-b codex] [--dry-run]` | 启动原生 macOS iTerm2 或 `tmux` 一窗三屏工作区（出厂三分屏自检） | 会话结束 / 缺终端后端或席位 CLI |
| `tongtou watch --session <sid> [--autonomous \| --no-autonomous]` | 零 Token 纯 Go 会话守望进程（默认只读守望，按工作区确认开启受控自主模式） | 正常退出 / 会话或参数错误 |
| `tongtou bus <send\|read\|wait\|seal\|status> [--session SID]` | 零 Token 多向 `pkg/protocol.Envelope` 通信总线与口径 A `sha256_16` 封印 | 执行成功 / 会话或参数错误 |
| `tongtou peer [--to all\|lead\|deputy_a\|deputy_b\|blade] [--converge] "<题面>"` | 网页多屏会话内 `A ↔ B ↔ C` 实时直通桥接（`--converge` 自动升档五步交叉盲审与全票定盘） | 派发成功 / 会话未活跃或参数错误 |
| `tongtou blade [--mode audit\|plan] [--via auto\|agy\|claude] [--diff]` | 按需唤起左下扩展屏（Claude Sonnet/Opus 5.5 规划与独立终审专席） | 输出结论 / 路由或输入错误 |
| `tongtou update [--check] [--source auto\|global\|cn] [--json]` | 国际 + 国内双源 Ed25519 验签原子自升级 | 最新或升级成功 / 验签或下载失败 |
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
