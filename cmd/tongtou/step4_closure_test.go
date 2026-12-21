package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStep4ClosureS403DynamicRevokeAndLock(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	worktree := t.TempDir()
	otherWT := t.TempDir()
	sid := "tt-s403-dyn-01"
	writeWatchTestManifest(t, stateDir, sid, worktree, "claude")

	// 1. Concurrent locked pref updates for two distinct worktrees must not clobber each other.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			if _, err := saveAutonomousPrefWithState(stateDir, worktree, true, "wt1"); err != nil {
				t.Errorf("save wt1: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			if _, err := saveAutonomousPrefWithState(stateDir, otherWT, true, "wt2"); err != nil {
				t.Errorf("save wt2: %v", err)
			}
		}
	}()
	wg.Wait()
	if p1, ok1, err1 := loadAutonomousPrefWithState(stateDir, worktree); err1 != nil || !ok1 || !p1.Enabled {
		t.Fatalf("wt1 pref lost under concurrency: p=%+v ok=%v err=%v", p1, ok1, err1)
	}
	if p2, ok2, err2 := loadAutonomousPrefWithState(stateDir, otherWT); err2 != nil || !ok2 || !p2.Enabled {
		t.Fatalf("wt2 pref lost under concurrency: p=%+v ok=%v err=%v", p2, ok2, err2)
	}

	// 2. Dynamic revoke on SAME watchdog instance: before=true -> Web POST false -> next Tick=false (0 keys).
	screen := "Bash(git status)\nDo you want to proceed?\n1. Yes\n2. Yes, and don't ask again"
	var sentKeys [][]string
	wd := newTrioWatchdog(stateDir, sid, 10*time.Second, 8*time.Minute, 15*time.Minute, false)
	wd.Runner = func(name string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "display-message" {
			if args[len(args)-1] == "#{pane_in_mode}" {
				return "0", nil
			}
			return fmt.Sprintf("%%2|4242|claude|%s|deputy_b|%s|120", sid, worktree), nil
		}
		if len(args) > 0 && args[0] == "capture-pane" {
			return screen, nil
		}
		if len(args) > 0 && args[0] == "send-keys" {
			sentKeys = append(sentKeys, append([]string(nil), args...))
		}
		return "", nil
	}
	wd.Lister = func() ([]procEntry, error) {
		return []procEntry{{PID: 4242, PPID: 1, Stat: "S+", Comm: "claude", Args: "claude --model sonnet"}}, nil
	}
	wd.BusEmit = func(string, string, string, string) error { return nil }

	res1, err := wd.Tick()
	if err != nil {
		t.Fatal(err)
	}
	if !res1.Autonomous || len(sentKeys) != 0 {
		t.Fatalf("expected autonomous=true & 0 screen-text approval keys before revoke (v0.8.0), got auto=%v keys=%v", res1.Autonomous, sentKeys)
	}

	// Revoke via real Web POST /api/autonomous handler.
	app, err := newConfiguredWebApp("zh-CN", stateDir, worktree, false)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"worktree": worktree, "enabled": false})
	rec := autonomousHTTPReq(app, http.MethodPost, "/api/autonomous", pairedFor(app), string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/autonomous revoke failed: %d %s", rec.Code, rec.Body.String())
	}

	// Change prompt to a fresh safe command; next Tick on SAME watchdog must run read-only with 0 keys!
	screen = "Bash(git diff)\nDo you want to proceed?\n1. Yes\n2. Yes, and don't ask again"
	res2, err := wd.Tick()
	if err != nil {
		t.Fatal(err)
	}
	if res2.Autonomous {
		t.Fatalf("expected dynamic revoke autonomous=false on next Tick, got true")
	}
	if len(sentKeys) != 0 {
		t.Fatalf("expected 0 keys after dynamic revoke, got keys=%v", sentKeys)
	}
}

func TestStep4ClosureS407PauseClockAndSpinnerFreeCompacting(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	worktree := t.TempDir()
	sid := "tt-s407-01"
	writeWatchTestManifest(t, stateDir, sid, worktree, "claude")

	curNow := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	screen := "Working on task...\n⠋ Thinking"
	var sentKeys [][]string
	var busEvents []string

	wd := newTrioWatchdog(stateDir, sid, 10*time.Second, 8*time.Minute, 15*time.Minute, false)
	wd.Now = func() time.Time { return curNow }
	wd.Runner = func(name string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "display-message" {
			if args[len(args)-1] == "#{pane_in_mode}" {
				return "0", nil
			}
			return fmt.Sprintf("%%2|4242|claude|%s|deputy_b|%s|120", sid, worktree), nil
		}
		if len(args) > 0 && args[0] == "capture-pane" {
			return screen, nil
		}
		if len(args) > 0 && args[0] == "send-keys" {
			sentKeys = append(sentKeys, append([]string(nil), args...))
		}
		return "", nil
	}
	wd.Lister = func() ([]procEntry, error) {
		return []procEntry{{PID: 4242, PPID: 1, Stat: "S+", Comm: "claude", Args: "claude --model sonnet"}}, nil
	}
	wd.BusEmit = func(kind, stage, toRole, summary string) error {
		busEvents = append(busEvents, summary)
		return nil
	}

	// 1. 1s BUSY -> 10m AWAITING_USER -> resume BUSY (identical hash): must NOT stall!
	if _, err := wd.Tick(); err != nil {
		t.Fatal(err)
	}
	curNow = curNow.Add(1 * time.Second)
	screen = "Bash(rm -rf /tmp/x)\nDo you want to proceed?\n1. Yes\n3. No"
	if res, err := wd.Tick(); err != nil || res.Seats[0].State != watchStateNeedsUser {
		t.Fatalf("expected NEEDS_USER, got res=%+v err=%v", res, err)
	}
	curNow = curNow.Add(10 * time.Minute)
	screen = "Working on task...\n⠋ Thinking"
	res, err := wd.Tick()
	if err != nil {
		t.Fatal(err)
	}
	if res.Seats[0].State == watchStateStalled {
		t.Fatalf("stall clock must pause during AWAITING_USER (1s busy + 10m wait != stalled), got %s", res.Seats[0].State)
	}

	// 2. Spinner-free "Compacting context..." enters COMPACTING, alerts ONCE at 15m, sends 0 Esc.
	screen = "Compacting context..."
	if res, err = wd.Tick(); err != nil || res.Seats[0].State != watchStateCompacting {
		t.Fatalf("expected spinner-free Compacting context -> COMPACTING, got res=%+v err=%v", res, err)
	}
	curNow = curNow.Add(15 * time.Minute)
	if _, err := wd.Tick(); err != nil {
		t.Fatal(err)
	}
	if _, err := wd.Tick(); err != nil {
		t.Fatal(err)
	}
	compactAlerts := 0
	for _, ev := range busEvents {
		if strings.Contains(ev, "COMPACT_TIMEOUT_ALERT") {
			compactAlerts++
		}
	}
	if compactAlerts != 1 {
		t.Fatalf("expected exactly 1 COMPACT_TIMEOUT_ALERT, got %d (%v)", compactAlerts, busEvents)
	}
	if len(sentKeys) != 0 {
		t.Fatalf("expected 0 Esc keys during compacting, got %v", sentKeys)
	}
}

func TestStep4ClosureS402AndS401FailClosedAndPersistentDedup(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	worktree := t.TempDir()
	sid := "tt-s402-01"
	writeWatchTestManifest(t, stateDir, sid, worktree, "claude")

	probedWT := ""
	paneCmd := "claude"
	liveCLI := true
	fgPID := 4242
	screen := "Bash(git status)\nDo you want to proceed?\n1. Yes\n2. Yes, and don't ask again"
	var sentKeys [][]string
	var busEvents []string

	makeWD := func() *trioWatchdog {
		wd := newTrioWatchdog(stateDir, sid, 10*time.Second, 8*time.Minute, 15*time.Minute, true)
		wd.Runner = func(name string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "display-message" {
				if args[len(args)-1] == "#{pane_in_mode}" {
					return "0", nil
				}
				return fmt.Sprintf("%%2|4242|%s|%s|deputy_b|%s|120", paneCmd, sid, probedWT), nil
			}
			if len(args) > 0 && args[0] == "capture-pane" {
				return screen, nil
			}
			if len(args) > 0 && args[0] == "send-keys" {
				sentKeys = append(sentKeys, append([]string(nil), args...))
			}
			return "", nil
		}
		wd.Lister = func() ([]procEntry, error) {
			if !liveCLI {
				return []procEntry{{PID: 4242, PPID: 1, Stat: "Ss+", Comm: "zsh", Args: "-zsh"}}, nil
			}
			return []procEntry{{PID: 4242, PPID: 1, Stat: "Ss", Comm: "zsh", Args: "-zsh"}, {PID: fgPID, PPID: 4242, Stat: "S+", Comm: "claude", Args: "claude --model sonnet"}}, nil
		}
		wd.BusEmit = func(kind, stage, toRole, summary string) error {
			busEvents = append(busEvents, summary)
			return nil
		}
		return wd
	}

	// 1. Empty probed worktree -> WATERMARK_MISMATCH fail-closed (0 keys).
	wd1 := makeWD()
	res, err := wd1.Tick()
	if err != nil {
		t.Fatal(err)
	}
	if res.Seats[0].Probe != seatStatusWatermarkMismatch || len(sentKeys) != 0 {
		t.Fatalf("empty probed worktree must fail-closed, got probe=%s keys=%v", res.Seats[0].Probe, sentKeys)
	}

	// 2. S4-01 + v0.8.0: Screen-text approvals send 0 keys and dedup blocked-audit across watchdog restart + PID change.
	probedWT = worktree
	if _, err := wd1.Tick(); err != nil {
		t.Fatal(err)
	}
	if len(sentKeys) != 0 {
		t.Fatalf("expected 0 screen-text approval keys in wd1 (v0.8.0), got %v", sentKeys)
	}
	auditRaw, err := os.ReadFile(filepath.Join(stateDir, "watch-audit.jsonl"))
	if err != nil || !strings.Contains(string(auditRaw), fmt.Sprintf("%s|%%2|%d|", sid, fgPID)) || !strings.Contains(string(auditRaw), `"screen_text_approval_blocked"`) {
		t.Fatalf("expected PID-bound screen_text_approval_blocked audit in watch-audit.jsonl, err=%v raw=%s", err, string(auditRaw))
	}
	auditLinesBefore := len(strings.Split(strings.TrimSpace(string(auditRaw)), "\n"))
	wdRestartSamePID := makeWD()
	if _, err := wdRestartSamePID.Tick(); err != nil {
		t.Fatal(err)
	}
	auditRawSame, _ := os.ReadFile(filepath.Join(stateDir, "watch-audit.jsonl"))
	if len(sentKeys) != 0 || len(strings.Split(strings.TrimSpace(string(auditRawSame)), "\n")) != auditLinesBefore {
		t.Fatalf("expected 0 keys and 0 duplicate blocked-audits on watchdog restart with same PID, got keys=%v", sentKeys)
	}
	fgPID = 5353
	wd2 := makeWD()
	if _, err := wd2.Tick(); err != nil {
		t.Fatal(err)
	}
	if _, err := wd2.Tick(); err != nil {
		t.Fatal(err)
	}
	auditRaw2, _ := os.ReadFile(filepath.Join(stateDir, "watch-audit.jsonl"))
	auditLinesAfter := len(strings.Split(strings.TrimSpace(string(auditRaw2)), "\n"))
	if len(sentKeys) != 0 || auditLinesAfter != auditLinesBefore+1 {
		t.Fatalf("expected 0 keys and 1 new PID-bound blocked-audit for new PID %d, got keys=%v lines=%d->%d", fgPID, sentKeys, auditLinesBefore, auditLinesAfter)
	}

	// 3. S4-02: Corrupt restart counter file -> fail-closed (0 keys + alert).
	liveCLI, paneCmd, screen = false, "zsh", "user@host % "
	cntPath, err := watchRestartCountsPath(stateDir, sid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cntPath, []byte("{corrupt-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeKeys := len(sentKeys)
	if _, err := wd2.Tick(); err != nil {
		t.Fatal(err)
	}
	if len(sentKeys) != beforeKeys {
		t.Fatalf("corrupt restart counter must fail-closed with 0 keys, got %v", sentKeys[beforeKeys:])
	}

	// 4. S4-02: Consecutive unchanged bare-shell polls consume AT MOST ONE restart.
	_ = os.Remove(cntPath)
	for i := 0; i < 3; i++ {
		if _, err := wd2.Tick(); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(sentKeys) - beforeKeys; got != 2 {
		t.Fatalf("consecutive unchanged bare-shell polls must consume at most 1 restart (2 keys), got %d keys", got)
	}
}

func TestStep4ClosureS404CrossProcessPendingRecovery(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	sid := "tt-s404-rec-01"
	busPath, err := resolveBusFile(stateDir, sid)
	if err != nil {
		t.Fatal(err)
	}
	// Seed bus with dsp-already-on-bus, leaving dsp-unproven absent.
	env, ok := mintBusEnvelope(sid, "brief", "lead", "deputy_b", "brief", "[dsp-already-on-bus] hello")
	if !ok {
		t.Fatal("mint envelope failed")
	}
	if _, err := appendBusEnvelope(busPath, env); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"dsp-already-on-bus", "dsp-unproven"} {
		if err := appendDispatchJournalRecord(stateDir, dispatchJournalRecord{
			DispatchID: id, Session: sid, Role: "deputy_b", Target: "%2", Summary: "msg", Status: dispatchStatusPending,
		}); err != nil {
			t.Fatal(err)
		}
	}

	busAppendCalls := 0
	n, err := recoverPendingDispatches(stateDir, sid, func(string, string, string, string, string, string, string, string) error {
		busAppendCalls++
		return nil
	})
	if err != nil || n != 2 {
		t.Fatalf("recoverPendingDispatches expected n=2 nil, got n=%d err=%v", n, err)
	}
	if busAppendCalls != 0 {
		t.Fatalf("recovery must make 0 duplicate bus appends, got %d", busAppendCalls)
	}
	jPath, _ := dispatchJournalPath(stateDir, sid)
	raw, _ := os.ReadFile(jPath)
	latest := map[string]string{}
	for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var rec dispatchJournalRecord
		if json.Unmarshal([]byte(ln), &rec) == nil {
			latest[rec.DispatchID] = rec.Status
		}
	}
	if latest["dsp-already-on-bus"] != dispatchStatusSent {
		t.Fatalf("expected dsp-already-on-bus -> sent, got %q", latest["dsp-already-on-bus"])
	}
	if latest["dsp-unproven"] != dispatchStatusPendingVerify {
		t.Fatalf("expected dsp-unproven -> pending_verify, got %q", latest["dsp-unproven"])
	}
}

func TestActivityIdleContextRenewsOnOutputAndKillsHungProcess(t *testing.T) {
	// 1. Active streaming subprocess outlives idleDur (200ms) while emitting every 60ms (~420ms total).
	runCtx, touch, timedOut, cleanup := newActivityIdleContext(context.Background(), 200*time.Millisecond)
	defer cleanup()
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", "for i in 1 2 3 4 5 6 7; do echo tick$i; sleep 0.06; done")
	var got string
	_, readErr, waitErr := drainCommandPipesConcurrentlyWithTouch(cmd, touch, func(r io.Reader) error {
		b, err := io.ReadAll(r)
		got = string(b)
		return err
	}, 1024)
	if readErr != nil || waitErr != nil || timedOut() {
		t.Fatalf("active process should survive past idleDur: readErr=%v waitErr=%v timedOut=%v", readErr, waitErr, timedOut())
	}
	if !strings.Contains(got, "tick7") {
		t.Fatalf("expected full streamed output including tick7, got %q", got)
	}

	// 2. Truly silent/hung subprocess is killed promptly once idleDur elapses with zero bytes.
	hungCtx, touchHung, hungTimedOut, cleanupHung := newActivityIdleContext(context.Background(), 150*time.Millisecond)
	defer cleanupHung()
	start := time.Now()
	hungCmd := exec.CommandContext(hungCtx, "/bin/sh", "-c", "sleep 5")
	configureSubprocessGroup(hungCmd)
	_, _, hungWaitErr := drainCommandPipesConcurrentlyWithTouch(hungCmd, touchHung, func(r io.Reader) error {
		_, err := io.ReadAll(r)
		return err
	}, 1024)
	elapsed := time.Since(start)
	if hungWaitErr == nil || !hungTimedOut() {
		t.Fatalf("hung process should be killed on idle timeout: waitErr=%v timedOut=%v", hungWaitErr, hungTimedOut())
	}
	if elapsed > 2*time.Second {
		t.Fatalf("hung process took too long to cancel: %v", elapsed)
	}
}
