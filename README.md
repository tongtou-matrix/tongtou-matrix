<h1 align="center"><img src="web/logo.jpg" alt="Tongtou Matrix" width="36" valign="bottom" />&nbsp;Tongtou Matrix</h1>

![Version v0.8.0](https://img.shields.io/badge/version-v0.8.0-blue)

English · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md)

Tongtou Matrix is a local three-pane multi-model AI coding workbench whose CLI and web UI ship in one pure-Go executable (loopback-only web server, default 127.0.0.1, zero workbench telemetry; cloud requests go to your selected provider). You can invite models from different providers to review plans independently; with your approval, a local CLI with write access edits affected source modules incrementally in your existing project, saving manual fragment stitching. Chat-only seats without local file-write tools (cloud HTTP APIs, custom gateways, local HTTP Ollama, and the Brief Bridge) participate in planning and review without modifying local files. With your confirmation, the web workbench runs supported allowlisted local test presets and records the corresponding Git HEAD and diff digest — verify every change against actual build and test results.

## What's new in v0.9.0

- **Peer messaging and delegated writes.** Web and terminal seats can contact one another directly with `tongtou peer --to <role>`. In a Web session, a local CLI holding the workspace write lock can use `--delegate-write` to lend it to one named local CLI. The caller pauses until the write returns. Formal review (`--converge`) excludes delegated writes.
- **Lead model hot-swap.** Switch the left pane to any supported model between turns without starting a new thread. A cross-provider switch carries over a handoff summary with a digest. Chat-only models can plan and synthesize, while local CLIs handle file changes.
- **Custom streaming gateways.** Connect OpenAI- or Anthropic-compatible endpoints. SSRF protections check the destination on each connection, pin the validated IP and block redirects. Unverified relays do not count as independent providers.
- **Local PR review replies.** In the seal drawer, preview and copy a redacted Markdown draft with seat votes, the synthesis digest (`sha256_16`), source grade and local test evidence. Incomplete votes and stale or missing tests are flagged separately. Only a passing run on an unchanged tree matching the current `HEAD` and diff SHA-256 qualifies. Review and post it yourself. Drafting makes no network requests and cannot post or merge.
- **Windows preview.** Brief Bridge storage now uses native Windows `LockFileEx` in the source. Windows binaries remain cross-compiled previews. Use macOS or Linux for the full workbench with persistent `state_dir` support.

## Quick Start

Choose one installation method.

**macOS / Linux**

```bash
curl -fsSL https://tongtoumatrix.com/install.sh | bash
```

**Windows PowerShell** (cross-compiled preview)

```powershell
irm https://tongtoumatrix.com/install.ps1 | iex
```

**npm**

```bash
npm i -g tongtou-matrix
```

**npm via npmmirror**

```bash
npm i -g tongtou-matrix --registry=https://registry.npmmirror.com
```

Once `tongtou` is on your `PATH`, check the version, run the offline demo, and open the browser workbench.

```bash
tongtou --version && tongtou demo && tongtou web --open
```

The shell installer prints the installation directory. If Windows PowerShell cannot find `tongtou`, add `$HOME\.tongtou\bin` to your `PATH` or run `tongtou.exe` from that directory. On Windows PowerShell 5.1, run the three commands one at a time.

The demo runs four checks without sign-in or network access. In the workbench, choose a lineup using supported installed CLIs, API keys, or local Ollama, run a task, then use cross-provider review and seal when the task calls for it.

[![Tongtou Matrix three-pane workbench](docs/media/workbench-en.png)](docs/media/workbench-en.mp4)

## Capabilities

- **Browser workbench.** Configure a lead and two reviewers in a browser UI served on loopback. Use solo Q&A for small requests or ask for input from other seats. Quick consultation is labeled **Unvoted**.
- **Cross-provider review.** Request formal review for independent findings, cross-examination, and a vote. The Web workflow can run up to three revision and re-review rounds after the initial vote. The verdict reflects which reviewers accepted the same draft and shows when review is incomplete.
- **Terminal workspace.** `tongtou trio` uses native iTerm2 panes or tmux and starts the installed CLIs you select. The default lineup is AGY, Grok, and Codex. You can change the three seats and invoke Claude as a fourth seat on demand.
- **Local coordination and evidence.** Send briefs and findings with the local bus, monitor sessions with the watchdog, redact inputs, and create and verify signed evidence packs. The CLI and browser assets ship in one Go binary.
- **Compliant Brief Bridge & project charter.** Package redacted briefs for 8 official web models (zero browser automation), archive or dispatch read-only blind reviews on macOS/Linux with final-byte redaction re-checks, and customize display copy via fail-closed `.tongtou/charter.toml`.
- **Multi-worktree concurrency & authorized test evidence (`v0.8.0`).** Create, switch, and safely clean sibling Git worktrees with isolated write locks; run allowlisted local test commands explicitly bound to `(HEAD, diff SHA-256)` with a live Web `running` process bar and one-click global privilege shutdown.

## Default Seats (Swappable)

| Seat | Default CLI | Role |
| --- | --- | --- |
| **Left · Lead** | `agy` (Gemini 4 Neon) | Breaks down work, leads frontend/coordination, synthesizes final draft |
| **Right-Top · Reviewer A** | `grok` (Grok 4.7) | Independent architecture & protocol-boundary blind review |
| **Right-Bottom · Reviewer B** | `codex` (GPT-6.3-Astra) | Backend/concurrency implementation & adversarial security review |
| **Extension · 4th Seat (On Demand)** | `AGY built-in Claude` / official `claude` | Summoned on demand when sharing AGY's built-in Claude quota (plans & pre-release audits); with a standalone Claude subscription, swap it into any main seat full-time |

*Built-in support for **nine cloud providers and local Ollama** (strict read-only review seats require CLIs with verified read-only flags or API/Ollama routes):*

- **Terminal CLI choices** include AGY (Google) · Grok (xAI) · Codex (OpenAI) · Claude Code (Anthropic) · Gemini CLI · Qwen CLI · Kimi CLI
- **API and local presets** include DeepSeek · Qwen · Kimi · Zhipu GLM · MiniMax · Doubao · OpenAI · xAI Grok · Google Gemini · Local Ollama (`127.0.0.1:11434`, zero API key)

Use `tongtou seats` to list CLI and API route presets.

## CLI Reference

| Command | Purpose |
| --- | --- |
| `tongtou web --open` | Open the workbench at `127.0.0.1:17788` by default. Set the interface language with `--locale en` or `--locale zh-CN`. |
| `tongtou trio [-c] [--autonomous]` | Launch or resume the three-pane terminal workspace. |
| `tongtou watch --session SID [--autonomous]` | Monitor a terminal session. Autonomous handling is opt-in. |
| `tongtou bus send / read / wait / seal / status` | Exchange and seal messages on the local bus. |
| `tongtou peer "<brief>" [--converge]` | Consult the active session or request formal review with `--converge`. |
| `tongtou blade --diff` | Invoke the fourth seat to review the current diff. |
| `tongtou demo [--json]` | Run offline checks for redaction, cross-provider review, tamper detection, and signed evidence verification. |
| `tongtou update [--check]` | Check for updates or install an Ed25519-verified update. |

<details>
<summary><strong>Natural 3-Tier Flow & Honest Verdict Badges</strong></summary>

- **Tier 1 — Solo Q&A:** Ask a factual question or small edit; only the Lead answers (zero deputy spend).
- **Tier 2 — Quick Consult:** Say *"ask the other two"* (`tongtou peer`); one round of opinions, explicitly labeled **`Unvoted`** — never disguised as consensus.
- **Tier 3 — Full Blind Review & Freeze:** Give a real engineering/architecture task or *"review and freeze it"* (`tongtou peer --converge`). Runs Blind Draft → Cross-Exam → initial vote + up to 3 bounded revision/re-review rounds in Web → `ACCEPT (blockers=0)` verified against the normalized summary's 16-hex SHA-256 digest (if unresolved, reports the unresolved review). The full-review verdict requires the lead’s adoption and acceptance from both reviewers. Missing votes are shown as incomplete review.

</details>

<details>
<summary><strong>Guardrailed Autonomous Mode & Cost Controls</strong></summary>

- **Default Safe Mode (`Auto: Off`):** Watchdog is strictly read-only — observes crashes, user prompts, compacting, and stalls without sending keys.
- **Opt-In Bounded Autonomous Mode (`--autonomous` / toolbar `Auto: On`):** Preference is stored per canonical working directory (never global). Since `v0.8.0`, screen text **never** authorizes approvals, writes, test runs, or outbound network actions — all CLI confirmation prompts require manual approval (legacy v1 opt-ins are automatically downgraded off on upgrade with a one-time notice). Opt-in only permits up to 2 bounded restarts of an owned bare shell, and can be halted instantly via the one-click global privilege shutdown (`POST /api/v1/autonomous/kill-all`) or `TONGTOU_DISABLE_PRIVILEGED=1`.

</details>

## License

See [LICENSE](LICENSE) for the `FSL-1.1-Apache-2.0` terms.
