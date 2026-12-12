<div align="center">
  <img src="assets/logo.jpg" width="84" alt="Tongtou Matrix seven-petal glass emblem" style="border-radius: 20px;">
  <h1>Tongtou Matrix</h1>
  <p><strong>Preview AI tasks, check reviewer independence and verify local evidence.</strong></p>
  <p><a href="LICENSE"><img alt="Fair Source: FSL-1.1-Apache-2.0" src="https://img.shields.io/badge/Fair%20Source-FSL--1.1--Apache--2.0-2f7d73"></a></p>
  <p><strong>English</strong> · <a href="README.zh-CN.md">简体中文</a></p>
</div>

Tongtou Matrix is **Fair Source (FSL-1.1-Apache-2.0)**. This license has no
OSI open source approval. See [LICENSE](LICENSE) and
[NOTICE](NOTICE) for terms and third-party notices.

## Start in 60 seconds

Requires Go as specified in `go.mod`. The demo needs no API key and makes no
outbound request.

```sh
git clone https://github.com/tongtou-matrix/tongtou-matrix.git
cd tongtou-matrix && go build -trimpath -o tongtou ./cmd/tongtou
./tongtou demo
./tongtou web --open
```

On interactive macOS and Linux terminals, `--open` tries to launch the browser.
With `CI=true` or redirected input or output, open the printed loopback URL
yourself. Keep it private. The page immediately clears the token from the URL
and uses the tab's `sessionStorage` to survive reloads. If storage is blocked,
reopen the original link. The page does not save your task or layout preference.

## Four workspaces

Opening the page reads the catalog, snapshot and history. Runs require confirmation.
Switch languages or themes without resending a task.

- **Workbench** runs one seat or an author with two reviewers and an optional
  fourth challenger. Try `sim:offline`. Check the redacted prompt, destinations
  and costs, confirm within 120 seconds, then inspect provenance and seal the result.
- **Evidence** packs a file up to 16 MiB. Keep the anchor SHA-256 separately
  and use it to verify a saved pack. The one-byte tamper experiment changes
  only a temporary sample.
- **History & Audit** shows persistent SHA-256 chain events and AEAD-encrypted
  sessions. Export redacted records, preview a purge before confirming it,
  or redact a log in memory.
- **Models & MCP** groups 16 routes by transport. Copy CLI install commands
  or client settings for Claude Code, Codex (TOML) and Cursor. A local self-check
  calls `initialize` and `tools/list`. Model drafts stay on the page and cannot run.

## Run and review offline

After building, use the following commands from the repository root.

```sh
export PATH="$PWD:$PATH"
printf 'Check the release notes for omissions.\n' | tongtou run --stdin
tongtou run --route sim:offline --prompt-file go.mod --transcript --seal
tongtou review --prompt-file go.mod --author sim:offline --reviewer sim:offline --reviewer sim:offline
tongtou observe --json
tongtou transcript status
```

`--stdin` and `--preview` stop at preview. For a file run, check the plan
and enter its one-use `preview_id` to proceed. In multi-seat runs, each seat receives the same
redacted brief with a role-specific prefix. Simulated seats provide no independent approval.
Use `--transcript` to save an encrypted session and `--seal` to pack a completed run.

The default state directory is `~/.tongtou`. Set `--state-dir DIR` to use a
private directory (0700) outside Git. To manage a saved session, use
`tongtou transcript export --session ID` or `tongtou transcript purge-preview --session ID`.
Review the scope before deleting with `tongtou transcript purge --session ID --scope-digest HEX --confirm`.
Use the digest from that preview. A changed scope requires a new preview.

`local:ollama` needs a running local service and model. Metered `api:*` calls
require `--allow-metered` on `run`, `review` or `web`, the matching provider
environment variable and an explicit route price in the state directory's
`rates.json`. See `tongtou run --help` for the format. Keep keys out of the UI.
The local estimate cannot cap provider charges.

## Seal one file

With the binary on PATH, run the printed `tongtou verify` command after signing.

```sh
tongtou pack --artifact go.mod --worktree . --out "$HOME/tongtou-proof" --task example
```

Use a regular file up to 16 MiB. Optional `--worktree` confines the input.
Choose a new or empty output directory outside Git. Avoid symlinks and
group- or world-writable output ancestors. An ephemeral Ed25519 test key
signs a V2 pack. The private key stays in memory. Save the original trust
anchor digest separately. A verification result of `LOCAL_PASS` with
`official_pass=false` confirms the local seal without granting review or
production approval.

## Command reference

| Command | Purpose | Success | Failure |
| --- | --- | ---: | ---: |
| `tongtou --help` | Show usage only | `0` | — |
| `tongtou --version` | Version and build identity | `0` | — |
| `tongtou demo [--json]` | Four offline positive and negative checks | `0` | `1` |
| `tongtou pack --artifact FILE --out DIR [--task ID] [--worktree DIR] [--json]` | Sign locally and print a verify command | `0` | `1` |
| `tongtou verify --dir DIR [--anchor PATH --anchor-sha256 HEX] [--json]` | Verify a local evidence pack | `0` | `1` |
| `tongtou redact --file PATH` or `--stdin` | Redact local input | `0` | `1` |
| `tongtou seats [--json]` | Discover 5 CLIs and 10 presets | `0` | `1` |
| `tongtou run --prompt-file FILE [--route ROUTE] [--model OLLAMA_MODEL]` | Preview one seat and request confirmation | `0` | `1` |
| `tongtou review --prompt-file FILE --author ROUTE --reviewer ROUTE --reviewer ROUTE [--blade ROUTE]` | Review one brief across three or four seats | `0` | `1` |
| `tongtou observe [--demo] [--json]` | Verify the persistent audit chain or run an isolated demo | `0` | `1` |
| `tongtou transcript status` | Inspect encrypted storage. Export and purge accept `--session ID` or `--all` | `0` | `1` |
| `tongtou transcript --demo [--json]` | Temporary encrypted transcript example | `0` | `1` |
| `tongtou mcp` | Read-only local MCP stdio endpoint | `0` | `1` |
| `tongtou web --open [--addr 127.0.0.1:0] [--locale en\|zh-CN]` | Start the loopback server. Omit `--open` for manual launch | `0` | `1` |

`0` means the command completed or the applicable public validation passed.
`1` means a command failed or usage was invalid. The diagnostic says
which. A local pass does **not** imply external human approval, a provider
login, available quota, or permission for real-world operations. `seats`
checks PATH and whether preset variables exist. Ollama requires no key.
CLI discovery never runs or installs binaries. `--check-version` is disabled.

<details>
<summary>Architecture and release boundary</summary>

```text
cmd/tongtou         CLI, demo, verifier, MCP and loopback Web
    │
    ├── evidence + seal + provenance  signed evidence and review rules
    ├── redact + transcript           local privacy and encrypted history
    ├── observe + ipc                  audit snapshots and read-only MCP
    ├── adapter + protocol + i18n      public integration contracts
    └── brand + web                    identity and embedded workbench
```

The initial release exposes the first 12 source-visible components. Additional
components may be opened in later waves. Their code and capabilities are not
part of this distribution. Any hosted commercial cloud service is a separate
product boundary. This repository does not bundle private engine modules.

</details>

<details>
<summary>FAQ</summary>

**Does the demo call providers or use real credentials?** No. It signs
synthetic evidence at run time in a temporary directory and cleans up on exit.

**Does finding a `claude`, `codex`, or other CLI mean it is ready?** No.
Presence is a filesystem observation. Authentication, quota, and upstream
routing remain `unverified` until separately checked by the operator.

**Can I expose the workbench on a LAN?** The Web command accepts loopback
addresses only. API requests also require the one-run token.

**Is FSL an open source license?** No. FSL is a Fair Source license with a
future Apache 2.0 grant described in [LICENSE](LICENSE).

</details>

Security reports: [SECURITY.md](SECURITY.md). Contributions and issue reports
are welcome through the GitHub repository.
