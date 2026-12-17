<h1 align="center"><img src="web/logo.jpg" alt="Tongtou Matrix" width="36" valign="bottom" />&nbsp;Tongtou Matrix</h1>

<p align="center"><strong>Human + multi-model teamwork: combine each model's strengths to ship complex engineering end to end.</strong><br/>Systematic engineering to clear coding bottlenecks — thorough communication, clear logic, helping anyone ship complete projects.</p>

<p align="center">
  <a href="README.md">English</a> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img alt="Version" src="https://img.shields.io/badge/version-v0.7.0-0f172a?style=flat-square" />
  <img alt="License" src="https://img.shields.io/badge/license-FSL--1.1--Apache--2.0-2563eb?style=flat-square" />
  <img alt="Go" src="https://img.shields.io/badge/Go-single%20binary-00add8?style=flat-square" />
  <img alt="Platform" src="https://img.shields.io/badge/macOS-battle--tested-111827?style=flat-square" />
  <img alt="Telemetry" src="https://img.shields.io/badge/telemetry-zero-16a34a?style=flat-square" />
</p>

<p align="center">
  <a href="docs/media/workbench-en.mp4">
    <img src="docs/media/workbench-en.png" alt="Tongtou Matrix 1-Window 3-Pane Workbench" width="100%" />
  </a>
</p>

<p align="center"><a href="docs/media/workbench-en.mp4">Watch the English walkthrough</a></p>

---

## Why This Exists

- **One model writing and grading its own patch leaves hallucinations, drift, and bugs intact.** Ask a single model to check its own code and it mostly nods along. Tongtou combines Google (AGY), xAI (Grok), and OpenAI (Codex) — plus Claude on demand as a 4th seat — into one forged multi-model blade: independent blind review first, then cross-examination (up to 3 renegotiation rounds in Web) until blockers hit zero or unresolved gaps are reported honestly.
- **Stop ferrying text between three terminal windows.** Run `tongtou trio` inside iTerm2, Ghostty, Terminal.app, or any tmux-capable terminal — or run `tongtou web --open` for the local three-pane browser workbench. Ask a small question and one seat answers. Ask for a review and all three lock in.
- **Your weekly quota shouldn't die on round eight of "one more thing."** Reviewers list every known blocker in Round 1 on the frozen baseline; follow-up passes check closure and newly introduced regressions only. Zero idle token burn, clean per-step context resets, and live vendor quotas/countdowns in the footer where supported (check `/usage` for Grok totals).
- **Bring your own official subscriptions, API keys, or local Ollama.** No relay, no second membership, zero telemetry, one pure-Go binary. The workbench listens only on `127.0.0.1` with local key storage; when you call cloud models, your prompts and attached context go directly to the official provider you chose.
- **Step away during heavy tasks with confidence.** Web CLI turns stay alive while streaming output (truly silent tools still time out); terminal watchdog alerts on stalls without killing active work, and in optional per-directory autonomous mode restarts bare-shell exits up to 2 times per seat while sending zero keys on `rm -rf`, `sudo`, `git push`, `git commit`, folder-trust, or login/billing prompts.

> **How does this compare to parallel-agent tools?**  
> You can already open multiple independent 3-pane tabs (`Ctrl+T` in Web or separate terminal tabs) to run different projects in parallel — and inside *each* window, Tongtou puts different vendors on the same hard problem: independent blind review and cross-examination until blockers hit zero.

---

## Quick Start

**Prerequisites:** macOS (primary, battle-tested daily; Linux/Windows builds compile cleanly and are experimental). `tongtou demo` needs no login; `tongtou trio` requires `tmux` plus your chosen CLIs (iTerm2 starts from an unsplit tab); `tongtou web` works with any supported installed CLI, API key, or local Ollama.

```bash
# 1. Run 4 offline proofs (zero login, zero network)
tongtou demo

# 2. Option A — Local 3-pane browser workbench (attempts to open browser)
tongtou web --open

# 3. Option B — Native 1-window 3-pane inside iTerm2 / Ghostty / Terminal.app & other terminals
tongtou trio
```

**Try your first prompt right after launch:**
> *Review this repository together: find the highest-risk architecture, security, or logic bugs, cross-examine each other's findings, and deliver one unanimous fix plan.*

---

## Default Seats (Swappable)

| Seat | Default CLI | Role |
| --- | --- | --- |
| **Left · Lead** | `agy` (Gemini 4 Neon) | Breaks down work, leads frontend/coordination, synthesizes final draft |
| **Right-Top · Reviewer A** | `grok` (Grok 4.7) | Independent architecture & protocol-boundary blind review |
| **Right-Bottom · Reviewer B** | `codex` (GPT-6.3-Astra) | Backend/concurrency implementation & adversarial security review |
| **Extension · 4th Seat (On Demand)** | `AGY built-in Claude` / official `claude` | Summoned on demand when sharing AGY's built-in Claude quota (plans & pre-release audits); with a standalone Claude subscription, swap it into any main seat full-time |

*Built-in support for **10 major global & China cloud providers + local Ollama** (strict read-only review seats require CLIs with verified read-only flags or API/Ollama routes):*  
- **Official Subscription CLIs:** AGY (Google) · Grok (xAI) · Codex (OpenAI) · Claude Code (Anthropic) · Gemini CLI · Qwen CLI · Kimi CLI  
- **Global & China APIs + Local:** DeepSeek · Qwen · Kimi · Zhipu GLM · MiniMax · Doubao · OpenAI · xAI Grok · Google Gemini · Local Ollama (`127.0.0.1:11434`, zero API key)

---

## CLI Reference

| Command | Purpose |
| --- | --- |
| `tongtou web --open` | Start local 3-pane workbench (default `127.0.0.1:17788`; `--locale en` or `zh-CN`, respects saved preference) |
| `tongtou trio [-c] [--autonomous]` | Launch or resume native 1-window 3-pane workspace in supported terminals (zero-token launch) |
| `tongtou watch --session SID [--autonomous]` | Zero-token pure-Go watchdog for a live `trio` session |
| `tongtou bus send / read / wait / seal / status` | Zero-token local bus (`send --summary`, `seal --file`, `wait --timeout` up to 60m) |
| `tongtou peer "<brief>" [--converge]` | Consult active Web multi-seat session (`Unvoted`) or escalate to 5-step convergence (`--converge`) |
| `tongtou blade --diff` | Summon on-demand 4th seat (requires `--diff`, `--prompt`, `--prompt-file`, or `--target-file`) |
| `tongtou demo [--json]` | Run 4 offline proofs (redaction, cross-vendor gate, 1-byte tamper rejection, signed pack verification) |
| `tongtou update [--check]` | Ed25519-verified atomic self-upgrade (Global + China mirror) |

---

<details>
<summary><strong>Natural 3-Tier Flow & Honest Verdict Badges</strong></summary>

- **Tier 1 — Solo Q&A:** Ask a factual question or small edit; only the Lead answers (zero deputy spend).
- **Tier 2 — Quick Consult:** Say *"ask the other two"* (`tongtou peer`); one round of opinions, explicitly labeled **`Unvoted`** — never disguised as consensus.
- **Tier 3 — Full Blind Review & Freeze:** Give a real engineering/architecture task or *"review and freeze it"* (`tongtou peer --converge`). Runs Blind Draft → Cross-Exam → initial vote + up to 3 bounded revision/re-review rounds in Web → `ACCEPT (blockers=0)` verified against the normalized summary's 16-hex SHA-256 digest (if unresolved, reports Honestly as not converged). Web shows **`Lead Adopted + 2-Seat Review`** only when both reviewers signed, otherwise **`Incomplete Review`**.

</details>

<details>
<summary><strong>Guardrailed Autonomous Mode & Cost Controls</strong></summary>

- **Default Safe Mode (`Auto: Off`):** Watchdog is strictly read-only — observes crashes, user prompts, compacting, and stalls without sending keys.
- **Opt-In Autonomous Mode (`--autonomous` / toolbar `Auto: On`):** Preference is stored per canonical working directory (never global). Watchdog sends safe read-only/local-test single approvals per CLI (Codex `y+Enter`, Claude `1`; AGY/Grok run workspace-scoped; never `"2"`/always). When a prompt hits `rm -rf`, `sudo`, `chmod`, `chown`, `curl | sh`, `git push`, `git reset`, `git clean`, `git rebase`, `git commit`, `git add`, `tmux kill-session`, folder-trust, login, or billing, the watchdog sends zero keys and waits for you. Bare-shell crash restarts are capped at 2 per seat.
- **Cost Discipline:** Zero-token blank launch, zero-token `bus wait` (up to 60m), 60% Lead auto-compaction, per-CLI reset commands (`/new` for Codex/AGY, `/clear` for Grok/Claude), and single-pass full-element review rules.

</details>

<details>
<summary><strong>Origin & Roadmap</strong></summary>

- **Origin:** Built in one week using the exact multi-model workflow battle-tested across months of real projects. Pure Go single binary with zero-build native JS/CSS embedded inside — no Node, Python, or external runtime required, so you can audit every line that touches your machine.
- **Roadmap (`v0.7.1+`):** Symmetric peer check-in when the Lead stalls (capped at `max_checkin=1`), optional `.tongtou/charter.toml`, deep Windows/Linux parity, and optional isolated git worktree mode.

</details>

---

## License

See [LICENSE](LICENSE) for full terms (`FSL-1.1-Apache-2.0`).
