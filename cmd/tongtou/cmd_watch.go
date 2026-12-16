package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type watchAuditEntry struct {
	Timestamp  time.Time `json:"timestamp"`
	Session    string    `json:"session"`
	Role       string    `json:"role"`
	CLI        string    `json:"cli"`
	PaneID     string    `json:"pane_id"`
	Action     string    `json:"action"` // "auto_approve" | "auto_restart"
	Keys       []string  `json:"keys,omitempty"`
	Reason     string    `json:"reason"`
	PromptHash string    `json:"prompt_hash,omitempty"`
}

type watchSeatSnapshot struct {
	Role   string `json:"role"`
	CLI    string `json:"cli"`
	PaneID string `json:"pane_id,omitempty"`
	Probe  string `json:"probe_status"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

type watchTickResult struct {
	Session      string              `json:"session"`
	Timestamp    time.Time           `json:"timestamp"`
	Autonomous   bool                `json:"autonomous"`
	SessionAlive bool                `json:"session_alive"`
	Seats        []watchSeatSnapshot `json:"seats"`
}

func isCompactingScreen(screenText string) bool {
	low := strings.ToLower(normalizeScreenText(screenText))
	return strings.Contains(low, "compacting context") || strings.Contains(low, "compacting conversation")
}

func stripSpinnerRunes(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(spinnerRunes, r) {
			return -1
		}
		return r
	}, s)
}

func watchBottomHash(screenText string) string {
	clean := stripSpinnerRunes(normalizeScreenText(screenText))
	var lines []string
	for _, ln := range strings.Split(clean, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			lines = append(lines, t)
		}
	}
	if len(lines) > 10 {
		lines = lines[len(lines)-10:]
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:8])
}

func watchScreenHash(screenText string) string {
	clean := strings.TrimSpace(normalizeScreenText(screenText))
	sum := sha256.Sum256([]byte(clean))
	return hex.EncodeToString(sum[:8])
}

func watchRestartCountsPath(stateDirOverride, session string) (string, error) {
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(sdir, "trio")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "watch-restarts-"+session+".json"), nil
}

func loadWatchRestartCounts(stateDirOverride, session string) map[string]int {
	out := map[string]int{}
	p, err := watchRestartCountsPath(stateDirOverride, session)
	if err != nil {
		return out
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func saveWatchRestartCount(stateDirOverride, session, role string, count int) error {
	p, err := watchRestartCountsPath(stateDirOverride, session)
	if err != nil {
		return err
	}
	counts := loadWatchRestartCounts(stateDirOverride, session)
	counts[role] = count
	raw, err := json.MarshalIndent(counts, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicFile(p, raw)
}

func worktreesMatchCanonical(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return true
	}
	ka, errA := canonicalWorktreeKey(a)
	kb, errB := canonicalWorktreeKey(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ka == kb
}

const watchUsage = `usage: tongtou watch [--session SID] [--interval 10s] [--stall-timeout 8m] [--compact-timeout 15m] [--autonomous | --no-autonomous] [--once] [--state-dir DIR] [--json]
Zero-token pure-Go per-session watchdog for a 'tongtou trio' workspace:
  - Polls pane watermarks, foreground CLI processes, copy-mode (pane_in_mode), compacting context, and stall hashes
  - Emits deduplicated bus events (SEAT_NEEDS_USER, COMPACT_TIMEOUT_ALERT, STALL_ALERT, SEAT_EXITED); never auto-Esc
  - With --autonomous (or saved per-worktree opt-in), safely single-approves read-only/local-test Claude/Codex prompts
    with fail-closed audit logging (~/.tongtou/watch-audit.jsonl) and caps bare-shell auto-restarts at 2 per seat.`

func resolveWatchAutonomous(stateDirOverride, worktree string, explicitAuto, explicitNoAuto bool) bool {
	if explicitNoAuto {
		return false
	}
	if explicitAuto {
		return true
	}
	if strings.TrimSpace(worktree) == "" {
		return false
	}
	pref, ok, err := loadAutonomousPrefWithState(stateDirOverride, worktree)
	return err == nil && ok && pref.Enabled
}

func runWatch(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, watchUsage)
		return nil
	}
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	session := fs.String("session", "", "trio session ID (defaults to $TONGTOU_BUS_SESSION)")
	stateDir := fs.String("state-dir", "", "optional state dir override")
	interval := fs.Duration("interval", 10*time.Second, "poll interval (min 2s)")
	stallTimeout := fs.Duration("stall-timeout", 8*time.Minute, "busy stall alert timeout")
	compactTimeout := fs.Duration("compact-timeout", 15*time.Minute, "compacting context alert timeout")
	autonomous := fs.Bool("autonomous", false, "enable guarded single-approval and max-2 bare-shell restart")
	noAutonomous := fs.Bool("no-autonomous", false, "disable autonomous mode even if saved for this worktree")
	once := fs.Bool("once", false, "run a single watchdog tick and exit")
	asJSON := fs.Bool("json", false, "emit JSON tick summaries")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(watchUsage)
	}
	if *autonomous && *noAutonomous {
		return errors.New("ERR_CONFLICTING_FLAGS: --autonomous and --no-autonomous are mutually exclusive")
	}
	if *interval < 2*time.Second {
		*interval = 2 * time.Second
	}

	sid := strings.TrimSpace(*session)
	if sid == "" {
		sid = strings.TrimSpace(os.Getenv("TONGTOU_BUS_SESSION"))
	}
	if sid == "" {
		return errors.New("missing trio session (pass --session or set $TONGTOU_BUS_SESSION)")
	}
	if !validTrioSessionRe.MatchString(sid) {
		return errors.New("invalid trio session ID")
	}

	manifest, err := loadTrioManifestFromState(*stateDir, sid)
	if err != nil {
		return err
	}
	autoEnabled := resolveWatchAutonomous(*stateDir, manifest.Worktree, *autonomous, *noAutonomous)
	wd := newTrioWatchdog(*stateDir, sid, *interval, *stallTimeout, *compactTimeout, autoEnabled)

	printTick := func(res watchTickResult) error {
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(res)
		}
		parts := make([]string, 0, len(res.Seats))
		for _, s := range res.Seats {
			entry := fmt.Sprintf("%s=%s(%s)", s.Role, s.State, s.Probe)
			if s.Detail != "" {
				entry += "[" + s.Detail + "]"
			}
			parts = append(parts, entry)
		}
		fmt.Fprintf(os.Stdout, "WATCH session=%s alive=%t autonomous=%t %s\n",
			res.Session, res.SessionAlive, res.Autonomous, strings.Join(parts, " "))
		return nil
	}

	res, err := wd.Tick()
	if err != nil {
		return err
	}
	if perr := printTick(res); perr != nil {
		return perr
	}
	if *once || !res.SessionAlive {
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ticker := time.NewTicker(wd.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			tickRes, terr := wd.Tick()
			if terr != nil {
				return terr
			}
			if perr := printTick(tickRes); perr != nil {
				return perr
			}
			if !tickRes.SessionAlive {
				return nil
			}
		}
	}
}
