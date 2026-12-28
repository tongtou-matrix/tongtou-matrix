<p align="center">
  <img src="https://tongtoumatrix.com/assets/logo-128.png" alt="Tongtou Matrix" width="68" />
</p>
<h1 align="center">Tongtou Matrix</h1>

![Version v1.1.1](https://img.shields.io/badge/version-v1.1.1-blue)

English · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md)

**One local workspace for a coding agent and two independent reviewers.** Ask a question, let an authorized CLI edit your project, then compare the reviewers’ findings against the same draft and test results.

The CLI and browser workbench share one Go executable. The Web server listens only on loopback and the workbench sends no telemetry. Cloud requests go to the provider or gateway you choose. Chat-only seats can plan and review. Only a local CLI with write permission can edit your files.

[Quick start](#quick-start) · [What changed in 1.1.1](CHANGELOG.md) · [CLI reference](#cli-reference) · [License](LICENSE) · [Trademarks](TRADEMARK.md)

## What's new in v1.1.1

Choose **Solo chat** in setup to send a read-only message to one installed CLI. Solo replies carry no review vote. The default team stays AGY, Grok Build and Codex. On Windows, review the location and fingerprint before approving a local installation. Re-scan after updates.

### v1.1.0

- **See who agreed to what.** Formal three-seat review checks for distinct provider families across CLI and API routes. Each seat confirms the same file down to the last byte. Unresolved items stay visible across restarts.
- **Recover interrupted work.** The workbench records commands before dispatch. If a result is uncertain, it keeps the command open for reconciliation without sending it again.
- **Keep your place.** Queue a follow-up while a seat is busy, switch between Markdown source and preview, or reopen the last conversation with **Cmd/Ctrl+Shift+T**. Expand a command summary to see a redacted output preview when available.
- **Choose how a seat runs.** Enable Pure Collaboration Mode for a neutral tone without changing your CLI settings. On routes that only add a prompt prefix, existing customizations may still apply. [Persistent connections](internal/adapter/README.md#persistent-cli-seats) are optional for Codex and Claude.

## Quick Start

These commands install the latest published CLI and its built-in Web UI. Run them from your project directory and check the installed version. The version above describes this source tree.

The scripts in this version (`install.sh`, `install-cn.sh` and `install.ps1`) default to GitHub Releases and verify the archive against SHA256SUMS before extraction. npm is a separate choice. To use a trusted HTTPS mirror for both files, set `TONGTOU_CN_URL` for `install-cn.sh` or `TONGTOU_BASE_URL` for the other scripts.

**macOS / Linux / WSL2**

```bash
curl -fsSL https://tongtoumatrix.com/install.sh | bash
export PATH="$HOME/.local/bin:$PATH"
tongtou --version && tongtou demo && tongtou web --open
```

**Windows PowerShell**

```powershell
irm https://tongtoumatrix.com/install.ps1 | iex
```

Use a new PowerShell window after installation. First change to your own project directory with `cd`. Replace the example path below.

```powershell
Set-Location -LiteralPath 'D:\Projects\MyProject' -ErrorAction Stop
$local = if ($env:LOCALAPPDATA) { $env:LOCALAPPDATA } else { Join-Path $HOME 'AppData\Local' }
$bin = Join-Path $local 'Programs\TongtouMatrix\bin\tongtou.exe'
& $bin --version
& $bin demo --json
& $bin web
```

**npm** on macOS, Linux or Windows

```sh
npm i -g tongtou-matrix
tongtou --version
tongtou demo
tongtou web
```

For the npmmirror registry, use `npm i -g tongtou-matrix --registry=https://registry.npmmirror.com` for the install step.

**Pair the browser.** Open the printed URL and enter the terminal code within 90 seconds. Type `pair` in the running terminal for a new code. Pair again after refreshing, or use **New Tab** in the workbench to share the session. Successful actions renew the 30-minute idle window up to a 12-hour limit. Polling and heartbeats do not extend it. Logging out revokes access for all tabs in that session.

**Try a first review.** The demo runs four offline checks without sign-in. In the workbench, use the six-step setup to choose seats, permissions and a project. Ask the lead to explain a change, then request independent review. With your approval, supported local test presets record the Git `HEAD` and diff SHA-256 alongside the result.

**Desktop builds.** Unsigned Electron builds are for managed machines only. They are unavailable for public download and Windows SmartScreen may display a warning.

[![Tongtou Matrix three-pane workbench](https://tongtoumatrix.com/assets/workbench-en.png)](https://tongtoumatrix.com/)

[![Tongtou Matrix 3-pane terminal live cross-vendor review](https://tongtoumatrix.com/assets/trio-terminal-en.gif)](https://tongtoumatrix.com/?demo=terminal)

<sub>**Live 3-Pane Terminal Review (`tongtou trio`):** Auto-playing preview above · click for 1440p HD playback on [tongtoumatrix.com](https://tongtoumatrix.com/?demo=terminal) ([direct MP4](https://tongtoumatrix.com/assets/trio-terminal-en.mp4?v=6)).</sub>

## Capabilities

- **Browser workbench.** Configure a lead and two reviewers in a browser UI served on loopback. Use solo Q&A for small requests or ask for input from other seats. Quick consultation is labeled **Unvoted**.
- **Cross-provider review.** Request formal review for independent findings, cross-examination, and a vote to cross-check key conclusions. The Web workflow can run up to three revision and re-review rounds after the initial vote. The verdict reflects which reviewers accepted the same draft and shows when review is incomplete.
- **Terminal workspace.** `tongtou trio` uses native iTerm2 panes on macOS or `tmux` on macOS/Linux (verified on Linux `x64` and `ARM64`) and starts the installed CLIs you select. The default lineup is AGY, Grok Build, and Codex. You can change the three seats and invoke Claude as a fourth seat on demand.
- **Local coordination and evidence.** Send briefs and findings with the local bus, monitor sessions with the watchdog, redact inputs, and create and verify signed evidence packs. The CLI and browser assets ship in one Go binary.
- **Compliant Brief Bridge & project charter.** Package redacted briefs for 8 official web models (zero browser automation), archive or dispatch read-only blind reviews on macOS/Linux with final-byte redaction re-checks, and customize display copy via fail-closed `.tongtou/charter.toml`.
- **Multi-worktree concurrency & authorized test evidence.** Use isolated write locks for sibling Git worktrees. Authorized tests record the Git HEAD and diff SHA-256. You can disable privileges across workspaces in one click.
- **Live progress and cancellation.** The process bar shows time since meaningful output, heartbeat-only activity, or silence. Select **Cancel** at any stage. Unconfirmed cleanup is labeled **Stop unconfirmed**. The limit of 64 unresolved records for up to one hour excludes entries that still hold a workspace write lock. For HTTP requests, remote execution may continue. Activity never grants approval or changes test evidence.

### Collaboration tools

- **Peer messaging and delegated writes.** Web and terminal seats can contact one another directly with `tongtou peer --to deputy_a "Check the diff"`. In a Web session, a local CLI holding the workspace write lock can use `--delegate-write` to lend it to one named local CLI. The caller pauses until the write returns. Formal review (`--converge`) excludes delegated writes.
- **Lead model hot-swap.** Switch the left pane to any supported model between turns without starting a new thread. A cross-provider switch carries over a handoff summary with a digest. Chat-only models can plan and synthesize, while local CLIs handle file changes.
- **Custom streaming gateways.** Connect OpenAI- or Anthropic-compatible endpoints. SSRF protections check the destination on each connection, pin the validated IP, and block redirects. Unverified relays do not count as independent providers.
- **Local PR review replies.** In the seal drawer, preview and copy a redacted Markdown draft with seat votes, the synthesis digest (`sha256_16`), source grade, and local test evidence. Incomplete votes and stale or missing tests are flagged separately. Only a passing run on an unchanged tree matching the current `HEAD` and diff SHA-256 qualifies. Review and post it yourself. Drafting makes no network requests and cannot post or merge.

<details>
<summary><strong>Platform support, pairing and cleanup limits</strong></summary>

> macOS and Linux support the full workbench. The native CLI includes `run` and `bus`. **Windows Preview** uses Job Objects for supported local CLI processes and covers Web pairing, chat, local state, Ollama checks and the process bar. Native Windows Preview checks run on GitHub Actions (`windows-latest`) for Win32 state-dir ACLs, evidence seals, cross-platform libraries, Ollama window checks and `GlobalMemoryStatusEx`, the Web/Git allowlist, and inherited-HANDLE `--pair-fd` pairing. Cross-checks use `GOOS=windows` with `go vet`, `go build` and `go test -c`. The full `-race`, tmux and managed worktree isolation suites run on macOS and Linux (WSL2 on Windows). For `--pair-fd` pass an inherited pipe write HANDLE. Windows checks the pipe type only, so the parent must supply a private anonymous pipe. Evidence rollback isolation on Windows returns `ErrUnsupportedPlatformIsolation`. Canonical byte/evidence wire seals run on Windows. Stepwise no-reparse file sealing returns `ErrUnsupportedWindowsStepwiseSeal` on Windows. Use **WSL2** for managed worktree isolation and `trio`.

For a non-interactive launch, supply `--pair-fd N` with the write end of a private anonymous pipe (descriptor 3 or higher). The parent reads one newline-terminated code. Standard output contains the root URL only. Keep the code out of logs. Restart the non-interactive service for another code.

- **Managed worktrees.** Before a Git change, `gitOneShot` reopens pinned directories with `O_NOFOLLOW` and checks their identities. The UI uses `path_id` to hide paths. Cleanup checks for outstanding PRs. Forced removal returns `409 force_disabled`. The pre-launch check blocks directory swaps detected before Git starts. A same-UID process can still change a path in the brief interval before Git opens it. `git worktree remove` deletes the checkout, including its `.gitignore` files. Git can also remove ignored files, so the workbench blocks cleanup if it finds any. The workbench trusts repository-local Git filters under the same UID.
- **Local Ollama.** The budget check uses the loaded model’s `context_length` from `/api/ps`. Unknown or insufficient context stops automated work. A missing model digest also stops automated work. Ollama reserves `OllamaOutputReserve = 1024 tokens` for output. The input budget uses a conservative UTF-8 byte estimate. Exact tokenizer counts may differ.
- **Local pairing.** A one-time code establishes an `HttpOnly; SameSite=Strict` session cookie named `tongtou_session_<port>`. After a refresh, pair again to view or stop running browser jobs. All paired sessions on this instance share those controls. Stopping an active streaming seat cancels its run, including siblings and later review stages. Once a seat finishes, use the run ID alone to stop the entire run. CSRF credentials stay in memory. New tabs use `MessageChannel`, with no `#token=` in the URL.
- **Five process states.** Progress, heartbeat only, no signal, cancelling and cancelled distinguish meaningful output from background activity. On macOS and Linux, cancellation waits for local process-group cleanup. For local processes, `reap_confirmed` covers the original process group (PGID) only. Descendants that leave via `setsid` or `setpgid` fall outside that group. If test cleanup is unconfirmed, the workspace write lock stays in place and the process bar shows **Stop unconfirmed** (API state `cleanup_unconfirmed`) until the instance restarts.

</details>

<details>
<summary><strong>Reproducible Showcase: 4-Step Compliant Brief Bridge (e.g., Deep Research Cross-Check)</strong></summary>

Use Brief Bridge on macOS/Linux to combine long-form web research subscriptions with local cross-vendor verification — zero browser automation, zero cookie/DOM scraping, and no unverified claims:

1. **Outbound redacted copy (`<= 64 KiB`):** Draft your research prompt or architecture context in Brief Bridge. Local redaction strips API keys, tokens, and user paths before copying clean text to your clipboard (`0` automated web requests).
2. **Manual paste into your target web subscription:** Switch to your own logged-in browser session across any of the 8 supported official web models (for example, opening **Gemini `Deep Research`** from the web input tools menu) and paste manually (`⌘V` / `Ctrl+V`).
3. **Inbound `sha256_16` receipt (`0`-call archive vs metered read-only initial review):** Import the returned report (`<= 256 KiB`) for inbound redaction, final-byte re-check, and `sha256_16` digest sealing. Choose either **zero-call draft/archive** (`0` API tokens; stored and loaded strictly as untrusted reference material, never executable instructions) or **metered initial blind review** dispatched only to eligible tool-free read-only seats (cloud HTTP APIs, custom gateways, or local Ollama).
4. **Local CLI verification experiment:** Cross-verify key conclusions in the 3-pane workbench — for example, auditing AI quantitative research assumptions (data leakage, look-ahead bias, transaction-cost sensitivity) or systems architecture trade-offs — and validate testable claims with user-confirmed local CLI scripts/unit tests bound to `(HEAD, diff SHA-256)`.

</details>

## Default Seats (Swappable)

| Seat | Default CLI | Role |
| --- | --- | --- |
| **Left · Lead** | `agy` (Gemini 4 Neon) | Breaks down work, leads frontend/coordination, synthesizes final draft |
| **Right-Top · Reviewer A** | `grok` (Grok Build 4.7) | Independent architecture & protocol-boundary blind review |
| **Right-Bottom · Reviewer B** | `codex` (GPT-6.3-Astra) | Backend/concurrency implementation & adversarial security review |
| **Extension · 4th Seat (On Demand)** | `AGY built-in Claude` / official `claude` | Summoned on demand when sharing AGY's built-in Claude quota (plans & pre-release audits); with a standalone Claude subscription, swap it into any main seat full-time |

*Built-in support for **nine cloud providers and local Ollama** (strict read-only review seats require CLIs with verified read-only flags or API/Ollama routes):*

- **Terminal CLI choices** include AGY (Google) · Grok Build (xAI) · Codex (OpenAI) · Claude Code (Anthropic) · Gemini CLI · Qwen CLI · Kimi CLI
- **API and local presets** include DeepSeek · Qwen · Kimi · Zhipu GLM · MiniMax · Doubao · OpenAI · xAI Grok · Google Gemini · Local Ollama (`127.0.0.1:11434`, zero API key)

Use `tongtou seats` to list CLI and API route presets.

Ollama model choices · `qwen2.5-coder:14b` / `deepseek-r1:14b` / `llama3.2`

### Bus attachment boundaries

- `payload_expires_at_unix` is unsigned ledger metadata. The CLI rejects `--ttl 0`. A zero library TTL selects the 24-hour default.
- “Without revealing plaintext” applies to recovering an expired attachment body. Its original summary can remain readable in the ledger. Keep secrets out of summaries.
- Seat checks and digests assume one trusted local UID. A writer under that UID can change both the ledger and the chunks.
- After GC, missing chunks on legacy rows with absent or zero expiry fail closed. Re-send the attachment.

### Local Ollama context

Load the selected model locally and check its context with `ollama ps`. The built-in route reads `/api/ps` on loopback before each request. A missing window on a machine with less than 24 GiB of RAM may indicate a 4096-token limit. That hint never authorizes a batch.

The estimate counts each byte of the final JSON once, including history and tools, plus 1024 output tokens and a margin of 256 + 16 per message. Tokenization and model templates can differ. A single interactive Studio chat asks for confirmation for each request, including tool rounds. Automated runs and reviews stop on an unknown or insufficient window. Check the model tag and reload with a larger context if needed. The workbench never adjusts your environment, trims input to fit, or switches to a cloud route.

### Managed worktree cleanup

The workbench reports local file risks using short, process-scoped path IDs. It never stashes or transfers local files between checkouts. A managed checkout must be clean, inactive, and merged into the main checkout's current branch. Forced deletion is disabled. Stop external writers first. Immediately before starting a Git mutation, the workbench reopens the pinned directories without following links and checks their identities. A mismatch blocks Git from starting. Other processes must still respect the workspace lock because Git opens the paths after this check.

Cleanup is offline by default. A trusted local verifier must place a single JSON record in `<state-dir>/worktree-cleanup/<sha256(repository + NUL + branch)>.json` after checking for open PRs, including drafts. Use owner-only directories (`0700`) and a regular file (`0600`). The record is a local assertion trusted for at most five minutes. Use lowercase hexadecimal SHA-256 digests. Hash the ASCII `repository` digest, one NUL byte and the UTF-8 `branch` name for the filename. Regenerate old branch-only receipts.

| Field | Value |
| --- | --- |
| `branch`, `head` | Short branch name, including `tongtou/`, and its full commit ID |
| `base`, `base_head` | Main checkout's short branch name and full commit ID |
| `repository` | SHA-256 of the absolute main `.git` directory path, one NUL byte and the local `remote.origin.url` value without a trailing newline (empty if unset) |
| `pr_state` | `none`, `closed` or `merged` only when no PR remains open |
| `checked_at`, `expires` | RFC 3339 timestamps for verification and expiry |

Only an explicit `online_pr: true` on a DELETE request can use the local `gh` CLI when the receipt is missing. This checks a GitHub origin and requires one closed or merged PR from the same repository with matching head branch, head commit and target branch (`baseRefName` must equal `base`). Missing, ambiguous or stale evidence keeps the checkout.

## CLI Reference

| Command | Purpose |
| --- | --- |
| `tongtou web --open` | Open the workbench at `127.0.0.1:17788` by default (macOS/Linux). Set interface language with `--locale en` or `--locale zh-CN`. |
| `tongtou trio [-c] [--autonomous]` | Launch or resume the three-pane terminal workspace (macOS/Linux). |
| `tongtou watch --session SID [--autonomous]` | Monitor a terminal session. Autonomous handling is opt-in. |
| `tongtou bus send / read / wait / seal / status` | Exchange and seal messages on the local bus. |
| `tongtou peer [--converge] "<brief>"` | Consult peers from an active Web seat or request formal review. In a managed terminal seat, use `tongtou peer --to deputy_a "<message>"`. |
| `tongtou blade --diff` | Invoke the fourth seat to review the current diff. |
| `tongtou demo [--json]` | Run offline checks for redaction, cross-provider review, tamper detection, and signed evidence verification. |
| `tongtou update [--check]` | Builds with pinned keys verify Ed25519 signatures. `auto` and `global` use GitHub Releases. `cn` exits without connecting. |

For restricted attachments, use a named seat with `bus read --for` or `bus wait --for`. Seat checks apply within one local UID. The bus accepts 4–64 KiB chunks (16 KiB by default), up to 64 chunks and 256 KiB per message. Re-send legacy attachments that lack the metadata digest. Use `--json` and read `payload_body` for exact attachment bytes.

`blade --dry-run --json` shows local login evidence and the requested and effective effort. Live Claude routes require readable, unexpired local OAuth evidence. Keychain-only logins without verifiable expiry stay unverified. The Go test presets use `-json -count=1`. Skipped tests, empty packages and cached results yield `EVIDENCE_GAP`. A successful vet run yields `STATIC_PASS`.

<details>
<summary><strong>Natural 3-Tier Flow & Honest Verdict Badges</strong></summary>

- **Tier 1 — Solo Q&A:** Ask a factual question or small edit; only the Lead answers (zero deputy spend).
- **Tier 2 — Quick consultation.** In a Web seat, run `tongtou peer "What could break?"` for one round of opinions labeled **Unvoted**.
- **Tier 3 — Formal review** (`tongtou peer --converge "Review the diff"`). After independent drafts and cross-examination, the author explicitly adopts the draft and each reviewer votes independently. All three must confirm the same task, version, byte length, whole-file SHA-256 through EOF, 16-hex prefix and digest domain with zero blockers. Missing votes or outstanding items keep the review open.

</details>

<details>
<summary><strong>Guardrailed Autonomous Mode & Cost Controls</strong></summary>

- **Default Safe Mode (`Auto: Off`):** Watchdog is strictly read-only — observes crashes, user prompts, compacting, and stalls without sending keys.
- **Opt-In Bounded Autonomous Mode (`--autonomous` / toolbar `Auto: On`):** Preference is stored per canonical working directory (never global). Since `v0.8.0`, screen text **never** authorizes approvals, writes, test runs, or outbound network actions — all CLI confirmation prompts require manual approval (legacy v1 opt-ins are automatically downgraded off on upgrade with a one-time notice). Opt-in only permits up to 2 bounded restarts of an owned bare shell, and can be halted instantly via the one-click global privilege shutdown (`POST /api/v1/autonomous/kill-all`) or `TONGTOU_DISABLE_PRIVILEGED=1`.

</details>

<details>
<summary><strong>Project Background &amp; Public Roadmap</strong></summary>

The CLI and embedded HTML, CSS and JavaScript ship together in a single Go executable. The project follows SemVer 2.0.0. See the [roadmap](ROADMAP.md) and [changelog](CHANGELOG.md).

</details>

## License

The software uses [FSL-1.1-Apache-2.0](LICENSE). See [TRADEMARK.md](TRADEMARK.md) for project names, logos and fork branding.

<sub>Note: Tongtou Matrix (Chinese name: 通透矩阵) is a local software engineering and multi-model code review workbench, unrelated to advertising or digital-marketing delivery systems.</sub>
