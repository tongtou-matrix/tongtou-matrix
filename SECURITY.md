# Security policy

## Scope and boundaries

Tongtou Matrix runs local, offline demonstrations and verification. A passing
local check proves only that the supplied evidence satisfies published checks;
it does not confer external approval, production authorization, or a verified
login to any provider. The Web view accepts loopback connections only. Keep the one-time
pairing code private. It expires after 90 seconds or five failed guesses.
A new code invalidates its predecessor. The server accepts ten attempts
per minute per instance.

Browser APIs require an exact listener origin, a host-only HttpOnly
SameSite=Strict session cookie and per-page credentials with a fresh request
nonce. Sessions expire after 30 minutes. New tabs exchange a 15-second
single-use ticket for an independent page credential.
Logging out revokes the session and closes its browser streams (running jobs continue until explicitly stopped).
Reloading a page discards its credential.

The port suffix in `tongtou_session_<port>` prevents accidental replacement
by another instance. Browsers still send host cookies across ports. Treat
other services running on the same host as trusted. Each instance assumes
one local user. All its authenticated sessions can see and stop browser jobs,
including those started before a refresh or logout. Explicitly stop work
before leaving if it should end. Page approvals remain page-specific.
Request nonces prevent identical replays, but cannot
protect a compromised browser or replace operation-specific confirmation.
The peer dispatch endpoint accepts only the dedicated local CLI bridge.

## Web execution boundaries

- Native **Windows Preview** checks run on GitHub Actions (`windows-latest`)
  for Win32 state-directory ACLs, evidence seals, cross-platform libraries,
  Ollama window checks and `GlobalMemoryStatusEx`, the Web/Git allowlist,
  and inherited-HANDLE `--pair-fd` pairing. Cross-checks use `GOOS=windows`
  with `go vet`, `go build` and `go test -c`. The full `-race`, tmux and managed
  worktree isolation suites run on macOS and Linux (WSL2 on Windows).
  The caller must supply a private
  anonymous pipe for `--pair-fd`. Windows evidence rollback isolation
  returns `ErrUnsupportedPlatformIsolation`.
  Canonical byte/evidence wire seals run on Windows.
  Stepwise no-reparse file sealing returns `ErrUnsupportedWindowsStepwiseSeal` on Windows.
- `git worktree remove` deletes the checkout, including its `.gitignore`
  files. The workbench blocks cleanup when it finds ignored files.
  `gitOneShot` checks directories before launch. A same-UID process can
  still swap paths before Git opens them. The workbench trusts repository-local
  Git filters under the same UID.
- Stopping an active streaming seat stops its run, including sibling seats
  and subsequent review stages. A late stop for a finished seat leaves
  siblings running. Send only `run_id` to stop the run between stages.
  Kill-all stops all active runs and records run IDs from retained execution
  records, including runs released between stages. Each instance remembers up
  to 256 stopped run IDs in memory to block subsequent cross-examination.
  Ordinary completed executions expire after 10 minutes or when displaced by
  256 newer entries. Failed cleanup and pending evidence share a separate
  limit of one hour or 64 entries. Records holding a write lock are retained.
  For local processes, `reap_confirmed` covers
  only the original process group (PGID). Descendants that leave via
  `setsid` or `setpgid` fall outside it. Unconfirmed test cleanup keeps
  the workspace write lock and reports `cleanup_unconfirmed` until the
  instance restarts.
- Ollama reserves `OllamaOutputReserve = 1024 tokens` for output. Input
  estimates conservatively count UTF-8 bytes. Exact tokenizer counts can
  differ. Automated requests stop if the model digest is missing.

Do not put real credentials in demo input or issue reports. The redaction layer
is a defense in depth measure, not a substitute for credential rotation after
exposure. The `seats` command discovers local CLI candidates; a found binary
does not prove authentication, quota, or upstream routing.

## Reporting a vulnerability

Please use the repository's GitHub **Security → Report a vulnerability**
private reporting flow at
<https://github.com/tongtou-matrix/tongtou-matrix/security/advisories/new>.
Include affected version or commit, a minimal reproduction, impact, and a
suggested fix if available. Do not publish exploit details in a public issue
before maintainers have had a chance to triage and coordinate a fix.

For ordinary bugs without security impact, use GitHub Issues.
