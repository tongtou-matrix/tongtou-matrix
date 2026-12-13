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

- **1-Window 3-Pane Cross-Vendor Cockpit**: Mirror an ergonomic terminal split in your browser — Left Lead pane (`52%` full height) paired with Right-Top Architecture Reviewer and Right-Bottom Security Reviewer, plus an on-demand **`+1 4th Challenger Blade` (2×2 left top/bottom split)**, draggable split ratio, per-pane font zoom (`⌘+` / `⌘-`), single-pane zoom (`⤢`), `@seat` follow-ups, `⇄` point-to-point handoffs, 3 studio themes, and a `⌘K` Command Palette.
- **5-Step Auto Cross-Examination, Sign-Off & Seal**: Move beyond isolated side-by-side chats. Run **`① Plan (Blind Drafts) → ② Review (Peer Critique) → ③ Converge (sha256_16 Synthesis) → ④ Verify (All-Seat ACCEPT Vote) → ⑤ Seal (Ed25519 Proof)`** in a continuous real-time SSE stream.
- **Zero-Friction Local CLIs (Warm Session Continuity) + 10 Built-in APIs**: Drive already-authenticated official local CLIs (`agy`, `claude`, `grok`, `codex`, `gemini`) with 3-level Vendor → Model → Effort selectors and automatic native session resume (95%+ prompt cache hit on Turn 2+), or enable built-in global & domestic providers (`DeepSeek`, `Qwen`, `Kimi`, `GLM`, `MiniMax`, `Doubao`, `OpenAI`, `xAI Grok`, `Google Gemini`, and zero-key local `Ollama`) in session memory.
- **Live Git Diff & Confinement-Safe `@File` Context**: Inspect your active repository's branch and uncommitted diff inside the slide-over drawer, or attach workspace files (`@File`) with automatic symlink refusal and `.env`/private-key exclusion.
- **Automatic Redaction & Local Ed25519 Proof Seals**: Mask credentials and host paths before egress, keep session API keys strictly in server RAM, persist threads locally (`0600`) alongside a SHA-256 hash-chained audit ledger (`~/.tongtou`), and stamp key conclusions into offline-verifiable Ed25519 evidence packs.
- **Read-Only Local MCP Server**: Expose local redaction, audit chain inspection, and evidence pack verification over stdio to Claude Code, Codex CLI, and Cursor in one click.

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
| `tongtou web [--open] [--worktree DIR] [--locale en\|zh-CN]` | Start loopback 1-Window 3-Pane visual workbench (default `127.0.0.1:17788`) | Server clean exit / bind or arg error |
| `tongtou trio [--lead agy] [--deputy-a grok] [--deputy-b codex] [--dry-run]` | Launch interactive 3-pane `tmux` terminal workspace (fail-closed check) | Session exit / missing `tmux` or CLI |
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
