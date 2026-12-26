package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const sessionUsage = `usage:
  tongtou session recover --wal PATH --key-fd N --session ID [--worktree DIR] [--state-meta PATH] [--expected-gen N] [--rescan] [--unscanned] [--json]
`

func readHexKeyFromFD(fd int) ([]byte, error) {
	if fd < 0 {
		return nil, errors.New("--key-fd must be >= 0")
	}
	f := os.NewFile(uintptr(fd), "wal-key-fd")
	if f == nil {
		return nil, errors.New("invalid --key-fd")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	clear(raw)
	if err != nil || len(key) != 32 {
		clear(key)
		return nil, errors.New("WAL key must be 64 hex characters (32 bytes)")
	}
	return key, nil
}

// runSessionCmd implements the F2 session recovery CLI entrypoint (wired into
// main.go during I23 integration per Plan V3.6 §8.2).
func runSessionCmd(args []string) int {
	if err := RejectInsecurePassphraseFlags(args); err != nil {
		fmt.Fprintf(os.Stderr, "tongtou session: %v\n", err)
		return 1
	}
	for _, a := range args {
		if a == "--key" || strings.HasPrefix(a, "--key=") {
			fmt.Fprintln(os.Stderr, "tongtou session: --key on argv is forbidden; use --key-fd")
			return 1
		}
	}
	if len(args) == 0 || isHelpArg(args) {
		fmt.Fprint(os.Stdout, sessionF4Usage)
		if len(args) == 0 {
			return 1
		}
		return 0
	}
	switch args[0] {
	case "pending":
		return runB02Recovery(args[1:])
	case "recover":
		return runSessionRecoverCmd(args[1:])
	case "resume-plan":
		return runSessionResumePlanCmd(args[1:])
	case "rollback":
		return runSessionRollbackCmd(args[1:])
	default:
		fmt.Fprint(os.Stderr, sessionF4Usage)
		return 1
	}
}

func runSessionRecoverCmd(args []string) int {
	if isHelpArg(args) {
		fmt.Fprint(os.Stdout, sessionUsage)
		return 0
	}
	fs := flag.NewFlagSet("session recover", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	walPath := fs.String("wal", "", "recovery WAL path")
	keyFD := fs.Int("key-fd", -1, "inherited FD carrying 64-char hex 32-byte WAL MAC key")
	sessionID := fs.String("session", "", "session identifier")
	worktree := fs.String("worktree", "", "optional workspace directory for bounded drift scan")
	stateMeta := fs.String("state-meta", "", "optional state.meta.json for version_back/high-schema check")
	expectedGen := fs.Uint64("expected-gen", 0, "expected minimum monotonic generation")
	doRescan := fs.Bool("rescan", false, "explicit user-confirmed full foreground rescan (§6.4 ①)")
	showUnscanned := fs.Bool("unscanned", false, "show read-only unscanned range beyond budget (§6.4 ③)")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprint(os.Stderr, sessionUsage)
		return 1
	}
	if strings.TrimSpace(*walPath) == "" || strings.TrimSpace(*sessionID) == "" {
		fmt.Fprintln(os.Stderr, "tongtou session recover: --wal and --session are required")
		return 1
	}
	key, err := readHexKeyFromFD(*keyFD)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou session recover: %v\n", err)
		return 1
	}
	defer clear(key)

	res, err := transcript.EvaluateSessionRecovery(transcript.RecoveryEvalInput{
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
		fmt.Fprintf(os.Stderr, "tongtou session recover: %v\n", err)
		return 1
	}

	hasDriftUnverified := slices.Contains(res.Decision.HitStates, protocol.RecoveryDriftUnverified)
	var unscanned *transcript.UnscannedRangeReport
	if *showUnscanned {
		if *worktree == "" {
			fmt.Fprintln(os.Stderr, "tongtou session recover --unscanned: --worktree is required")
			return 1
		}
		if res.DriftScanErr != "" {
			fmt.Fprintf(os.Stderr, "tongtou session recover --unscanned: workspace scan failed: %s\n", res.DriftScanErr)
			return 1
		}
		if !res.Drift.BudgetExceeded {
			fmt.Fprintln(os.Stderr, "tongtou session recover --unscanned: bounded scan did not hit cutoff")
			return 1
		}
		u, uErr := transcript.InspectUnscannedRange(*worktree, res.Drift.ScannedPaths)
		if uErr != nil {
			fmt.Fprintf(os.Stderr, "tongtou session recover --unscanned: %v\n", uErr)
			return 1
		}
		unscanned = &u
	}
	// F2-06 / F2-07: handle secondary drift_unverified too, with cancelable context + progress + full rebuild!
	if *doRescan {
		if *worktree == "" {
			fmt.Fprintln(os.Stderr, "tongtou session recover --rescan: --worktree is required")
			return 1
		}
		if hasDriftUnverified {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			full, fErr := transcript.ScanWorkspaceFullCancelable(ctx, *worktree, func(files int, bytes int64) {
				if !*asJSON && files%100 == 0 {
					fmt.Fprintf(os.Stderr, "rescan progress: files=%d bytes=%d\n", files, bytes)
				}
			})
			if fErr != nil {
				fmt.Fprintf(os.Stderr, "tongtou session recover --rescan: %v\n", fErr)
				return 1
			}
			rebuilt, rErr := transcript.ReclassifyAfterFullRescan(res, full, time.Now().UTC())
			if rErr != nil {
				fmt.Fprintf(os.Stderr, "tongtou session recover --rescan: %v\n", rErr)
				return 1
			}
			res = rebuilt
		}
	}

	if *asJSON {
		out := struct {
			Commands      []b02Unresolved                  `json:"unresolved_commands"`
			PrimaryState  protocol.RecoveryState           `json:"primary_state"`
			HitStates     []protocol.RecoveryState         `json:"hit_states"`
			Prohibitions  []protocol.ProhibitionToken      `json:"prohibitions"`
			HeadlineZH    string                           `json:"headline_zh"`
			Guide         []string                         `json:"guide,omitempty"`
			ResumePacket  *protocol.ResumePacketV1         `json:"resume_packet,omitempty"`
			Unscanned     *transcript.UnscannedRangeReport `json:"unscanned,omitempty"`
			ReadOnlyGuard bool                             `json:"readonly_self_guard"`
			SameDiskNote  string                           `json:"same_disk_note"`
		}{
			Commands:      b02UnresolvedCommands(res.WAL),
			PrimaryState:  res.Decision.PrimaryState,
			HitStates:     res.Decision.HitStates,
			Prohibitions:  res.Decision.Prohibitions,
			HeadlineZH:    res.Decision.HeadlineZH,
			Guide:         res.Decision.DriftUnverifiedGuide,
			ResumePacket:  res.ResumePacket,
			Unscanned:     unscanned,
			ReadOnlyGuard: res.ReadOnlySelfGuard,
			SameDiskNote:  res.SameDiskNote,
		}
		_ = json.NewEncoder(os.Stdout).Encode(out)
	} else {
		fmt.Fprintf(os.Stdout, "state=%s hits=%v prohibitions=%v readonly=%t headline=%s\n",
			res.Decision.PrimaryState, res.Decision.HitStates, res.Decision.Prohibitions, res.ReadOnlySelfGuard, res.Decision.HeadlineZH)
		for _, row := range b02UnresolvedCommands(res.WAL) {
			if err := b02Print(os.Stdout, row); err != nil {
				return 1
			}
		}
		if len(res.Decision.DriftUnverifiedGuide) > 0 {
			fmt.Fprintf(os.Stdout, "guide=%s\n", strings.Join(res.Decision.DriftUnverifiedGuide, " | "))
		}
		if unscanned != nil {
			fmt.Fprintf(os.Stdout, "unscanned_files=%d unscanned_dirs=%v\n", unscanned.UnscannedFiles, unscanned.UnscannedDirs)
		}
		fmt.Fprintf(os.Stdout, "same_disk_note=%s\n", res.SameDiskNote)
	}
	if res.Decision.PrimaryState == protocol.RecoveryHalted {
		return 1
	}
	return 0
}
