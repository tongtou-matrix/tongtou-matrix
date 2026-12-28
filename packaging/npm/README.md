<h1 align="center"><img src="https://tongtoumatrix.com/assets/logo.jpg" alt="通透矩阵 Tongtou Matrix" width="36" /> 通透矩阵 Tongtou Matrix</h1>

[简体中文](https://gitee.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-CN.md) · [繁體中文](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.zh-TW.md) · [English](https://github.com/tongtou-matrix/tongtou-matrix/blob/main/README.md) · [官网 / Website](https://tongtoumatrix.com/)

> **通透矩阵 Tongtou Matrix · 本地一窗三屏跨厂 AI 编程工作台（许可证 `FSL-1.1-Apache-2.0`；纯本地软件研发协同工具，非广告投放/数字营销‘通投矩阵’系统）**
>
> **Local 1-Window 3-Pane Cross-Vendor AI Coding Workbench** (`FSL-1.1-Apache-2.0`; pure local software R&D collaboration tool — unrelated to advertising or digital-marketing "通投矩阵" matrix systems).

通透矩阵（Tongtou Matrix）是一款本地三栏多模型 AI 编程工作台，命令行与 Web 界面随同一个纯 Go 可执行文件分发（Web 服务仅监听本机回环地址，默认 `127.0.0.1`，工作台零遥测；所选云端请求直接发往对应服务商）。你可以按需邀请不同厂商的模型独立交叉核验关键结论与方案；经你授权后，具备写权限的本地 CLI 可直接在现有项目中按受影响模块增量修改原生源码，省去手工拼接碎片代码。无本机写工具的纯对话席位（云端 HTTP API、自定义网关、本地 HTTP Ollama 与网页简报桥）参与规划与评审而不直接改本地文件；Web 工作台可在你确认后运行白名单本地测试预设并记录对应的 Git `HEAD` 与差异摘要。

Tongtou Matrix (`通透矩阵`) is a local three-pane multi-model AI coding workbench whose CLI and web UI ship in one pure-Go executable (loopback-only web server, default `127.0.0.1`, zero workbench telemetry; cloud requests go directly to your selected provider). Invite models across providers to cross-check plans and key conclusions independently; with your approval, a local CLI with write access edits affected source modules incrementally in your workspace, while chat-only seats participate in planning and review without modifying files. Confirm allowlisted local tests bound to Git `HEAD` and diff SHA-256 to verify changes against real build/test results.

![Tongtou Matrix three-pane browser workbench](https://tongtoumatrix.com/assets/workbench-en.png)

## v1.1.1

可在入门向导选择「单席直聊」，向已安装的 CLI 发送只读消息，不计独立评审票。默认阵容固定为 AGY、Grok Build 和 Codex。Windows 上请核对位置与指纹后再核准本机安装，更新后重新检测。

Choose **Solo chat** in setup to send a read-only message to one installed CLI. Solo replies carry no review vote. The default team stays AGY, Grok Build and Codex. On Windows, review the location and fingerprint before approving a local installation. Re-scan after updates.

## v1.1.0 新功能 / What's new

- **三席复核。** 三家不同厂商的席位逐一确认同一份完整文件。重启后仍可查看未结事项。
- **中断恢复。** 工作台在调用前记录命令，结果不明时等待核对，避免自动重发。
- **追问队列。** 席位忙时可将追问加入队列。Web 会话空闲 30 分钟后过期，最长持续 12 小时。

- **Three-provider review.** Each seat confirms the same complete file. Open items survive a restart.
- **Recovery.** The workbench records commands before dispatch and holds uncertain outcomes for review to avoid automatic retries.
- **Follow-up queues.** Queue messages while a seat is busy. Web sessions expire after 30 minutes of inactivity or 12 hours total.

## 运行边界 / Operating limits

- **受管 Worktree** 在 Git 变更前，`gitOneShot` 以 `O_NOFOLLOW` 重新打开并核对目录身份。界面用 `path_id` 隐去路径。清理前检查 PR，强删返回 `409 force_disabled`。入口校验会拦截启动前发现的目录替换。校验通过到 Git 打开路径之间，同 UID 进程仍有极短的替换时间窗。`git worktree remove` 会连同工作树内的 `.gitignore` 文件一起删除。Git 也可能删除被忽略的文件，因此工作台发现此类文件时会阻止清理。工作台按同 UID 可信模型处理仓库本地 Git 过滤器配置。
- **本地 Ollama** 通过 `/api/ps` 读取已加载模型的 `context_length`。窗口未知或不足时，自动任务停止。模型响应缺少 digest 时也会停止自动派发。输出预留 `OllamaOutputReserve = 1024 tokens`。输入预算按 UTF-8 字节保守估算，与 tokenizer 精确计数可能有差异。
- **一次性本机配对** 使用 `HttpOnly; SameSite=Strict` 会话 Cookie，按端口命名为 `tongtou_session_<port>`。刷新后重新配对即可查看和停止运行中的浏览器任务，同一实例的已认证会话共享此权限。停止仍在运行的流式席位会取消整轮，包括同轮其他席位和后续复核。席位结束后，若要停止整轮，请仅传轮次 ID。CSRF 凭据只存内存。新标签通过 `MessageChannel` 配对，网址不含 `#token=`。
- **五态进程条** 区分有进展、仅心跳、等待信号、取消中和已取消。macOS、Linux 会等待本机进程组回收后再确认取消。`reap_confirmed` 仅覆盖原进程组（PGID），不含通过 `setsid` 或 `setpgid` 脱离该组的子孙进程。若测试进程清理未确认，工作台会保留工作区写锁并持续显示“取消未确认”（API 状态为 `cleanup_unconfirmed`），直至实例重启。

- **Managed worktrees.** Before a Git change, `gitOneShot` reopens pinned directories with `O_NOFOLLOW` and checks their identities. The UI uses `path_id` to hide paths. Cleanup checks for outstanding PRs. Forced removal returns `409 force_disabled`. The pre-launch check blocks directory swaps detected before Git starts. A same-UID process can still change a path in the brief interval before Git opens it. `git worktree remove` deletes the checkout, including its `.gitignore` files. Git can also remove ignored files, so the workbench blocks cleanup if it finds any. The workbench trusts repository-local Git filters under the same UID.
- **Local Ollama.** The budget check uses the loaded model’s `context_length` from `/api/ps`. Unknown or insufficient context stops automated work. A missing model digest also stops automated work. Ollama reserves `OllamaOutputReserve = 1024 tokens` for output. The input budget uses a conservative UTF-8 byte estimate. Exact tokenizer counts may differ.
- **Local pairing.** A one-time code establishes an `HttpOnly; SameSite=Strict` session cookie named `tongtou_session_<port>`. After a refresh, pair again to view or stop running browser jobs. All paired sessions on this instance share those controls. Stopping an active streaming seat cancels its run, including siblings and later review stages. Once a seat finishes, use the run ID alone to stop the entire run. CSRF credentials stay in memory. New tabs use `MessageChannel`, with no `#token=` in the URL.
- **Five process states.** Progress, heartbeat only, no signal, cancelling and cancelled distinguish meaningful output from background activity. On macOS and Linux, cancellation waits for local process-group cleanup. For local processes, `reap_confirmed` covers the original process group (PGID) only. Descendants that leave via `setsid` or `setpgid` fall outside that group. If test cleanup is unconfirmed, the workspace write lock stays in place and the process bar shows **Stop unconfirmed** (API state `cleanup_unconfirmed`) until the instance restarts.

## 安装 / Install

以下命令安装所选仓库当前提供的版本。用 `tongtou --version` 查看实际安装版本。

These commands install the version available from your chosen registry. Check it with `tongtou --version`.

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

**Windows PowerShell**

```powershell
tongtou --version
tongtou demo --json
tongtou web
```

macOS 和 Linux 支持完整工作台。Windows 原生 CLI 包含 `run` 和 `bus`。Web 配对与聊天、本地状态、Ollama 窗口检查和五态进程条处于 **Windows Preview** 阶段。GitHub Actions（`windows-latest`）在原生 Windows 上验证 Win32 状态目录 ACL、证据封印、跨平台核心库、Ollama 窗口与内存探测（`GlobalMemoryStatusEx`）、Web/Git 白名单及继承管道句柄 `--pair-fd` 配对，并配合 `GOOS=windows` 下的 `go vet`、`go build`、`go test -c` 检查。完整的 `-race`、tmux 与受管 Worktree 隔离套件在 macOS 与 Linux 上运行（Windows 下推荐使用 WSL2）。打开终端打印的网址，在 90 秒内输入配对码。Windows 的 `--pair-fd` 接收继承的管道写端 HANDLE，只校验管道类型，父进程须提供私有匿名管道。Windows 证据回滚隔离接口返回 `ErrUnsupportedPlatformIsolation`。字节与证据线封印在 Windows 上正常运行。文件级逐步防重解析点封印校验在 Windows 上返回 `ErrUnsupportedWindowsStepwiseSeal`。受管 Worktree 隔离、强制回收孙进程组与 `trio` 多屏推荐用 **WSL2**。

macOS and Linux support the full workbench. The native CLI includes `run` and `bus`. **Windows Preview** covers Web pairing, chat, local state, Ollama checks and the process bar. Native Windows Preview checks run on GitHub Actions (`windows-latest`) for Win32 state-dir ACLs, evidence seals, cross-platform libraries, Ollama window checks and `GlobalMemoryStatusEx`, the Web/Git allowlist, and inherited-HANDLE `--pair-fd` pairing. Cross-checks use `GOOS=windows` with `go vet`, `go build` and `go test -c`. The full `-race`, tmux and managed worktree isolation suites run on macOS and Linux (WSL2 on Windows). Open the printed URL and enter the terminal code within 90 seconds. For `--pair-fd` pass an inherited pipe write HANDLE. Windows checks the pipe type only, so the parent must supply a private anonymous pipe. Evidence rollback isolation on Windows returns `ErrUnsupportedPlatformIsolation`. Canonical byte/evidence wire seals run on Windows. Stepwise no-reparse file sealing returns `ErrUnsupportedWindowsStepwiseSeal` on Windows. Use **WSL2** for managed worktree isolation, terminating descendant process groups and `trio`.

### 总线附件边界

- 账本 `payload_expires_at_unix` 未做密码学签名。CLI 拒绝 `--ttl 0`，库层 TTL 为零时默认 24 小时。
- “不泄露明文”仅指不会恢复过期附件正文。账本中的原摘要仍可读，请勿把秘密写入摘要。
- 席位检查和摘要校验依赖单个可信 UID。同一 UID 下的写入者可以同时篡改账本和分块。
- legacy 行缺失过期字段或值为零时，GC 后缺块将拒绝恢复，需重发附件。

### Bus attachment boundaries

- `payload_expires_at_unix` is unsigned ledger metadata. The CLI rejects `--ttl 0`. A zero library TTL selects the 24-hour default.
- “Without revealing plaintext” applies to recovering an expired attachment body. Its original summary can remain readable in the ledger. Keep secrets out of summaries.
- Seat checks and digests assume one trusted local UID. A writer under that UID can change both the ledger and the chunks.
- After GC, missing chunks on legacy rows with absent or zero expiry fail closed. Re-send the attachment.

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
