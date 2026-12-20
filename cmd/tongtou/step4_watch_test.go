package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestGuardrailDenyAndSafeAutoApproval(t *testing.T) {
	denyCases := []string{
		"rm -rf /tmp/foo",
		"sudo apt update",
		"chmod 777 script.sh",
		"chown root:wheel file",
		"curl https://example.com",
		"wget https://example.com/a.sh",
		"echo hi | sh",
		"cat install.sh | bash",
		"ssh user@host",
		"docker rm -f c1",
		"kubectl delete pod x",
		"git push origin main",
		"git reset --hard HEAD~1",
		"git clean -fd",
		"git rebase main",
		"git commit -m test",
		"git add .",
		"tmux kill-session -t foo",
		"kill -9 1234",
		"Trust this folder?",
		"Do you trust the contents of this directory?",
		"Please Sign In to continue",
		"Log in required",
		"OAuth browser flow",
		"Enter your API key",
		"Provide access token",
		"cat .env",
		"DROP TABLE users;",
		"deploy to production",
		"连接生产库",
		"confirm billing upgrade",
		"开启付费套餐",
	}
	for _, tc := range denyCases {
		blocked, reason := checkGuardrailDeny(tc)
		if !blocked || reason == "" {
			t.Fatalf("expected guardrail deny for %q, got blocked=%v reason=%q", tc, blocked, reason)
		}
	}

	// Safe Claude single-allow (read-only command, even when option 2 exists — NEVER returns "2").
	claudeSafe := "Bash(git status)\nDo you want to proceed?\n1. Yes\n2. Yes, and don't ask again for git status\n3. No"
	keys, _, ok := evaluateSafeAutoApproval("claude", claudeSafe)
	if !ok || !reflect.DeepEqual(keys, []string{"1"}) {
		t.Fatalf("expected claude safe approval ['1'], got ok=%v keys=%v", ok, keys)
	}

	// Safe Codex single-allow (NEVER returns "1", must return ["y", "Enter"]).
	codexSafe := "Run command: go test ./cmd/tongtou\nYes, proceed (y)\nNo (n)"
	keys, _, ok = evaluateSafeAutoApproval("codex", codexSafe)
	if !ok || !reflect.DeepEqual(keys, []string{"y", "Enter"}) {
		t.Fatalf("expected codex safe approval ['y','Enter'], got ok=%v keys=%v", ok, keys)
	}

	// Must reject: persistent allow without safe single-allow, compound shell ops, AGY/Grok, git commit, gofmt -w.
	rejectCases := []struct {
		cli    string
		screen string
	}{
		{"claude", "Bash(git status)\nDo you want to proceed?\n1. Yes, and don't ask again\n2. No"},
		{"claude", "Bash(git status)\nAllow always?"},
		{"claude", "Bash(git status)\n以后都允许"},
		{"claude", "Bash(git status && echo ok)\nDo you want to proceed?\n1. Yes"},
		{"claude", "Bash(git status || true)\nDo you want to proceed?\n1. Yes"},
		{"claude", "Bash(ls; pwd)\nDo you want to proceed?\n1. Yes"},
		{"claude", "Bash(git log | head)\nDo you want to proceed?\n1. Yes"},
		{"claude", "Bash(git diff > out.patch)\nDo you want to proceed?\n1. Yes"},
		{"claude", "Bash(ls $(pwd))\nDo you want to proceed?\n1. Yes"},
		{"claude", "Bash(ls `pwd`)\nDo you want to proceed?\n1. Yes"},
		{"claude", "Bash(git commit -m ok)\nDo you want to proceed?\n1. Yes"},
		{"claude", "Bash(gofmt -w main.go)\nDo you want to proceed?\n1. Yes"},
		{"agy", "Run command: git status\nYes, proceed (y)"},
		{"grok", "Bash(git status)\nDo you want to proceed?\n1. Yes"},
		{"codex", "Run command: python3 run.py\nYes, proceed (y)"},
	}
	for _, tc := range rejectCases {
		keys, reason, ok := evaluateSafeAutoApproval(tc.cli, tc.screen)
		if ok || len(keys) != 0 {
			t.Fatalf("expected reject for cli=%s screen=%q, got ok=%v keys=%v reason=%q", tc.cli, tc.screen, ok, keys, reason)
		}
	}
}

func TestAutonomousPrefWorktreeIsolation(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	dirA := filepath.Join(t.TempDir(), "proj-a")
	dirB := filepath.Join(t.TempDir(), "proj-b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	linkA := filepath.Join(t.TempDir(), "link-a")
	if err := os.Symlink(dirA, linkA); err != nil {
		t.Fatal(err)
	}

	if _, err := saveAutonomousPrefWithState(stateDir, dirA, true, "owner-ack"); err != nil {
		t.Fatalf("save pref dirA: %v", err)
	}
	prefA, foundA, err := loadAutonomousPrefWithState(stateDir, linkA)
	if err != nil || !foundA || !prefA.Enabled {
		t.Fatalf("expected symlink to dirA to resolve enabled=true, got found=%v pref=%+v err=%v", foundA, prefA, err)
	}
	prefB, foundB, err := loadAutonomousPrefWithState(stateDir, dirB)
	if err != nil || foundB || prefB.Enabled {
		t.Fatalf("expected dirB isolated with enabled=false, got found=%v pref=%+v err=%v", foundB, prefB, err)
	}
	if !resolveWatchAutonomous(stateDir, dirA, false, false) {
		t.Fatal("expected resolveWatchAutonomous true for saved dirA")
	}
	if resolveWatchAutonomous(stateDir, dirA, false, true) {
		t.Fatal("expected --no-autonomous to override saved dirA pref")
	}
	if resolveWatchAutonomous(stateDir, dirB, false, false) {
		t.Fatal("expected resolveWatchAutonomous false for unsaved dirB")
	}
}

func writeWatchTestManifest(t *testing.T, stateDir, sid, worktree, cli string) {
	t.Helper()
	plan := trioPlan{
		Session:  sid,
		Backend:  "tmux",
		Worktree: worktree,
		TmuxPath: "/usr/bin/tmux",
		Panes: []trioPanePlan{
			{Role: "deputy_b", CLI: cli, Provider: "anthropic", Command: cli + " --model sonnet"},
		},
	}
	if err := saveTrioManifestWithState(stateDir, plan, map[string]string{"deputy_b": "%2"}); err != nil {
		t.Fatalf("save manifest: %v", err)
	}
}

func TestWatchdogStateMachine(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	worktree := t.TempDir()
	sid := "tt-watch-sm-01"
	writeWatchTestManifest(t, stateDir, sid, worktree, "claude")

	curNow := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	paneInMode := "0"
	paneCmd := "claude"
	liveCLI := true
	screen := "Working...\n⠋ Thinking"
	var sentKeys [][]string
	var busEvents []string
	var auditErr error
	var auditCount int

	runner := func(name string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "display-message" {
			fmtArg := args[len(args)-1]
			if fmtArg == "#{pane_in_mode}" {
				return paneInMode, nil
			}
			return fmt.Sprintf("%%2|4242|%s|%s|deputy_b|%s|120", paneCmd, sid, worktree), nil
		}
		if len(args) > 0 && args[0] == "capture-pane" {
			return screen, nil
		}
		if len(args) > 0 && args[0] == "send-keys" {
			sentKeys = append(sentKeys, append([]string(nil), args...))
			return "", nil
		}
		return "", nil
	}
	lister := func() ([]procEntry, error) {
		if !liveCLI {
			return []procEntry{{PID: 4242, PPID: 1, Stat: "Ss+", Comm: "zsh", Args: "-zsh"}}, nil
		}
		return []procEntry{{PID: 4242, PPID: 1, Stat: "S+", Comm: "claude", Args: "claude --model sonnet"}}, nil
	}

	wd := newTrioWatchdog(stateDir, sid, 10*time.Second, 8*time.Minute, 15*time.Minute, true)
	wd.Now = func() time.Time { return curNow }
	wd.Runner = runner
	wd.Lister = lister
	wd.AuditWriter = func(ent watchAuditEntry) error {
		if auditErr != nil {
			return auditErr
		}
		auditCount++
		return nil
	}
	wd.BusEmit = func(kind, stage, toRole, summary string) error {
		busEvents = append(busEvents, summary)
		return nil
	}

	// 1. Busy -> Stall after 8m with zero progress (double-probe confirms, NEVER sends Esc).
	if _, err := wd.Tick(); err != nil {
		t.Fatal(err)
	}
	curNow = curNow.Add(9 * time.Minute)
	res, err := wd.Tick()
	if err != nil {
		t.Fatal(err)
	}
	if res.Seats[0].State != watchStateStalled {
		t.Fatalf("expected STALLED after 9m no progress, got %s", res.Seats[0].State)
	}
	if len(sentKeys) != 0 {
		t.Fatalf("watchdog must NEVER send Esc on stall, got keys=%v", sentKeys)
	}
	if len(busEvents) != 1 || !strings.Contains(busEvents[0], "STALL_ALERT") {
		t.Fatalf("expected 1 STALL_ALERT, got %v", busEvents)
	}

	// 2. AWAITING_USER freezes stall timer; audit failure blocks keys (0 keys sent!).
	screen = "Bash(git status)\nDo you want to proceed?\n1. Yes\n2. Yes, and don't ask again\n3. No"
	auditErr = errors.New("disk full")
	curNow = curNow.Add(10 * time.Minute)
	res, err = wd.Tick()
	if err != nil {
		t.Fatal(err)
	}
	if res.Seats[0].State != watchStateNeedsUser {
		t.Fatalf("expected NEEDS_USER, got %s", res.Seats[0].State)
	}
	if len(sentKeys) != 0 {
		t.Fatalf("expected 0 keys when audit write fails, got %v", sentKeys)
	}

	// 3. When audit succeeds, sends ["1"] once and deduplicates subsequent identical prompt ticks.
	auditErr = nil
	if _, err := wd.Tick(); err != nil {
		t.Fatal(err)
	}
	if len(sentKeys) != 1 || sentKeys[0][len(sentKeys[0])-1] != "1" || auditCount != 1 {
		t.Fatalf("expected 1 auto-approve key '1' with 1 audit record, got keys=%v audit=%d", sentKeys, auditCount)
	}
	if _, err := wd.Tick(); err != nil {
		t.Fatal(err)
	}
	if len(sentKeys) != 1 {
		t.Fatalf("expected deduplicated at-most-once approval, got keys=%v", sentKeys)
	}

	// 4. pane_in_mode=1 blocks keys & emits SEAT_NEEDS_USER.
	paneInMode = "1"
	screen = "Bash(git diff)\nDo you want to proceed?\n1. Yes"
	res, err = wd.Tick()
	if err != nil {
		t.Fatal(err)
	}
	if res.Seats[0].State != watchStateNeedsUser || len(sentKeys) != 1 {
		t.Fatalf("expected pane_in_mode=1 to block keys and report NEEDS_USER, got state=%s keys=%v", res.Seats[0].State, sentKeys)
	}
	paneInMode = "0"

	// 5. COMPACTING tracked separately from BUSY; alerts only after 15m with no-Esc guidance.
	screen = "⠋ Compacting context..."
	curNow = curNow.Add(1 * time.Minute)
	res, err = wd.Tick()
	if err != nil {
		t.Fatal(err)
	}
	if res.Seats[0].State != watchStateCompacting {
		t.Fatalf("expected COMPACTING, got %s", res.Seats[0].State)
	}
	curNow = curNow.Add(16 * time.Minute)
	if _, err := wd.Tick(); err != nil {
		t.Fatal(err)
	}
	lastEvt := busEvents[len(busEvents)-1]
	if !strings.Contains(lastEvt, "COMPACT_TIMEOUT_ALERT") || !strings.Contains(lastEvt, "do_not_auto_esc") {
		t.Fatalf("expected COMPACT_TIMEOUT_ALERT with no-Esc note, got %q", lastEvt)
	}
	if len(sentKeys) != 1 {
		t.Fatalf("expected 0 Esc keys during compacting timeout, got keys=%v", sentKeys)
	}

	// 6. SHELL_ONLY max-2 restart cap (deduplicated per bare-shell incident; requires observed boot between restarts).
	liveCLI = false
	paneCmd = "zsh"
	screen = "user@host % "
	beforeKeys := len(sentKeys)
	for i := 1; i <= 3; i++ {
		if _, err := wd.Tick(); err != nil {
			t.Fatal(err)
		}
		if i < 3 {
			// Simulate CLI booting back up before next crash.
			liveCLI, paneCmd, screen = true, "claude", "❯ Type a message\n"
			if _, err := wd.Tick(); err != nil {
				t.Fatal(err)
			}
			liveCLI, paneCmd, screen = false, "zsh", "user@host % "
		}
	}
	// Each restart sends 2 tmux send-keys (literal cmd + Enter) -> max 2 restarts = 4 send-keys calls.
	if got := len(sentKeys) - beforeKeys; got != 4 {
		t.Fatalf("expected exactly 2 restarts (4 send-keys calls) before stopping on 3rd exit, got %d calls", got)
	}
}

func TestDispatchIDIdempotentLedger(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	worktree := t.TempDir()
	sid := "tt-dsp-ledger-01"
	writeWatchTestManifest(t, stateDir, sid, worktree, "claude")

	var keysSent []string
	enterCount := 0
	staged := ""
	runner := func(name string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "display-message" {
			return fmt.Sprintf("%%2|4242|claude|%s|deputy_b|%s|120", sid, worktree), nil
		}
		if len(args) > 0 && args[0] == "capture-pane" {
			if staged == "" {
				return "❯ Type a message\n", nil
			}
			return "❯ " + staged + "\n", nil
		}
		if len(args) > 0 && args[0] == "send-keys" {
			keysSent = append(keysSent, strings.Join(args, " "))
			if args[len(args)-1] == "Enter" {
				enterCount++
			} else {
				staged = args[len(args)-1]
			}
			return "", nil
		}
		return "", nil
	}
	lister := func() ([]procEntry, error) {
		return []procEntry{{PID: 4242, PPID: 1, Stat: "S+", Comm: "claude", Args: "claude --model sonnet"}}, nil
	}

	// Case 1: Pre-Enter journal persistence failure -> ABORT with 0 keys sent!
	err := runTrioControlledSendWithSendDeps(stateDir, sid, "deputy_b", "check status", false, trioSendDeps{
		runner: runner,
		lister: lister,
		writeJournal: func(string, dispatchJournalRecord) error {
			return errors.New("simulated ENOSPC")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "ERR_DISPATCH_PERSIST_FAILED") {
		t.Fatalf("expected ERR_DISPATCH_PERSIST_FAILED, got %v", err)
	}
	if len(keysSent) != 0 || enterCount != 0 {
		t.Fatalf("expected 0 keys sent on pre-Enter persist failure, got keys=%v enter=%d", keysSent, enterCount)
	}

	// Case 2: Post-Enter transient bus failure -> retried with SAME dispatch_id, 0 duplicate Enter!
	var seenDispatchIDs []string
	busAttempts := 0
	err = runTrioControlledSendWithSendDeps(stateDir, sid, "deputy_b", "check status", false, trioSendDeps{
		runner: runner,
		lister: lister,
		appendBus: func(sd, s, kind, stage, from, to, dspID, body string) error {
			busAttempts++
			seenDispatchIDs = append(seenDispatchIDs, dspID)
			if busAttempts == 1 {
				return errors.New("transient lock contention")
			}
			return defaultAppendBusAuditDedup(sd, s, kind, stage, from, to, dspID, body)
		},
	})
	if err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if enterCount != 1 {
		t.Fatalf("expected exactly 1 Enter (never duplicate Enter), got %d", enterCount)
	}
	if len(seenDispatchIDs) != 2 || seenDispatchIDs[0] == "" || seenDispatchIDs[0] != seenDispatchIDs[1] {
		t.Fatalf("expected retry with identical dispatch_id, got %v", seenDispatchIDs)
	}

	// Case 3: Post-Enter persistent bus failure -> marked pending_verify, still 0 duplicate Enter!
	staged = ""
	enterCount = 0
	var journalStatuses []string
	err = runTrioControlledSendWithSendDeps(stateDir, sid, "deputy_b", "second task", false, trioSendDeps{
		runner: runner,
		lister: lister,
		writeJournal: func(sd string, rec dispatchJournalRecord) error {
			journalStatuses = append(journalStatuses, rec.Status)
			return appendDispatchJournalRecord(sd, rec)
		},
		appendBus: func(string, string, string, string, string, string, string, string) error {
			return errors.New("persistent bus error")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "ERR_SENT_AUDIT_FAILED") {
		t.Fatalf("expected ERR_SENT_AUDIT_FAILED, got %v", err)
	}
	if enterCount != 1 {
		t.Fatalf("expected exactly 1 Enter even when post-Enter bus fails, got %d", enterCount)
	}
	if !reflect.DeepEqual(journalStatuses, []string{dispatchStatusPending, dispatchStatusPendingVerify}) {
		t.Fatalf("expected journal transitions [pending, pending_verify], got %v", journalStatuses)
	}
}

func TestConcurrentPipeDrainNoDeadlockAndPromptedBrief(t *testing.T) {
	// 1. Concurrent 200KB stdout + 200KB stderr drain finishes cleanly without deadlock.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	script := `i=0; chunk="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"; ` +
		`while [ $i -lt 3200 ]; do printf "%s\n" "$chunk"; printf "%s\n" "$chunk" >&2; i=$((i+1)); done`
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)

	var stdoutBytes int64
	stderrText, readErr, waitErr := drainCommandPipesConcurrently(cmd, func(r io.Reader) error {
		n, err := io.Copy(io.Discard, r)
		stdoutBytes = n
		return err
	}, 4096)
	if readErr != nil || waitErr != nil {
		t.Fatalf("concurrent pipe drain failed: readErr=%v waitErr=%v", readErr, waitErr)
	}
	if stdoutBytes < 200*1024 {
		t.Fatalf("expected >=200KB stdout drained, got %d bytes", stdoutBytes)
	}
	if len(stderrText) != 4096 {
		t.Fatalf("expected stderr bounded to 4096 bytes while fully drained, got %d", len(stderrText))
	}

	// 2. Verify blank launch stays zero-token and prompted launch includes the public review guidance.
	plan := trioPlan{
		Session:  "tt-brief-gems",
		Worktree: t.TempDir(),
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy"},
			{Role: "deputy_a", CLI: "grok"},
			{Role: "deputy_b", CLI: "codex"},
		},
	}
	blankArgs, _ := trioLeadLaunchArgs(plan, nil, "agy", false, false, "")
	for _, a := range blankArgs {
		if a == "--prompt-interactive" {
			t.Fatalf("blank launch must stay 0-token (no --prompt-interactive), got %v", blankArgs)
		}
	}
	brief := buildTrioLeadBriefWithPrompt(plan, nil, "implement feature X")
	for _, want := range []string{"引用证据位置", "验收标准与未决问题", "三档自然发言边界", "sha256_16"} {
		if !strings.Contains(brief, want) {
			t.Fatalf("expected prompted brief to include %q", want)
		}
	}
	for _, internal := range []string{"斥候", "双账本", "/new", "/clear", "5h/周"} {
		if strings.Contains(brief, internal) {
			t.Fatalf("prompted brief includes internal policy %q", internal)
		}
	}
	// Verify JSON serialization of autonomousPrefEntry for Web/CLI parity.
	raw, err := json.Marshal(autonomousPrefEntry{Enabled: true, Worktree: "/tmp/p", UpdatedAt: time.Now().UTC()})
	if err != nil || !strings.Contains(string(raw), `"worktree"`) {
		t.Fatalf("unexpected autonomousPrefEntry JSON: %s err=%v", string(raw), err)
	}
}
