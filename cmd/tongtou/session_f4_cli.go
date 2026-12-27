package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const sessionF4Usage = `usage:
  tongtou session pending [--state-dir DIR] [--json] [--reconcile]
  tongtou session recover --wal PATH --key-fd N --session ID [--worktree DIR] [--state-meta PATH] [--expected-gen N] [--rescan] [--unscanned] [--json]
  tongtou session resume-plan --wal PATH --key-fd N --session ID --route ID [--worktree DIR] [--state-meta PATH] [--expected-gen N] [--json]
  tongtou session rollback --wal PATH --key-fd N --session ID [--worktree DIR] [--state-meta PATH] [--expected-gen N] [--clear-epoch N] --confirm [--json]
`

func runSessionResumePlanCmd(args []string) int {
	if isHelpArg(args) {
		fmt.Fprint(os.Stdout, sessionF4Usage)
		return 0
	}
	fs := flag.NewFlagSet("session resume-plan", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	walPath := fs.String("wal", "", "recovery WAL path")
	keyFD := fs.Int("key-fd", -1, "inherited FD carrying 64-char hex 32-byte WAL MAC key")
	sessionID := fs.String("session", "", "session identifier")
	routeID := fs.String("route", "", "target model route id")
	worktree := fs.String("worktree", "", "optional workspace directory")
	stateMeta := fs.String("state-meta", "", "optional state.meta.json")
	expectedGen := fs.Uint64("expected-gen", 0, "expected minimum monotonic generation")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprint(os.Stderr, sessionF4Usage)
		return 1
	}
	if strings.TrimSpace(*walPath) == "" || strings.TrimSpace(*sessionID) == "" || strings.TrimSpace(*routeID) == "" {
		fmt.Fprintln(os.Stderr, "tongtou session resume-plan: --wal, --session, and --route are required")
		return 1
	}
	key, err := readHexKeyFromFD(*keyFD)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou session resume-plan: %v\n", err)
		return 1
	}
	defer clear(key)

	eval, err := transcript.EvaluateSessionRecovery(transcript.RecoveryEvalInput{
		SessionID:          *sessionID,
		WALPath:            *walPath,
		WALKey:             key,
		ExpectedMinGen:     *expectedGen,
		WorktreeDir:        *worktree,
		StateMetaPath:      *stateMeta,
		ExpectedWriterVer:  "v1.1.0",
		MaxSupportedSchema: currentStateSchemaVer,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou session resume-plan: %v\n", err)
		return 1
	}
	plan, err := transcript.PlanAutoResume(eval, *routeID, transcript.DefaultRouteResumePolicy())
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou session resume-plan: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(struct {
			transcript.AutoResumePlan
			Commands []b02Unresolved `json:"unresolved_commands"`
		}{plan, b02UnresolvedCommands(eval.WAL)})
	} else {
		for _, row := range b02UnresolvedCommands(eval.WAL) {
			if err := b02Print(os.Stdout, row); err != nil {
				return 1
			}
		}
		fmt.Fprintf(os.Stdout, "action=%s state=%s route=%s eg05_downgraded=%t headline=%s\n",
			plan.Action, plan.PrimaryState, plan.RouteID, plan.DowngradedByEG05, plan.HeadlineZH)
		fmt.Fprintf(os.Stdout, "note=%s\n", plan.ActionNoteZH)
		fmt.Fprintf(os.Stdout, "verified_routes=%v disabled_routes=%v\n", plan.VerifiedRoutes, plan.DisabledRoutes)
	}
	if plan.PrimaryState == protocol.RecoveryHalted {
		return 1
	}
	return 0
}

func runSessionRollbackCmd(args []string) int {
	if isHelpArg(args) {
		fmt.Fprint(os.Stdout, sessionF4Usage)
		return 0
	}
	fs := flag.NewFlagSet("session rollback", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	walPath := fs.String("wal", "", "recovery WAL path")
	keyFD := fs.Int("key-fd", -1, "inherited FD carrying 64-char hex 32-byte WAL MAC key")
	sessionID := fs.String("session", "", "session identifier")
	worktree := fs.String("worktree", "", "optional workspace directory")
	stateMeta := fs.String("state-meta", "", "optional state.meta.json")
	expectedGen := fs.Uint64("expected-gen", 0, "expected minimum monotonic generation")
	clearEpoch := fs.Uint64("clear-epoch", 0, "clear epoch for context rollback record")
	confirm := fs.Bool("confirm", false, "explicit user confirmation required")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprint(os.Stderr, sessionF4Usage)
		return 1
	}
	if strings.TrimSpace(*walPath) == "" || strings.TrimSpace(*sessionID) == "" {
		fmt.Fprintln(os.Stderr, "tongtou session rollback: --wal and --session are required")
		return 1
	}
	if !*confirm {
		fmt.Fprintln(os.Stderr, "tongtou session rollback: explicit --confirm required (no disk write performed)")
		return 1
	}
	key, err := readHexKeyFromFD(*keyFD)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou session rollback: %v\n", err)
		return 1
	}
	defer clear(key)

	rcpt, err := transcript.RollbackSessionContext(transcript.ContextRollbackInput{
		SessionID:          *sessionID,
		WALPath:            *walPath,
		WALKey:             key,
		ExpectedMinGen:     *expectedGen,
		ClearEpoch:         *clearEpoch,
		StateMetaPath:      *stateMeta,
		ExpectedWriterVer:  "v1.1.0",
		MaxSupportedSchema: currentStateSchemaVer,
		WorktreeDir:        *worktree,
		UserConfirmed:      *confirm,
	})
	if err != nil {
		if errors.Is(err, transcript.ErrRollbackPostCommitEvent) && rcpt.WALCommitted {
			if *asJSON {
				_ = json.NewEncoder(os.Stdout).Encode(rcpt)
			}
			fmt.Fprintf(os.Stderr, "tongtou session rollback: wal_committed=true seq=%d (do not retry rollback): %v\n", rcpt.Seq, err)
			return 1
		}
		fmt.Fprintf(os.Stderr, "tongtou session rollback: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(rcpt)
	} else {
		fmt.Fprintf(os.Stdout, "rollback=ok session=%s seq=%d disk_touched=%t headline=%s\n",
			rcpt.SessionID, rcpt.Seq, rcpt.DiskTouched, rcpt.HeadlineZH)
	}
	return 0
}
