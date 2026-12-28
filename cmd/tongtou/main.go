package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

// Version and Commit are overridden by release builds using -ldflags.
var Version = brand.DefaultEngineVersion
var Commit = "unknown"

const usage = `Tongtou Matrix — 1-Window 3-Pane cross-vendor AI workbench & local evidence CLI

Usage: tongtou <command> [options]

Visual Workbench (Loopback Browser IDE):
  web [--addr 127.0.0.1:17788] [--open] [--pair-fd N] [--locale zh-CN|en] [--worktree DIR] [--state-dir DIR] [--allow-metered]
                            Serve the 1-Window 3-Pane loopback workbench (one-time 90s code, type pair to renew)
                            HttpOnly, SameSite=Strict cookie, in-memory CSRF and MessageChannel tabs. No #token= URLs.
                            Ollama /api/ps checks the loaded window. Unknown or insufficient context stops automation.
                            Progress, heartbeat only, no signal, cancelling and cancelled track local work.
                            macOS/Linux support process-group cleanup and managed Worktrees with PR checks.
                            gitOneShot rechecks directories with O_NOFOLLOW. Paths use path_id. Force returns 409 force_disabled.
                            Windows CLI includes run and bus. Use WSL2 for trio and managed Worktrees.
` + webBoundaries + `

Terminal 1-Window 3-Pane Workspace & Multi-Directional Bus:
  trio [-c] [--backend auto|iterm2|tmux] [--lead agy] [--deputy-a grok] [--deputy-b codex] [--pick] [--autonomous] [--dry-run]
                            Launch a 3-pane workspace (native iTerm2 or tmux; default AGY + Grok Build 4.7 medium + Codex)
  watch [--session SID] [--interval 10s] [--stall-timeout 8m] [--compact-timeout 15m] [--autonomous] [--once] [--json]
                            Zero-token pure-Go per-session watchdog (copy-mode safe, stall/compact alerts, guarded opt-in)
  bus <send|read|wait|seal|status> [--session SID] ...
                            Zero-token multi-directional pkg/protocol.Envelope bus & Caliber-A sha256_16 sealer
  peer [--to all|lead|deputy_a|deputy_b|blade] [--converge] "<message or neutral brief>"
                            Direct all-seat A<->B<->C live mesh bridge (--converge escalates to single-pass 5-step sign-off)
  blade [--mode audit|plan] --via agy|claude [--diff] [--file PATH] [--out FILE]
                            Invoke the on-demand 4th Challenger Blade (Claude Sonnet/Opus 5.5 slim-feed specialist)
  update [--check] [--source auto|global|cn] [--json]
                            Ed25519-verified update via GitHub Releases (auto/global). cn exits offline.

Terminal CLI Commands (Non-Interactive & Scriptable):
  demo [--json]             Run a 60-second offline 4-check cryptographic & redaction proof
  seats [--check-version] [--json]
                            Discover 5 local CLIs and 10 API/local presets (--check-version disabled)
  run --prompt-file FILE [--route sim:offline] [--model MODEL]
  review --prompt-file FILE --author ROUTE --reviewer ROUTE --reviewer ROUTE [--blade ROUTE]
                            Preview sanitized prompt, then confirm with the displayed preview_id
                            [--state-dir DIR] [--allow-metered] [--transcript] [--preview] [--seal] [--json]
  redact --file FILE        Redact local secrets & host paths from a file (or use --stdin)
  pack --artifact FILE --out DIR [--task ID] [--worktree DIR] [--json]
                            Sign a local Ed25519 V2 evidence pack outside Git
  verify --dir DIR [--anchor PATH --anchor-sha256 HEX] [--json]
                            Verify an evidence pack; LOCAL_PASS verifies a local seal without review approval
  bundle <export|verify>    Export P0-redacted <=8 KiB offline request bundles or verify Ed25519 report projections
  observe [--state-dir DIR] [--demo] [--json]
                            Verify the persistent SHA-256 audit hash chain or an isolated example
  transcript status|export|purge-preview|purge [--state-dir DIR] [--json]
                            Manage 0600 AEAD encrypted transcripts (--session ID | --all, --scope-digest HEX --confirm)
  transcript --demo         Run an isolated AEAD encrypted local transcript export self-test
  mcp [--state-dir DIR] [--worktree DIR]
                            Start the directory-confined read-only stdio MCP server
  state <status|recover|migrate>
                            Inspect M0-M5b state root, run §2.4a recovery, or MigrationTxn v1 (--confirm)
  vault recover             Archive prior Vault ciphertext and rebuild or import verified backup (--confirm)
  worktree check [--git-bin PATH] [--json]
                            Report the native worktree gate (Git >= 2.54.0)
  session recover --wal PATH --key-fd N --session ID [--worktree DIR] [--state-meta PATH] [--json]
                            Run F2 WAL replay, bounded drift scan, and ResumePacket v1 recovery
  preflight | doctor [--json] [--check-route ID --user-confirm]
                            Inspect 11-family zero-egress readiness or run a user-confirmed 3-segment probe
  desktop-core [--socket-path PATH] [--worktree DIR] [--state-dir DIR] [--locale zh-CN|en]
                            Run the Contract L desktop sidecar over local UDS/Pipe TLS 1.3 mTLS (zero TCP)
  help [command], --help, -h
                            Show this usage (or command usage); not a verification pass
  version, --version, -v    Show version (the version subcommand includes the build commit)

Exit codes: 0 = command succeeded or public verification rules passed;
            1 = verification failed or CLI usage error (see diagnostic).

Models: AGY, Grok Build and Codex by default. See tongtou seats for nine API presets and local Ollama.
Bus: same-UID writers can change unsigned payload_expires_at_unix. Expired summaries remain visible.
     Missing legacy attachments without a recorded expiry fail closed after GC.
Releases follow SemVer 2.0.0. Run tongtou --version to check the installed version.

Get started: tongtou demo
             tongtou web --open --locale zh-CN
`

const webBoundaries = `  Native Windows Preview checks run on GitHub Actions (windows-latest) for Win32 state directory ACLs,
  evidence seals, cross-platform libraries, Ollama window checks and GlobalMemoryStatusEx, the Web/Git
  allowlist and inherited-HANDLE --pair-fd pairing. GOOS=windows checks use go vet, go build and go test -c.
  Full -race, tmux and managed worktree isolation suites run on macOS and Linux (WSL2 on Windows).
  Windows --pair-fd requires a caller-supplied private anonymous pipe. Only the pipe type is checked.
  Evidence rollback isolation on Windows returns ErrUnsupportedPlatformIsolation.
  Canonical byte/evidence wire seals run on Windows.
  Stepwise no-reparse file sealing returns ErrUnsupportedWindowsStepwiseSeal on Windows.
  After refresh, pair again. Authenticated sessions on one instance can see and stop its browser jobs.
  Stopping an active streaming seat stops its run, including sibling seats and subsequent review stages.
  After a seat finishes, send only run_id to stop the entire run.
  git worktree remove deletes the checkout including its .gitignore files. Ignored files block cleanup.
  For local processes, reap_confirmed covers the original process group (PGID). Descendants that leave
  via setsid or setpgid are outside that group.
  Unconfirmed test cleanup retains the workspace write lock and reports cleanup_unconfirmed until restart.
  OllamaOutputReserve = 1024 tokens for output. Input estimates conservatively count UTF-8 bytes and may
  differ from tokenizer counts. A missing model digest stops automated requests.
  gitOneShot blocks detected pre-launch swaps. A brief same-UID race remains until Git opens the paths.
  Repository-local Git filters are trusted under the same UID.`

func main() { os.Exit(run(os.Args[1:])) }

func isHelpArg(args []string) bool {
	return len(args) == 1 && (args[0] == "--help" || args[0] == "-h")
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, "missing command; run tongtou --help\n")
		return 1
	}
	var err error
	switch args[0] {
	case "help", "--help", "-h":
		if len(args) == 2 && args[0] == "help" {
			switch args[1] {
			case "help":
				fmt.Fprint(os.Stdout, usage)
				return 0
			case "version":
				fmt.Fprintln(os.Stdout, "usage: tongtou version | --version | -v\nPrint version and build commit.")
				return 0
			default:
				return run([]string{args[1], "--help"})
			}
		}
		if len(args) != 1 {
			err = errors.New("usage: tongtou help [command]")
			break
		}
		fmt.Fprint(os.Stdout, usage)
	case "version", "--version", "-v":
		if len(args) != 1 {
			err = errors.New("version takes no arguments")
			break
		}
		fmt.Fprintf(os.Stdout, "tongtou %s", Version)
		if args[0] == "version" && Commit != "" && Commit != "unknown" {
			fmt.Fprintf(os.Stdout, " (%s)", Commit)
		}
		fmt.Fprintln(os.Stdout)
	case "demo":
		err = runDemo(args[1:])
	case "pack":
		err = runPack(args[1:])
	case "verify":
		err = runVerify(args[1:])
	case "bundle":
		err = runBundle(args[1:])
	case "redact":
		err = runRedact(args[1:])
	case "seats":
		err = runSeats(args[1:])
	case "run", "review":
		err = runCommand(args[0], args[1:])
	case "observe":
		err = runObserve(args[1:])
	case "transcript":
		err = runTranscript(args[1:])
	case "mcp":
		err = runMCP(args[1:])
	case "web":
		err = runWeb(args[1:])
	case "trio":
		err = runTrio(args[1:])
	case "watch":
		err = runWatch(args[1:])
	case "bus":
		err = runBus(args[1:])
	case "blade":
		err = runBlade(args[1:])
	case "peer":
		err = runPeerCLI(args[1:])
	case "update":
		err = runUpdate(args[1:])
	case "state":
		return runStateCmd(args[1:])
	case "vault":
		return runVaultCmd(args[1:])
	case "worktree":
		err = runWorktreeCmd(args[1:])
	case "session":
		return runSessionCmd(args[1:])
	case "preflight", "doctor":
		err = runPreflightCmd(args[1:])
	case "desktop-core":
		err = runDesktopCore(args[1:])
	default:
		err = fmt.Errorf("unknown command %q; run tongtou --help", args[0])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou: %s\n", err)
		return 1
	}
	return 0
}
