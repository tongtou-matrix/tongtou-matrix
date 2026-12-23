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
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const sessionUsage = `usage:
  tongtou session recover --wal PATH --key-fd N --session ID [--worktree DIR] [--expected-gen N] [--rescan] [--unscanned] [--json]
`

func readHexKeyFromFD(fd int) ([]byte, error) {
	if fd < 0 {
		return nil, errors.New("--key-fd must be >= 0")
	}
	f := os.NewFile(uintptr(fd), "wal-key-fd")
	if f == nil {
		return nil, errors.New("invalid --key-fd")
	}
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
		fmt.Fprint(os.Stdout, sessionUsage)
		if len(args) == 0 {
			return 1
		}
		return 0
	}
	if args[0] != "recover" {
		fmt.Fprint(os.Stderr, sessionUsage)
		return 1
	}
	return runSessionRecoverCmd(args[1:])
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
		SessionID:      *sessionID,
		WALPath:        *walPath,
		WALKey:         key,
		ExpectedMinGen: *expectedGen,
		WorktreeDir:    *worktree,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou session recover: %v\n", err)
		return 1
	}

	var unscanned *transcript.UnscannedRangeReport
	if *showUnscanned && *worktree != "" && res.Drift.BudgetExceeded {
		if u, uErr := transcript.InspectUnscannedRange(*worktree, res.Drift.ScannedPaths); uErr == nil {
			unscanned = &u
		}
	}
	if *doRescan && *worktree != "" && res.Decision.PrimaryState == protocol.RecoveryDriftUnverified {
		full, fErr := transcript.ScanWorkspaceFullCancelable(context.Background(), *worktree, nil)
		if fErr != nil {
			fmt.Fprintf(os.Stderr, "tongtou session recover --rescan: %v\n", fErr)
			return 1
		}
		dec, rErr := transcript.ReclassifyAfterFullRescan(res, full)
		if rErr != nil {
			fmt.Fprintf(os.Stderr, "tongtou session recover --rescan: %v\n", rErr)
			return 1
		}
		res.Decision = dec
		res.Drift = full
	}

	if *asJSON {
		out := struct {
			PrimaryState protocol.RecoveryState           `json:"primary_state"`
			HitStates    []protocol.RecoveryState         `json:"hit_states"`
			Prohibitions []protocol.ProhibitionToken      `json:"prohibitions"`
			HeadlineZH   string                           `json:"headline_zh"`
			Guide        []string                         `json:"guide,omitempty"`
			ResumePacket *protocol.ResumePacketV1         `json:"resume_packet,omitempty"`
			Unscanned    *transcript.UnscannedRangeReport `json:"unscanned,omitempty"`
			SameDiskNote string                           `json:"same_disk_note"`
		}{
			PrimaryState: res.Decision.PrimaryState,
			HitStates:    res.Decision.HitStates,
			Prohibitions: res.Decision.Prohibitions,
			HeadlineZH:   res.Decision.HeadlineZH,
			Guide:        res.Decision.DriftUnverifiedGuide,
			ResumePacket: res.ResumePacket,
			Unscanned:    unscanned,
			SameDiskNote: res.SameDiskNote,
		}
		_ = json.NewEncoder(os.Stdout).Encode(out)
	} else {
		fmt.Fprintf(os.Stdout, "state=%s prohibitions=%v headline=%s\n",
			res.Decision.PrimaryState, res.Decision.Prohibitions, res.Decision.HeadlineZH)
	}
	if res.Decision.PrimaryState == protocol.RecoveryHalted {
		return 1
	}
	return 0
}
