package main

import (
	"errors"
	"fmt"
	"os"
)

// Version and Commit are overridden by release builds using -ldflags.
var Version = "dev"
var Commit = "unknown"

const usage = `Tongtou Matrix — local evidence and governance tools

Usage: tongtou <command> [options]

  demo [--json]             Run a 60-second offline synthetic verification
  web [--state-dir DIR] [--worktree DIR] [--allow-metered] [--open] [--addr ADDR] [--locale en|zh-CN]
                            Serve the loopback workbench, optionally open a browser
  pack --artifact FILE --out DIR [--task ID] [--worktree DIR] [--json]
                            Sign a local test pack in an empty directory outside Git
  verify --dir DIR [--anchor PATH --anchor-sha256 HEX] [--json]
                            LOCAL_PASS verifies a test seal without review approval
  redact --file FILE        Redact local text (or use --stdin)
  seats [--check-version] [--json]
                            Discover CLI candidates and presets (--check-version disabled)
  run --prompt-file FILE [--route sim:offline] [--model MODEL]
  review --prompt-file FILE --author ROUTE --reviewer ROUTE --reviewer ROUTE [--blade ROUTE]
                            Preview, then confirm with the displayed ID
                            [--state-dir DIR] [--allow-metered] [--transcript] [--preview] [--seal] [--json]
  observe [--state-dir DIR] [--demo] [--json]
                            Verify the persistent audit chain or an isolated example
  transcript status|export|purge-preview|purge [--state-dir DIR] [--json]
                            Select --session ID or --all, purge with --scope-digest HEX --confirm
  transcript --demo         Try encrypted local transcript export
  mcp [--state-dir DIR] [--worktree DIR]
                            Start the read-only stdio MCP server
  help, --help, -h          Show this usage; not a verification pass
  version, --version, -v    Show version

Exit codes: 0 = command succeeded or public verification rules passed;
            1 = verification failed or CLI usage error (see diagnostic).

Get started: tongtou demo
             tongtou web --open
`

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, "missing command; run tongtou --help\n")
		return 1
	}
	var err error
	switch args[0] {
	case "help", "--help", "-h":
		if len(args) != 1 {
			err = errors.New("help takes no arguments")
			break
		}
		fmt.Fprint(os.Stdout, usage)
	case "version", "--version", "-v":
		if len(args) != 1 {
			err = errors.New("version takes no arguments")
			break
		}
		fmt.Fprintf(os.Stdout, "tongtou %s", Version)
		if Commit != "" && Commit != "unknown" {
			fmt.Fprintf(os.Stdout, " (%s)", Commit)
		}
		fmt.Fprintln(os.Stdout)
	case "demo":
		err = runDemo(args[1:])
	case "pack":
		err = runPack(args[1:])
	case "verify":
		err = runVerify(args[1:])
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
	default:
		err = fmt.Errorf("unknown command %q; run tongtou --help", args[0])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou: %s\n", err)
		return 1
	}
	return 0
}
