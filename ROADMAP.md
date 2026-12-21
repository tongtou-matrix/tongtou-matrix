# Public roadmap

| Version | Status | Focus |
| --- | --- | --- |
| v0.7.0 | Shipped | Local-first multi-model workbench |
| v0.7.1 | Shipped | Hunk undo, Open in Editor, and platform-specific npm packages |
| v0.7.2 | Shipped | Fail-closed `.tongtou/charter.toml` display governance and compliant Brief Bridge v1 (`archive` + blind `review`) |
| v0.8.0 | Shipped | Parallel Git worktrees, commit+diff-bound local test evidence, Web `running` process bar, and manual-only screen-text guardrails |
| v0.9.0 | Under review | Peer messaging, single-target write delegation, lead model hot-swap, SSRF-protected custom gateways, Windows CLI preview & native Brief Bridge `LockFileEx`, and local PR review reply drafts |
| v1.0.0 | Planned | Native Windows state-directory protection with Win32 DACLs and a ConPTY three-pane workspace, HttpOnly SameSite=Strict web sessions with CSRF protection, and clearer local progress/stall visibility and cancellation controls |

Scope clarification: the earlier four-provider, two-round review proposal has been removed from the public v1.0.0 plan. User-directed multi-model reviews, brief bridge, and offline signed evidence verification remain available. Native Windows support remains in CLI preview until runtime validation is complete.

The public build retains `*_clear_due_3x` fields for external advisory state compatibility. It includes no private cache reset thresholds.

Planned work is directional, not a release-date promise. Changes will be tracked
in public issues and release notes. Security reports follow [SECURITY.md](SECURITY.md).
