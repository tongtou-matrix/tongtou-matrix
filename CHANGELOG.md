# Changelog

## [1.1.1] — Unreleased

- Keep AGY, Grok Build and Codex in their assigned panes. Start read-only solo chat from setup with one eligible CLI. Solo replies carry no independent review vote.
- Show Windows installation diagnostics without executing candidates. Local approval binds the installation files and runtime to their identities and digests. A changed installation requires a new check. Approval does not verify the publisher.
- Download CLI archives from GitHub Releases by default. All three installers require one matching SHA256SUMS entry before extraction. npm remains a separate option.
- Use GitHub Releases for signed updates with `auto` and `global`. The unavailable `cn` option exits offline. Updates use only the verified primary URL.

## [1.1.0]

This entry describes the source tree. Check the version printed by `tongtou --version` after installing from a public channel. Unsigned desktop builds are restricted to managed machines.

### Review and evidence

- The workbench and server both check the underlying provider family across CLI and API routes. Three-provider review requires three distinct families. Unknown, ambiguous or overlapping identities block confirmation.
- The chair no longer gets a prefilled `ACCEPT`. Each seat must confirm the task, revision, byte count, SHA-256 of the exact file through EOF, its 16-hex prefix, the digest domain and the blocker count. The author adopts the text and the two reviewers approve it independently. A preview cannot establish acceptance.
- A durable ledger tracks pending consensus after an individual reply. Every seat must report outstanding items, even when the count is zero. Closing requires agreement on each item and no open work. A late finding reopens the decision.
- Original material and redacted copies retain separate digests. Windows evidence publication uses handle-relative, atomic, no-overwrite renames for each staged object. A journal lets recovery reconcile interrupted publication.

### Dispatch and recovery

- Write-through recovery records intent and dispatch start before calling a provider. Reusing a command ID with a different request fails. Duplicate requests reuse the recorded state. Unverified outcomes remain `unknown` and are never automatically resent.
- Local cancellation tracks process groups on macOS and Linux and uses Job Objects on Windows. Shutdown shares a three-second budget. Unconfirmed cleanup blocks conflicting writes.
- On Windows, supported CLI routes resolve known launcher shims and start the executable directly. Multiline UTF-8 prompts travel losslessly over stdin on supported routes, avoiding shell quoting and command-line length limits.
- Supported headless seats get a dedicated stdio MCP connection with only `peer_send`, `peer_read` and `peer_roster`. During blind review, reads are limited to the seat's own messages.
- [Persistent CLI connections](internal/adapter/README.md#persistent-cli-seats) are opt-in per route. Codex uses app-server over stdio and Claude uses bidirectional stream-json. Each seat tracks `active`, `idle_warm` and `dormant`. After five idle minutes, dormancy requires no pending work or approvals and verified process-tree exit.

### Workbench

- Six-step setup guides you through mode, CLI detection, seats, permissions, workspace and confirmation. Choose a model and effort level, check seat status lights, jump to the latest message, switch between Markdown source and preview, or reopen the previous conversation with **Cmd/Ctrl+Shift+T**.
- Queue, edit or cancel up to eight follow-ups per seat. The next message waits for a successful, saved turn. Changes to permissions, model or Pure Collaboration Mode pause the queue.
- Opt-in **Pure Collaboration Mode** requests a neutral tone without editing user configuration. Direct Claude sessions use safe mode. Other supported routes, including Claude with peer tools, use a prompt prefix only.
- Expand a command summary to inspect a bounded, redacted preview of eligible output. Concurrent login probes for the same credentials share one check. A successful live reply can turn a stale status green.
- Standalone Web sessions expire after 30 minutes of inactivity or 12 hours total. Successful user actions renew the idle window. Polling, event streams and heartbeats do not.

### Desktop packaging and project policy

- Desktop CI reads back all eight configured Electron fuses and checks snapshot slot 6 for `0x30`. The desktop shell also checks its bridge access and asynchronous filesystem use.
- [Linux packaging](packaging/desktop/linux/APPARMOR.md) includes a `.deb` with an AppArmor profile and an AppImage that checks its mounted entry point. Wayland CJK input support requires explicit opt-in after testing the local configuration.
- [TRADEMARK.md](TRADEMARK.md) explains attribution and branding for forks alongside the [FSL-1.1-Apache-2.0 license](LICENSE).
