<h1 align="center">
  <img src="web/logo.jpg" alt="Tongtou Matrix" width="44" align="absmiddle" />&nbsp;Tongtou Matrix
</h1>

<p align="center">
  <strong>Human + multi-model teamwork: combine each model's strengths to ship complex engineering end to end.</strong><br/>
  Systematic engineering to clear coding bottlenecks — thorough communication, clear logic, helping anyone ship complete projects.
</p>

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
  <img src="web/hero.jpg" alt="Tongtou Matrix 1-Window 3-Pane Workbench" width="100%" />
</p>

---

## Why This Exists

- **One model writing and grading its own patch leaves hallucinations, drift, and bugs intact.** Ask a single model to check its own code and it mostly nods along. Tongtou combines Google (AGY), xAI (Grok), and OpenAI (Codex) — plus Claude on demand as a 4th seat — into one forged multi-model blade: independent blind review first, then cross-examination until they converge on one unanimous synthesis with zero open blockers.
- **Stop ferrying text between three terminal windows.** Run `tongtou trio` inside iTerm2, Ghostty, Terminal.app, or any tmux-capable terminal — or run `tongtou web --open` for the local three-pane browser workbench. Ask a small question and one seat answers. Ask for a review and all three lock in.
- **Your weekly quota shouldn't die on round eight of "one more thing."** Reviewers are required to list every known blocker in Round 1 on the frozen diff. Follow-up passes check closure only. Zero idle token burn, clean per-step context resets, and live vendor quotas right in the footer.
- **Bring your own official subscriptions, API keys, or local models.** No relay, no second membership, no telemetry, one pure-Go binary. The workbench listens only on `127.0.0.1` — your code, keys, and local transcripts stay on your machine. *(When you call cloud models, the prompts and context you send go directly to the provider you chose.)*
- **Step away during heavy tasks with confidence.** As long as a model is streaming output or running tools, the turn stays alive; true stalls trigger local watchdog alerts and bounded recovery. Optional per-folder autonomous mode hard-stops `rm -rf`, `sudo`, `git push`, `git commit`, folder-trust, and billing/login prompts so they always wait for you.

> **How does this compare to parallel-agent tools?**  
> You can already open multiple independent 3-pane tabs (`Ctrl+T` in Web or separate terminal tabs) to run different projects in parallel — and inside *each* window, Tongtou puts different vendors on the same hard problem: independent blind review and cross-examination until blockers hit zero.

---

## Quick Start (30 Seconds)

**Prerequisites:** macOS (primary, battle-tested daily; Linux/Windows builds compile cleanly and are experimental), plus at least one official CLI already logged in (`agy`, `grok`, `codex`, or `claude`).

```bash
# 1. Verify offline in 4 seconds (zero API keys, zero network)
tongtou demo

# 2. Option A — Local 3-pane browser workbench (auto-opens browser)
tongtou web --open

# 3. Option B — Native 1-window 3-pane inside iTerm2 / Ghostty / Terminal.app & other terminals
tongtou trio
```

**Try your first prompt right after launch:**
> *Review this repository together: find the highest-risk architecture, security, or logic bugs, cross-examine each other's findings, and deliver one unanimous fix plan.*

---

## Default Seats (Fully Swappable)

| Seat | Default CLI | Role |
| --- | --- | --- |
| **Left · Lead** | `agy` (Gemini 4 Neon) | Breaks down work, leads frontend/coordination, synthesizes final draft |
| **Right-Top · Reviewer A** | `grok` (Grok 4.7) | Independent architecture & protocol-boundary blind review |
| **Right-Bottom · Reviewer B** | `codex` (GPT-6.3-Astra) | Backend/concurrency implementation & adversarial security review |
| **Extension · 4th Seat (On Demand)** | `AGY built-in Claude` / official `claude` (Sonnet · Opus 5.5) | Summoned on demand when sharing AGY's built-in Claude quota (plans & pre-release audits); with a standalone Claude subscription, swap it into any main seat full-time |

*Zero vendor lock-in — built-in support for **11 major global & China AI providers + local Ollama**, mix and match any seat anytime:*  
- **Official Subscription CLIs:** AGY (Google) · Grok (xAI) · Codex (OpenAI) · Claude Code (Anthropic) · Gemini CLI · Qwen CLI · Kimi CLI  
- **Global & China APIs + Local:** DeepSeek · Qwen · Kimi · Zhipu GLM · MiniMax · Doubao · OpenAI · xAI Grok · Google Gemini · Local Ollama (zero API key, any OpenAI-compatible endpoint)

---

## CLI Reference

| Command | Purpose |
| --- | --- |
| `tongtou web [--open] [--worktree DIR] [--locale en\|zh-CN]` | Launch local 3-pane workbench (`127.0.0.1:17788`, auto-detects browser language) |
| `tongtou trio [-c] [--backend auto\|iterm2\|tmux] [--autonomous]` | Launch or resume native 1-window 3-pane workspace in any supported terminal (zero-token launch) |
| `tongtou watch --session SID [--autonomous \| --no-autonomous]` | Zero-token pure-Go watchdog for a live `trio` session |
| `tongtou bus <send\|read\|wait\|seal\|status> [--session SID]` | Zero-token local multi-directional message bus & SHA-256 tamper-evident sealer |
| `tongtou peer [--to all\|lead\|deputy_a\|deputy_b\|blade] [--converge] "<brief>"` | Live `A ↔ B ↔ C` consult (`未表决/Unvoted`) or 5-step convergence (`--converge`) |
| `tongtou blade [--mode audit\|plan] [--diff]` | Summon on-demand 4th seat with lean diff input |
| `tongtou demo [--json]` | Run 4 offline proofs (redaction, cross-vendor gate, tamper detection, signed pack) |
| `tongtou update [--check] [--source auto\|global\|cn]` | Ed25519-verified atomic self-upgrade (Global + China mirror) |

---

<details>
<summary><strong>Natural 3-Tier Flow & Honest Verdict Badges</strong></summary>

- **Tier 1 — Solo Q&A:** Ask a factual question or small edit; only the Lead answers (zero deputy spend).
- **Tier 2 — Quick Consult:** Say *"ask the other two"* (`tongtou peer`); one round of opinions, explicitly labeled **`Unvoted`** — never disguised as consensus.
- **Tier 3 — Full Blind Review & Freeze:** Give a real engineering/architecture task or *"review and freeze it"* (`tongtou peer --converge`). Runs Blind Draft → Cross-Exam → Consolidated Fix → Unanimous `ACCEPT (blockers=0)` bound to the exact same SHA-256 content digest (change one byte and verification fails). Web shows **`Lead Adopted + 2-Seat Review`** only when both reviewers signed, otherwise **`Incomplete Review`**.

</details>

<details>
<summary><strong>Guardrailed Autonomous Mode & Cost Controls</strong></summary>

- **Default Safe Mode (`Auto: Off`):** Watchdog is strictly read-only — detects crashes, user prompts, compacting, and stalls without sending keys.
- **Opt-In Autonomous Mode (`--autonomous` / toolbar `Auto: On`):** Scoped strictly to the confirmed working directory (never global). Allows safe read-only/local-test single approvals per CLI (Codex `y+Enter`, Claude `1`; AGY/Grok run workspace-scoped; never `"2"`/always). Hard-stops `rm -rf`, `sudo`, `chmod`, `chown`, `curl | sh`, `git push`, `git reset`, `git clean`, `git rebase`, `git commit`, `git add`, `tmux kill-session`, folder-trust, login, and billing prompts. Caps bare-shell crash restarts at 2 per seat.
- **Cost Discipline:** 0-token blank launch, 0-token `bus wait` (up to 60m), 60% Lead auto-compaction, per-CLI reset commands (`/new` for Codex/AGY, `/clear` for Grok/Claude), and single-pass full-element review rules.

</details>

<details>
<summary><strong>Origin & Roadmap</strong></summary>

- **Origin:** Built in one week using the exact multi-model workflow battle-tested across months of real projects. Pure Go single binary with zero-build native JS/CSS embedded inside — no Node, Python, or external runtime required, so you can audit every line that touches your machine.
- **Roadmap (`v0.7.1+`):** Symmetric peer check-in when the Lead stalls (capped at `max_checkin=1`), optional `.tongtou/charter.toml`, deep Windows/Linux parity, and optional isolated git worktree mode.

</details>

---

## License

See [LICENSE](LICENSE) for full terms.
