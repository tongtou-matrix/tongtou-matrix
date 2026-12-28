# Public roadmap

| Version | Status | Focus |
| --- | --- | --- |
| v0.7.0 | Shipped | Local-first multi-model workbench |
| v0.7.1 | Shipped | Hunk undo, Open in Editor, and platform-specific npm packages |
| v0.7.2 | Shipped | Fail-closed `.tongtou/charter.toml` display governance and compliant Brief Bridge v1 (`archive` + blind `review`) |
| v0.8.0 | Shipped | Parallel Git worktrees, commit+diff-bound local test evidence, Web `running` process bar, and manual-only screen-text guardrails |
| v0.9.0 | Shipped | Peer messaging, single-target write delegation, lead model hot-swap, SSRF-protected custom gateways, Windows CLI preview & native Brief Bridge `LockFileEx`, and local PR review reply drafts |
| v1.0.0 | Shipped | Managed worktree guards, Ollama context checks, one-time Web pairing, five-state progress with cancellation, and native Windows 13-package CI preview |
| v1.0.x | Maintenance | Occasional compatible fixes under SemVer 2.0.0 |
| v1.1.1 | Current source | Windows CLI discovery, fixed seats and explicit solo chat |
| v1.1.0 | Released | [Release notes](CHANGELOG.md) cover three-provider review, dispatch recovery, follow-up queues and desktop packaging |

Native Windows targets CLI, run, bus, Web pairing and chat, Ollama context checks and progress reporting. Native CI results are required for release. Use WSL2 for managed worktrees, process-group cleanup and trio.

The public build retains `*_clear_due_3x` fields for external advisory state compatibility. It includes no private cache reset thresholds.

Planned work is directional, not a release-date promise. Changes will be tracked
in public issues and release notes. Security reports follow [SECURITY.md](SECURITY.md).
