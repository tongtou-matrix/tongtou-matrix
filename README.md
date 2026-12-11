<div align="center">
  <img src="assets/logo.jpg" width="84" alt="Tongtou Matrix seven-petal glass emblem" style="border-radius: 20px;">
  <h1>Tongtou Matrix</h1>
  <p><strong>Make multi-seat AI work inspectable: verify evidence, expose review provenance, and keep the local cockpit honest.</strong></p>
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
./tongtou web
```

The Web command prints a loopback URL containing a one-run capability token.
Open it locally; the browser removes the token from its URL fragment after
reading it. The Solo / Multi-Seat switch changes only the visible layout.

## What is here

- **Live-signed offline demo:** generates temporary Ed25519 keys and current
  timestamps, then proves a valid pack passes and a tampered pack fails.
- **Review provenance:** distinguishes same-provider self-review from
  independent multi-provider review using public rule checks.
- **Local redaction:** removes credential and host-path fragments before output.
- **Evidence verification:** checks pack structure, hashes, signatures, and an
  optional pinned trust anchor without a cloud call.
- **Read-only observability:** shows a local health snapshot and verifies an
  append-only SHA-256 audit chain.
- **Private local cockpit:** embedded assets, loopback binding, capability-token
  API access, and honest CLI presence versus unverified account status.

## Command reference

| Command | Purpose | Success | Failure |
| --- | --- | ---: | ---: |
| `tongtou --help` | Usage contract; **not a verification pass** | `0` | — |
| `tongtou --version` | Version and build identity | `0` | — |
| `tongtou demo [--json]` | Four offline positive and negative checks | `0` | `1` |
| `tongtou verify --dir DIR [--anchor PATH --anchor-sha256 HEX] [--json]` | Verify a local evidence pack | `0` | `1` |
| `tongtou redact --file PATH` or `--stdin` | Redact local input | `0` | `1` |
| `tongtou seats [--check-version] [--json]` | Discover official CLI candidates | `0` | `1` |
| `tongtou observe [--json]` | Inspect a local audit-chain example | `0` | `1` |
| `tongtou transcript --demo [--json]` | Temporary encrypted transcript example | `0` | `1` |
| `tongtou mcp` | Read-only local MCP stdio endpoint | `0` | `1` |
| `tongtou web [--addr 127.0.0.1:0] [--locale en\|zh-CN]` | Start local cockpit | `0` | `1` |

`0` means the command completed or the applicable public validation passed.
`1` means validation failed or command usage was invalid; the diagnostic says
which. A local pass does **not** imply external human approval, a provider
login, available quota, or permission for real-world operations. `seats`
does not execute external CLIs unless `--check-version` is explicitly set;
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
    └── brand + web                    identity and embedded cockpit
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

**Can I expose the cockpit on a LAN?** The Web command accepts loopback
addresses only. API requests also require the one-run token.

**Is FSL an open source license?** No. FSL is a Fair Source license with a
future Apache 2.0 grant described in [LICENSE](LICENSE).

</details>

Security reports: [SECURITY.md](SECURITY.md). Contributions and issue reports
are welcome through the GitHub repository.
