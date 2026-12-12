<div align="center">
  <img src="assets/logo.jpg" width="84" alt="Tongtou Matrix seven-petal glass emblem" style="border-radius: 20px;">
  <h1>Tongtou Matrix</h1>
  <p><strong>Make multi-seat AI work inspectable: verify evidence, expose review provenance, and keep the local workbench honest.</strong></p>
  <p><a href="LICENSE"><img alt="Fair Source: FSL-1.1-Apache-2.0" src="https://img.shields.io/badge/Fair%20Source-FSL--1.1--Apache--2.0-2f7d73"></a></p>
  <p><strong>English</strong> · <a href="README.zh-CN.md">简体中文</a></p>
</div>

Tongtou Matrix is Fair Source software under **FSL-1.1-Apache-2.0**. It is not
an OSI-approved open source license. See [LICENSE](LICENSE) and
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

On interactive macOS and Linux terminals, `--open` launches the browser.
With `CI=true` or redirected input or output, open the printed loopback URL
yourself. Keep it private. The browser clears the capability token from the
fragment after reading it. Use the original URL again after a refresh.

- **Verify & Demo** runs four offline checks on load. Change one byte of a
  freshly signed manifest to compare snippets and SHA-256 hashes. Restore
  signs a new pack.
- **Redact** processes logs in local memory. Each JSON request is limited to
  64 KiB. Keep real keys out and review the output before copying.
- **Seats & MCP** lists 5 official CLI candidates and 10 built-in presets.
  Preview a Solo draft or an author with two reviewers and an optional fourth
  seat. Switching layouts neither calls models nor changes CLI defaults.
  Custom entries stay in the tab session and take an environment variable
  name only. Copy local MCP settings for Claude Code, Codex or Cursor.
  Use the TOML option for Codex user settings.
- **Pack & Audit** provides terminal commands and validates a sample SHA-256
  chain in memory. The sample records no user actions.

## Seal one file

From the repository root, add the built binary to this shell's PATH so you
can run the printed `tongtou verify` command verbatim.

```sh
export PATH="$PWD:$PATH"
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
| `tongtou --help` | Usage contract; **not a verification pass** | `0` | — |
| `tongtou --version` | Version and build identity | `0` | — |
| `tongtou demo [--json]` | Four offline positive and negative checks | `0` | `1` |
| `tongtou pack --artifact FILE --out DIR [--task ID] [--worktree DIR] [--json]` | Sign locally and print a verify command | `0` | `1` |
| `tongtou verify --dir DIR [--anchor PATH --anchor-sha256 HEX] [--json]` | Verify a local evidence pack | `0` | `1` |
| `tongtou redact --file PATH` or `--stdin` | Redact local input | `0` | `1` |
| `tongtou seats [--check-version] [--json]` | Discover 5 CLIs and 10 presets | `0` | `1` |
| `tongtou observe [--json]` | Inspect a local audit-chain example | `0` | `1` |
| `tongtou transcript --demo [--json]` | Temporary encrypted transcript example | `0` | `1` |
| `tongtou mcp` | Read-only local MCP stdio endpoint | `0` | `1` |
| `tongtou web [--open] [--addr 127.0.0.1:0] [--locale en\|zh-CN]` | Start local workbench | `0` | `1` |

`0` means the command completed or the applicable public validation passed.
`1` means validation failed or command usage was invalid; the diagnostic says
which. A local pass does **not** imply external human approval, a provider
login, available quota, or permission for real-world operations. `seats`
checks PATH and whether preset variables exist. Ollama requires no key.
It does not execute external CLIs unless `--check-version` is explicitly set;
it never installs them. A version shown by a PATH candidate is self-reported,
not proof that the executable came from its vendor.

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
components may be opened in later waves; their code and capabilities are not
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
