<div align="center">
  <img src="assets/logo.jpg" width="76" alt="Tongtou Matrix seven-petal optical crystal emblem" style="border-radius: 18px;">
  <h1>Tongtou Matrix</h1>
  <p><strong>1-Window 3-Pane Cross-Vendor AI Workbench — Blind Review, Cross-Examine, Converge &amp; Seal Locally.</strong></p>
  <p>
    <a href="LICENSE"><img alt="Fair Source: FSL-1.1-Apache-2.0" src="https://img.shields.io/badge/Fair%20Source-FSL--1.1--Apache--2.0-10b981"></a>
    <img alt="Go 1.24+" src="https://img.shields.io/badge/Go-1.24%2B-00ADD8">
    <img alt="15+ Models" src="https://img.shields.io/badge/Models-5%20Official%20CLIs%20%2B%2010%20APIs-6366f1">
    <img alt="Zero Telemetry" src="https://img.shields.io/badge/Privacy-Loopback%20%C2%B7%20Zero%20Telemetry-334155">
    <img alt="Bilingual UI" src="https://img.shields.io/badge/Web%20IDE-EN%20%C2%B7%20%E7%AE%80%E4%BD%93%E4%B8%AD%E6%96%87-a855f7">
  </p>
  <p><strong>English</strong> · <a href="README.zh-CN.md">简体中文</a></p>
</div>

<p align="center">
  <img src="assets/cockpit-preview.jpg" width="100%" alt="Tongtou Matrix 1-Window 3-Pane Cross-Vendor Convergence Workbench">
</p>

> [!NOTE]
> **License Notice**: Tongtou Matrix is distributed under **Fair Source ([FSL-1.1-Apache-2.0](LICENSE))** (not an OSI-approved open source license; converts automatically to Apache 2.0 two years after each release). See [LICENSE](LICENSE) and [NOTICE](NOTICE).

## Highlights

- **1-Window 3-Pane & Extension Workbench (`web` · `trio` · `blade`)**: Run the browser workbench on fixed loopback `127.0.0.1:17788` (`tongtou web`), launch a native macOS iTerm2 / `tmux` 3-pane workspace (`tongtou trio`), or invoke the on-demand Left-Bottom Extension seat (`tongtou blade`, Planning & Independent Audit). Supports draggable split ratios, per-pane `⌘+` / `⌘-` / `⌘0` zoom scaling both transcript content and bottom quota bars, single-pane zoom (`⤢`), `@seat` follow-ups, `⇄` point-to-point handoffs, 3 themes, and a `⌘K` Command Palette.
- **Zero-Switch Natural Convergence Escalation & Honest Verdict Badges**: Just type naturally in Lead with zero manual mode switches — single-seat questions answer directly; quick consults via `tongtou peer` are explicitly labeled **`Unvoted`** (`未表决`, never claiming consensus); formal 3-seat blind reviews escalate via `tongtou peer --converge` (`tongtou_peer` `converge: true`) into **`① Blind Drafts → ② Single-Pass Full-Element Cross-Exam → ③ Consolidated Root-Cause Fixes & Bounded Reconciliation → ④ Unanimous ACCEPT blockers=0 on Matching Caliber-A sha256_16 → ⑤ Auto-Close & Deputy Reset`**, emitting **`Lead Adopted + 2-Seat Review`** (`主写采纳 + 两席复核`) only when both deputies pass.
- **Per-Worktree Watchdog & Guardrailed Autonomous Mode (`tongtou watch` · Web Toggle)**: Pure-Go 0-token session watchdog (`tongtou watch`) defaults to read-only watching; opt-in `--autonomous` (CLI) or the authenticated top-bar **Autonomous** toggle (Web `GET/POST /api/autonomous`, scoped strictly to canonical worktree path with explicit confirmation) enforces per-CLI safe keys (`Claude: 1`, `Codex: y+Enter`), hard deny-list (`rm -rf`, `sudo`, `git push`, `git commit`, trust folder, login/billing), and max 2 crash restarts.
- **Non-Destructive Context Hygiene & Cache Timers**: `/clear` inserts a **non-destructive soft-reset divider** — resetting model context at 0 tokens while keeping prior scrollback history visible for review (up to 50 threads, 12 MiB combined total; oldest threads or turns may be evicted when over cap). Claude panes track a **5-minute prompt-cache TTL countdown** (amber warning at `3:20` before `5:00` expiry); Lead auto-compacts at 60%, Grok monitors a 300k watermark (reset advised at 300k), and Codex tracks a 3× cached-token advisory with post-slice reset.
- **Zero-Friction Local CLIs + 10 Built-in APIs**: Drive authenticated official local CLIs (`agy`, `claude`, `grok`, `codex`, `gemini`) with 3-level Vendor → Model → Effort selectors and warm native session continuity, or enable global & domestic APIs (`DeepSeek`, `Qwen`, `Kimi`, `GLM`, `MiniMax`, `Doubao`, `OpenAI`, `xAI Grok`, `Google Gemini`, and zero-key local `Ollama`) in session memory.
- **Live Git Diff & Confinement-Safe `@File` Context**: Inspect branch status and uncommitted diffs in the slide-over drawer, or attach workspace files (`@File`) with symlink refusal and `.env`/private-key exclusion.
- **Automatic Redaction, Local Ed25519 Seals & Read-Only MCP**: Scrub secrets and host paths before egress, keep session keys in server RAM only, persist `0600` threads and a SHA-256 hash-chained audit ledger in `~/.tongtou`, seal offline-verifiable Ed25519 packs, and expose read-only stdio MCP tools to Claude Code, Codex CLI, and Cursor.

## Default Flagship Charter & Universal 3-Seat Mode

| Pane | Default Seat | Division of Labor & Context Guardrails |
| --- | --- | --- |
| **Left Lead** | `AGY` · `Gemini 4 Neon High` *(upgradeable to `Carbon High`)* | Overall coordination, task decomposition, **Frontend UI/interaction/visual lead** (strict single-writer mutex), Caliber-A `sha256_16` synthesis, 60% auto-compact. |
| **Right-Top Critic A** | `Grok 4.7 · medium` *(one-click `high`/`xhigh` upgrade; `grok-4.6` fallback)* | Architecture & protocol boundary blind review, cross-examination voting, 300k context watermark (reset advised at 300k). |
| **Right-Bottom Builder/Critic B** | `Codex` · `GPT-6.3-Astra High` | **Backend core algorithms, concurrency boundaries & adversarial security verification** (strict single-writer handoff), race tests, 3× cached-token advisory & post-slice reset. |
| **Left-Bottom Extension (Planning & Audit)** | `Claude Sonnet 5.5` / `Opus 5.5` | Dormant by default; invoked on demand with concise context for single-pass top-level Plans & independent release security audits (5-min prompt-cache TTL countdown, amber alert at `3:20`). |

- **Single-Pass Review Discipline (Built into `trio`, `web` & `blade`)**: Reviewers enumerate all known blockers and same-class edge cases in Round 1 on the frozen baseline; the lead fixes root causes in one consolidated pass; Round 2+ checks closure and newly introduced regressions only — preventing multi-round drip-feeding and wasted token burn.
- **Universal Custom 3-Seat Mode**: Swap in any 3 distinct vendors (local CLI or API) and Tongtou Matrix automatically assigns position- and capability-aware roles plus the full 5-step convergence workflow — zero user scripting required.
- **`grok` CLI Compatibility Tip**: If an older local `grok` CLI reports `grok-4.7` unavailable, run `grok update` or pick `grok-4.6` in the pane model dropdown.

## Quick Start (60 Seconds)

Requires Go as specified in `go.mod`. The offline demo and visual workbench require zero API keys and make zero background network calls.

```sh
git clone https://github.com/tongtou-matrix/tongtou-matrix.git
cd tongtou-matrix && go build -trimpath -o tongtou ./cmd/tongtou

# 1. Run the 4-check offline cryptographic & redaction proof
./tongtou demo

# 2. Launch the loopback-only 1-Window 3-Pane visual workbench
./tongtou web --open
```

`tongtou web` binds strictly to loopback (default `http://127.0.0.1:17788/`) and persists a `0600` 256-bit capability token (`~/.tongtou/web.token`, `#token=...`) for seamless in-place refreshes. The browser immediately strips the fragment from the address bar into tab `sessionStorage` and authenticates same-origin API/SSE requests via `X-Tongtou-Token`.

## CLI Workflows

```sh
export PATH="$PWD:$PATH"

# Discover installed local CLIs and built-in API presets (read-only, never executes binaries)
tongtou seats

# Offline multi-seat CLI review & encrypted transcript persistence
tongtou run --route sim:offline --prompt-file go.mod --transcript --seal
tongtou review --prompt-file go.mod --author sim:offline --reviewer sim:offline --reviewer sim:offline

# Seal any local file (<= 16 MiB) with an ephemeral Ed25519 V2 pack outside Git
tongtou pack --artifact go.mod --worktree . --out "$HOME/tongtou-proof" --task release-check

# Inspect the hash-chained audit journal and AEAD-encrypted transcripts
tongtou observe --json
tongtou transcript status
```

## CLI Reference

| Command | Purpose | Exit `0` / `1` |
| --- | --- | --- |
| `tongtou web [--open] [--worktree DIR] [--locale en\|zh-CN]` | Start loopback 1-Window 3-Pane workbench (fixed `127.0.0.1:17788`, 5-Step convergence) | Server clean exit / bind or arg error |
| `tongtou trio [-c] [--backend auto\|iterm2\|tmux] [--lead agy] [--deputy-a grok] [--deputy-b codex] [--dry-run]` | Launch native macOS iTerm2 or `tmux` 3-pane workspace (fail-closed self-check) | Session exit / missing backend or CLI |
| `tongtou watch --session SID [--autonomous \| --no-autonomous]` | Zero-token pure-Go per-session watchdog (default watching; opt-in per-worktree guardrailed autonomous mode) | Watchdog exit / invalid session or arg |
| `tongtou bus <send\|read\|wait\|seal\|status> [--session SID]` | Zero-token multi-directional `pkg/protocol.Envelope` bus & Caliber-A `sha256_16` sealer | Bus op succeeded / invalid session or arg |
| `tongtou peer [--to all\|lead\|deputy_a\|deputy_b\|blade] [--converge] "<brief>"` | Direct `A ↔ B ↔ C` live mesh bridge (`--converge` auto-escalates to 5-step cross-exam & unanimous sign-off) | Dispatched / inactive session or arg error |
| `tongtou blade [--mode audit\|plan] [--via auto\|agy\|claude] [--diff]` | Invoke on-demand Left-Bottom Extension seat (Claude Sonnet/Opus 5.5 Planning & Independent Audit) | Verdict written / route or input error |
| `tongtou update [--check] [--source auto\|global\|cn] [--json]` | Dual-origin (Global + China mirror) Ed25519-verified atomic self-upgrade | Up to date or upgraded / verify failed |
| `tongtou demo [--json]` | Run 4 offline positive & tamper-rejection proofs | All 4 checks hold / check failed |
| `tongtou seats [--json]` | Discover 5 official CLIs and 10 API/local presets | Discovery printed / usage error |
| `tongtou pack --artifact FILE --out DIR [--worktree DIR]` | Sign a local V2 evidence pack and print verify command | Pack sealed / unsafe path or secret |
| `tongtou verify --dir DIR [--anchor PATH --anchor-sha256 HEX]` | Verify a local Ed25519 evidence pack offline | `LOCAL_PASS` / tamper or mismatch |
| `tongtou redact --file PATH` (or `--stdin`) | Redact secrets and local host paths | Clean output verified / check failed |
| `tongtou run --prompt-file FILE [--route ROUTE]` | Preview & run a single-seat CLI task | Run completed / denied or expired |
| `tongtou review --prompt-file FILE --author R --reviewer R --reviewer R` | Preview & run a 3- or 4-seat CLI review | Review completed / denied or expired |
| `tongtou observe [--demo] [--json]` | Verify persistent SHA-256 audit chain (`~/.tongtou`) | Chain intact / broken journal |
| `tongtou transcript status\|export\|purge-preview\|purge` | Manage local AEAD-encrypted transcripts | Completed / scope digest mismatch |
| `tongtou mcp [--state-dir DIR] [--worktree DIR]` | Start read-only local stdio MCP server | Clean EOF / initialization error |

> **Verification Semantics**: Exit `0` or `LOCAL_PASS` (`official_pass=false`) confirms that local public cryptographic and structural checks succeeded. It does **not** imply external human sign-off, provider login/quota verification, or production deployment authorization.

<details>
<summary><strong>Architecture &amp; Wave-1 Source Boundary (12 Public Packages)</strong></summary>

```text
cmd/tongtou         CLI, offline demo, pack/verify, read-only MCP & loopback 3-Pane Web IDE
    │
    ├── pkg/protocol + contracts     canonical envelope schemas and risk/data classes
    ├── internal/seal + evidence     manifest hashing and stdlib Ed25519 V2 evidence packs
    ├── internal/provenance          cross-vendor reviewer independence rules
    ├── internal/redact              secret and host-path masking + JSON structure guards
    ├── internal/transcript          0600 AEAD-encrypted local session transcripts
    ├── internal/observe             flock + fsync SHA-256 hash-chained audit journal
    ├── internal/adapter             hardened OpenAI-compatible presets & dispatch interfaces
    ├── internal/ipc                 confined read-only stdio MCP server
    └── internal/brand + i18n + web  identity, locales, and zero-dependency embedded Web UI
```

This repository ships the **12 Wave-1 source-visible packages** using pure Go stdlib + `golang.org/x/sys` (zero external runtime or database dependencies). Additional governance modules may open in future waves; hosted cloud services remain a separate commercial boundary.

</details>

<details>
<summary><strong>FAQ &amp; Security Model</strong></summary>

- **Does `tongtou demo` make network calls or touch real keys?** No. It synthesizes temporary Ed25519 keys and test payloads in a `0700` temp directory and cleans up on exit.
- **Where are Web UI session API keys stored?** Session keys pasted into *Models & Keys* live strictly in Go process memory for the lifetime of that `tongtou web` process — never written to disk, `audit.jsonl`, `threads.json`, or Git. You can also configure scoped `TONGTOU_<PROVIDER>_API_KEY` environment variables.
- **Can `tongtou web` be exposed to a LAN or public IP?** No. `validListenAddr` refuses non-loopback binds (`0.0.0.0`, LAN IPs), enforces strict `Host`, `Origin`, `Sec-Fetch-Site`, and `Content-Security-Policy` headers, and requires the per-run 32-byte capability token.
- **How do I upgrade or uninstall?** Rebuild or replace the single `tongtou` binary; remove `~/.tongtou` if you wish to delete local audit logs, threads, and sealed packs.

</details>

Security disclosures: [SECURITY.md](SECURITY.md). Issues and feedback are welcome via GitHub Issues.
