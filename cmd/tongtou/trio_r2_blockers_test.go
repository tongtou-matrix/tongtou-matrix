package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestR2TrioZeroTokenBlankLaunchAndPromptInjection(t *testing.T) {
	plan := trioPlan{
		Session: "tt-r2-zero-01", Worktree: "/tmp/demo",
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy"},
			{Role: "deputy_a", CLI: "grok"},
			{Role: "deputy_b", CLI: "codex"},
		},
	}
	subMap := map[string]string{"deputy_a": "tt-r2-zero-01-a", "deputy_b": "tt-r2-zero-01-b"}

	// Grok #1: blank launch (no initial prompt, not --continue) must NOT inject any prompt arg!
	for _, cli := range []string{"agy", "grok", "codex", "claude"} {
		base, _ := trioSeatDefaultArgs(cli)
		got, pre := trioLeadLaunchArgs(plan, subMap, cli, false, false, "")
		if pre || !slices.Equal(got, base) {
			t.Fatalf("%s blank launch injected unexpected prompt args: got=%v base=%v pre=%v", cli, got, base, pre)
		}
		if slices.Contains(got, "--prompt-interactive") {
			t.Fatalf("%s blank launch must never include --prompt-interactive: %v", cli, got)
		}
	}

	// Non-empty initial prompt injects concise brief + task.
	agyTask, _ := trioLeadLaunchArgs(plan, subMap, "agy", false, false, "修复并发锁")
	if !slices.Contains(agyTask, "--prompt-interactive") {
		t.Fatalf("agy with initial prompt must pass --prompt-interactive: %v", agyTask)
	}
	promptArg := agyTask[len(agyTask)-1]
	if !strings.Contains(promptArg, "修复并发锁") || !strings.Contains(promptArg, "与 `--message` 互斥") {
		t.Fatalf("unexpected injected brief+task: %q", promptArg)
	}
	if strings.Contains(promptArg, "重置加 `--reset-idle`") {
		t.Fatalf("brief must not suggest combining --message with --reset-idle: %q", promptArg)
	}
}

func TestR2TrioProbeB01PanicUnknownDraftAndProse(t *testing.T) {
	// 1. Empty argToks on runtime wrapper must NEVER panic.
	if processMatchesCLI("node", "", "codex") {
		t.Fatal("empty args node wrapper must not match codex")
	}
	if processMatchesCLI("python3", "   ", "agy") {
		t.Fatal("whitespace args python3 wrapper must not match agy")
	}

	// 2. capture-pane error -> UNKNOWN (never READY_IDLE).
	errRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%7|777|grok|tt-b01|deputy_a", nil
		}
		return "", errors.New("tmux capture error")
	}
	grok777 := mockFGProcList(procEntry{PID: 777, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"})
	if p := probeTmuxSeatWithDeps("/usr/bin/tmux", "%7", "tt-b01", "deputy_a", "grok", errRunner, grok777); p.Status != seatStatusUnknown {
		t.Fatalf("capture-pane error must return UNKNOWN, got %+v", p)
	}

	// 3. Blank / whitespace-only screen -> UNKNOWN (never READY_IDLE).
	blankRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%7|777|grok|tt-b01|deputy_a", nil
		}
		return "   \n\t\n  ", nil
	}
	if p := probeTmuxSeatWithDeps("/usr/bin/tmux", "%7", "tt-b01", "deputy_a", "grok", blankRunner, grok777); p.Status != seatStatusUnknown {
		t.Fatalf("blank screen must return UNKNOWN, got %+v", p)
	}

	// 4. Uncommitted draft detection vs placeholder/empty prompt.
	for _, draftScreen := range []string{
		"Grok 4.7 (medium)\n> please refactor auth.go",
		"Codex ready\n› half typed user command\nctx 12k · gpt-6.3-astra",
		"Claude\n❯ check race condition",
	} {
		if st, _ := classifyPaneScreen(draftScreen); st != seatStatusHasDraft {
			t.Fatalf("expected HAS_DRAFT for %q, got %s", draftScreen, st)
		}
	}
	for _, idleScreen := range []string{
		"Grok 4.7 (medium)\n> ",
		"Codex ready\n› Ask anything...\nctx 1k",
		"We audited the package allowlist and finished running all unit tests.\n> ",
		"Allowlist verified; service is running cleanly.\nDone.\n> ",
	} {
		if st, det := classifyPaneScreen(idleScreen); st != seatStatusReadyIdle {
			t.Fatalf("expected READY_IDLE for %q, got %s (%s)", idleScreen, st, det)
		}
	}

	// 5. Controlled send refuses BUSY, UNKNOWN, HAS_DRAFT for BOTH --message and --reset-idle!
	sdir := testStateDir(t)
	sid := "tongtou-b01-send"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{{Role: "deputy_a", CLI: "grok", TmuxSession: sid + "-a"}},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)

	grok909 := mockFGProcList(procEntry{PID: 909, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"})
	for _, tc := range []struct {
		name    string
		screen  string
		wantErr string
	}{
		{"busy", "Working (3s • esc to interrupt)", "ERR_SEAT_BUSY"},
		{"unknown", "   \n ", "ERR_SEAT_UNKNOWN"},
		{"has_draft", "Grok 4.7\n> user typing half prompt", "ERR_SEAT_HAS_DRAFT"},
	} {
		for _, resetIdle := range []bool{false, true} {
			keystrokes := 0
			r := func(_ string, args ...string) (string, error) {
				if args[0] == "display-message" {
					return "%9|909|grok|" + sid + "|deputy_a|" + sdir, nil
				}
				if args[0] == "capture-pane" {
					return tc.screen, nil
				}
				keystrokes++
				return "", nil
			}
			msg := "audit task"
			if resetIdle {
				msg = ""
			}
			err := runTrioControlledSendWithDeps(sdir, sid, "deputy_a", msg, resetIdle, r, grok909)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%s reset=%v: expected %s, got %v", tc.name, resetIdle, tc.wantErr, err)
			}
			if keystrokes != 0 {
				t.Fatalf("%s reset=%v: must send 0 keystrokes, got %d", tc.name, resetIdle, keystrokes)
			}
		}
	}
}

func TestR2TrioHonestVerifyAndBannerB02(t *testing.T) {
	// Direct non-tmux lead must be labeled DIRECT_UNVERIFIED (not fake READY_IDLE).
	m := trioSessionManifest{
		Session: "tt-b02-01", Backend: "iterm2", Worktree: t.TempDir(), TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "sh"}, // "sh" is in PATH, no TmuxSession -> DIRECT_UNVERIFIED
			{Role: "deputy_a", CLI: "grok", TmuxSession: "tt-b02-01-a"},
			{Role: "deputy_b", CLI: "codex", TmuxSession: "tt-b02-01-b"},
		},
	}
	runner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			if strings.Contains(args[3], "-a") {
				return "%1|11|grok|tt-b02-01|deputy_a", nil
			}
			return "%2|22|codex|tt-b02-01|deputy_b", nil
		}
		if args[0] == "capture-pane" {
			if args[len(args)-1] == "%1" {
				return "Do you trust the contents of this directory? [y/N]", nil
			}
			return "Codex ready\n> ", nil
		}
		return "", nil
	}
	checks, allOK := verifyTrioManifestSeats(m, runner, mockFGProcList(
		procEntry{PID: 11, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"},
		procEntry{PID: 22, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex"},
	))
	if allOK {
		t.Fatalf("expected allOK=false when deputy_a is AWAITING_USER, checks=%+v", checks)
	}
	if checks[0].Status != seatStatusDirectUnverified {
		t.Fatalf("direct lead must be DIRECT_UNVERIFIED, got %+v", checks[0])
	}
	if checks[1].Status != seatStatusAwaitingUser || checks[2].Status != seatStatusReadyIdle {
		t.Fatalf("unexpected deputy check statuses: %+v", checks)
	}

	plan := trioPlan{
		Session: "tt-b02-01",
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy"},
			{Role: "deputy_a", CLI: "grok"},
			{Role: "deputy_b", CLI: "codex"},
		},
	}
	banner := formatTrioStartupBanner(plan, checks, errors.New("deputy_a awaits confirmation"))
	if strings.Contains(banner, "三席已就绪") {
		t.Fatalf("must NEVER print 三席已就绪 when deputy is AWAITING_USER or launchErr != nil: %q", banner)
	}
	if !strings.Contains(banner, "待确认") || !strings.Contains(banner, "启动失败") {
		t.Fatalf("banner must surface exact per-seat status + launch error: %q", banner)
	}

	// Direct unverified lead + 2 ready deputies must NEVER announce 三席已就绪!
	directChecks := []trioSeatCheck{
		{Role: "lead", CLI: "agy", Status: seatStatusDirectUnverified},
		{Role: "deputy_a", CLI: "grok", Status: seatStatusReadyIdle},
		{Role: "deputy_b", CLI: "codex", Status: seatStatusBusy},
	}
	directBanner := formatTrioStartupBanner(plan, directChecks, nil)
	if strings.Contains(directBanner, "三席已就绪") {
		t.Fatalf("DIRECT_UNVERIFIED lead must NEVER announce 三席已就绪, got %q", directBanner)
	}
	if !strings.Contains(directBanner, "右两席（Grok Build / Codex）已实机就绪，正在启动左席主写席") {
		t.Fatalf("expected honest deputy-ready + launching-lead banner, got %q", directBanner)
	}
	// Only when ALL 3 seats are genuinely verified (READY_IDLE/BUSY) may 三席已就绪 appear.
	allLiveChecks := []trioSeatCheck{
		{Role: "lead", CLI: "agy", Status: seatStatusReadyIdle},
		{Role: "deputy_a", CLI: "grok", Status: seatStatusReadyIdle},
		{Role: "deputy_b", CLI: "codex", Status: seatStatusBusy},
	}
	if okBanner := formatTrioStartupBanner(plan, allLiveChecks, nil); !strings.Contains(okBanner, "三席已就绪") {
		t.Fatalf("expected 三席已就绪 when all 3 seats verified live, got %q", okBanner)
	}
}

func TestR2TrioPinningPreEnterAbortAndPostAuditB03(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-b03-01"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{
			{Role: "deputy_a", CLI: "grok", TmuxSession: sid + "-a"},
			{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"},
		},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)

	// 1. Pre-Enter state change to AWAITING_USER must abort WITHOUT Enter and WITHOUT bus write!
	capCount := 0
	sentEnter := false
	abortRunner := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "display-message":
			return "%42|420|grok|" + sid + "|deputy_a|" + sdir, nil
		case "capture-pane":
			capCount++
			if capCount == 1 {
				return "Grok 4.7\n> ", nil
			}
			return "Trust this folder? [y/N]", nil
		case "send-keys":
			if slices.Contains(args, "Enter") {
				sentEnter = true
			}
			// Must target pinned pane %42, NOT session name!
			if !slices.Contains(args, "%42") {
				t.Fatalf("send-keys did not target pinned pane %%42: %v", args)
			}
		}
		return "", nil
	}
	err := runTrioControlledSendWithDeps(sdir, sid, "deputy_a", "check diff", false, abortRunner, mockFGProcList(procEntry{PID: 420, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"}))
	if err == nil || !strings.Contains(err.Error(), "ERR_PRE_ENTER_ABORT") {
		t.Fatalf("expected ERR_PRE_ENTER_ABORT, got %v", err)
	}
	if sentEnter {
		t.Fatal("must NEVER send Enter after pre-Enter state changed to AWAITING_USER")
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, err := readBusLedger(busPath, "", 0); err != nil || len(recs) != 0 {
		t.Fatalf("aborted dispatch must leave 0 bus records, got %d", len(recs))
	}

	// 2. --reset-idle success writes valid protocol kind="handoff", stage="reset" AFTER delivery.
	resetCaps := 0
	resetRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%55|550|codex|" + sid + "|deputy_b|" + sdir, nil
		}
		if args[0] == "capture-pane" {
			resetCaps++
			if resetCaps == 1 {
				return "Codex ready\n> ", nil
			}
			return "Codex ready\n> /new", nil
		}
		return "", nil
	}
	if err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", "", true, resetRunner, mockFGProcList(procEntry{PID: 550, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex"})); err != nil {
		t.Fatalf("reset-idle failed: %v", err)
	}
	recs, _, rerr := readBusRecords(busPath, "deputy_b", 0)
	if rerr != nil || len(recs) != 1 || recs[0].Envelope.Kind != "handoff" || recs[0].Envelope.StageID != "reset" {
		t.Fatalf("expected valid handoff/reset bus record after reset-idle, got err=%v recs=%+v", rerr, recs)
	}
}

func TestR2TrioUpfrontFlagConflictsB04(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-b04-01"
	t.Setenv("TONGTOU_BUS_SESSION", sid)

	// 1. --send + --dry-run must fail upfront with zero bus writes.
	code, _, diag := captureRun(t, "trio", "--send", "--dry-run", "--state-dir", sdir, "--session", sid, "--to", "deputy_a", "--message", "hi")
	if code == 0 || !strings.Contains(diag, "--dry-run cannot be combined with --send") {
		t.Fatalf("expected --send + --dry-run rejection, code=%d diag=%q", code, diag)
	}

	// 2. --message + --reset-idle mutually exclusive (via CLI and direct function).
	code2, _, diag2 := captureRun(t, "trio", "--send", "--state-dir", sdir, "--session", sid, "--to", "deputy_a", "--message", "hi", "--reset-idle")
	if code2 == 0 || !strings.Contains(diag2, "mutually exclusive") {
		t.Fatalf("expected mutually exclusive error via CLI, code=%d diag=%q", code2, diag2)
	}
	calls := 0
	noopRunner := func(_ string, _ ...string) (string, error) { calls++; return "", nil }
	if err := runTrioControlledSendWithOpts(sdir, sid, "deputy_a", "hi", true, noopRunner); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("expected mutually exclusive error directly, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("conflicting flags must trigger 0 tmux calls, got %d", calls)
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, err := readBusLedger(busPath, "", 0); err != nil || len(recs) != 0 {
		t.Fatalf("conflicting flags / dry-run must write 0 bus records, got %d", len(recs))
	}
}

func TestR2TrioSendFlockConcurrencyB05(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-b05-lock"
	unlock1, err := acquireTrioSendLockWithTimeout(sdir, sid, "deputy_a", 500*time.Millisecond)
	if err != nil {
		t.Fatalf("first lock acquire failed: %v", err)
	}
	lockPath := filepath.Join(sdir, "trio", "send-"+sid+"-deputy_a.lock")
	stBefore, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("lock file missing while held: %v", err)
	}

	// Second contender must time out while first holds kernel flock.
	if _, err := acquireTrioSendLockWithTimeout(sdir, sid, "deputy_a", 120*time.Millisecond); err == nil || !strings.Contains(err.Error(), "ERR_SEND_LOCK_TIMEOUT") {
		t.Fatalf("expected ERR_SEND_LOCK_TIMEOUT while locked, got %v", err)
	}

	unlock1()
	// Lock file must NEVER be unlinked on release; same stable path remains for next acquirer.
	stAfter, err := os.Stat(lockPath)
	if err != nil || !os.SameFile(stBefore, stAfter) {
		t.Fatalf("lock file must stay stable (never unlinked): err=%v", err)
	}
	unlock2, err := acquireTrioSendLockWithTimeout(sdir, sid, "deputy_a", 500*time.Millisecond)
	if err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
	unlock2()
}

func TestR2TrioITermSessionProtectionB09(t *testing.T) {
	killed := false
	shellRunner := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "has-session":
			return "", nil
		case "display-message":
			return "%1|999|zsh|tt-b09|deputy_a", nil
		case "capture-pane":
			return "user@mac %", nil
		case "kill-session":
			killed = true
		}
		return "", nil
	}
	pane := trioPanePlan{Role: "deputy_a", CLI: "grok"}
	_, created, err := prepareITermTmuxSeat("/usr/bin/tmux", "tt-b09", "tt-b09-a", t.TempDir(), pane, true, true, shellRunner, nil)
	if err == nil || !strings.Contains(err.Error(), "ERR_SESSION_CONFLICT") {
		t.Fatalf("expected ERR_SESSION_CONFLICT preserving existing session, got created=%v err=%v", created, err)
	}
	if created || killed {
		t.Fatalf("must NEVER kill or mark pre-existing session as newly created: created=%v killed=%v", created, killed)
	}

	// Live verified session with matching worktree watermark under contMode=true is safely reused.
	wtLive := t.TempDir()
	liveRunner := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "has-session":
			return "", nil
		case "display-message":
			return "%1|999|grok|tt-b09|deputy_a|" + wtLive, nil
		case "capture-pane":
			return "Grok 4.7\n> ", nil
		case "kill-session":
			killed = true
		}
		return "", nil
	}
	attachCmd, createdLive, errLive := prepareITermTmuxSeat("/usr/bin/tmux", "tt-b09", "tt-b09-a", wtLive, pane, true, true, liveRunner, mockFGProcList(procEntry{PID: 999, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"}))
	if errLive != nil || createdLive || killed || !strings.Contains(attachCmd, "attach-session -t =tt-b09-a") {
		t.Fatalf("expected safe live reuse, got cmd=%q created=%v killed=%v err=%v", attachCmd, createdLive, killed, errLive)
	}
}

func TestR2TrioGhosttyContinueWorktreeAndDegradedB10(t *testing.T) {
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux binary not installed")
	}
	t.Setenv("TMUX", "")
	tmuxTmp, err := os.MkdirTemp("/tmp", "tt-b10-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", tmuxTmp)
	t.Cleanup(func() {
		_ = exec.Command(tmuxBin, "kill-server").Run()
		_ = os.RemoveAll(tmuxTmp)
	})

	sdir := testStateDir(t)
	wtA := t.TempDir()
	wtB := t.TempDir()
	sid := "tongtou-b10-01"

	// 1. Cross-worktree explicit --session attach must be rejected!
	prevPlan := trioPlan{
		Session: sid, Backend: "tmux", Worktree: wtA, TmuxInstalled: true, TmuxPath: tmuxBin,
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "claude", Provider: "anthropic"},
			{Role: "deputy_a", CLI: "gemini", Provider: "google"},
			{Role: "deputy_b", CLI: "qwen", Provider: "qwen"},
		},
	}
	if err := saveTrioManifestWithState(sdir, prevPlan, map[string]string{"lead": "%0", "deputy_a": "%1", "deputy_b": "%2"}); err != nil {
		t.Fatal(err)
	}
	crossPlan, err := buildTrioPlan("tmux", sid, wtB, "agy", "grok", "codex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyContinueToPlanWithOpts(sdir, &crossPlan, trioContinueOpts{ExplicitSession: true}); err == nil || !strings.Contains(err.Error(), "ERR_WORKTREE_MISMATCH") {
		t.Fatalf("expected ERR_WORKTREE_MISMATCH for cross-directory -c, got %v", err)
	}

	// 2. 3 panes running bare `cat` (NOT real expected CLIs) must be rejected as ERR_SESSION_DEGRADED!
	p0Raw, err := exec.Command(tmuxBin, "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", sid, "-c", wtA, "cat").CombinedOutput()
	if err != nil {
		t.Fatalf("new-session: %v (%s)", err, p0Raw)
	}
	p0 := strings.TrimSpace(string(p0Raw))
	p1Raw, _ := exec.Command(tmuxBin, "split-window", "-h", "-P", "-F", "#{pane_id}", "-t", p0, "-c", wtA, "cat").CombinedOutput()
	p1 := strings.TrimSpace(string(p1Raw))
	p2Raw, _ := exec.Command(tmuxBin, "split-window", "-v", "-P", "-F", "#{pane_id}", "-t", p1, "-c", wtA, "cat").CombinedOutput()
	p2 := strings.TrimSpace(string(p2Raw))
	configureTmuxTrioLayout(tmuxBin, prevPlan, [3]string{p0, p1, p2})
	_ = saveTrioManifestWithState(sdir, prevPlan, map[string]string{"lead": p0, "deputy_a": p1, "deputy_b": p2})

	samePlan, err := buildTrioPlan("tmux", sid, wtA, "agy", "grok", "codex")
	if err != nil {
		t.Fatal(err)
	}
	if reused, err := applyContinueToPlanWithOpts(sdir, &samePlan, trioContinueOpts{ExplicitSession: true}); err == nil || reused || !strings.Contains(err.Error(), "ERR_SESSION_DEGRADED") {
		t.Fatalf("bare cat panes must NOT pass as live CLIs; expected ERR_SESSION_DEGRADED, got reused=%v err=%v", reused, err)
	}

	// 3. Partial 2-pane session reports ERR_SESSION_DEGRADED (never collides with new-session).
	_ = exec.Command(tmuxBin, "kill-pane", "-t", p2).Run()
	if reused, err := applyContinueToPlanWithOpts(sdir, &samePlan, trioContinueOpts{ExplicitSession: true}); err == nil || reused || !strings.Contains(err.Error(), "ERR_SESSION_DEGRADED") || !strings.Contains(err.Error(), "found 2") {
		t.Fatalf("partial 2-pane session must report ERR_SESSION_DEGRADED (found 2), got reused=%v err=%v", reused, err)
	}
}
