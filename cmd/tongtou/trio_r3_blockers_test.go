package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestR3TrioProbePositivePromptAndForegroundB01(t *testing.T) {
	// 1. No recognized prompt line or loading cue below empty prompt -> UNKNOWN (NEVER READY_IDLE).
	for _, screen := range []string{
		"Loading…",
		"> \nLoading…",
		"> \nWorking",
		"Initializing workspace...\nConnecting to API",
		"Output line 1\nOutput line 2\nDone.",
		"> \nline 1\nline 2\nline 3\nline 4\nstill streaming output",
	} {
		if st, _ := classifyPaneScreen(screen); st != seatStatusUnknown {
			t.Fatalf("expected UNKNOWN for promptless/loading screen %q, got %s", screen, st)
		}
	}

	// 2. Placeholder-like input, unrecognized line below empty prompt, and >5-line draft -> HAS_DRAFT.
	multilineDraft := "Grok 4.7 (medium)\n> line 1 of long draft\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nctx 4k"
	for _, screen := range []string{
		"Codex\n› Ask Codex to check X",
		"Codex\n› Type a message to verify auth",
		"Grok\n> Ask anything about race in bus.go",
		"Codex\n› \n用户尚未提交的第二行",
		multilineDraft,
	} {
		if st, _ := classifyPaneScreen(screen); st != seatStatusHasDraft {
			t.Fatalf("expected HAS_DRAFT for %q, got %s", screen, st)
		}
	}

	// 3. Exact known TUI placeholders + recognized status chrome -> READY_IDLE.
	for _, screen := range []string{
		"Codex\n› Ask Codex to do anything\nctx 1k",
		"Codex\n› Ask Codex to do anything\n───\n  gpt-6.3-astra high · ? for shortcuts",
		"Grok\n> Type a message...",
		"Claude\n❯ Message...",
		"AGY\n> Send a message...",
	} {
		if st, det := classifyPaneScreen(screen); st != seatStatusReadyIdle {
			t.Fatalf("expected READY_IDLE for exact placeholder %q, got %s (%s)", screen, st, det)
		}
	}

	// 4. Backgrounded / stopped CLI rejected even when pane_current_command matches CLI name.
	bgRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%8|800|zsh|tt-b01-fg|deputy_a", nil
		}
		return "Grok 4.7\n> ", nil
	}
	bgProcs := func() ([]procEntry, error) {
		return []procEntry{
			{PID: 800, PPID: 1, Stat: "Ss+", Comm: "zsh", Args: "-zsh"},
			{PID: 801, PPID: 800, Stat: "S", Comm: "grok", Args: "grok -m grok-4.7"},
		}, nil
	}
	if p := probeTmuxSeatWithDeps("/usr/bin/tmux", "%8", "tt-b01-fg", "deputy_a", "grok", bgRunner, bgProcs); p.Status != seatStatusShellOnly {
		t.Fatalf("backgrounded CLI under zsh must be SHELL_ONLY, got %+v", p)
	}
	stoppedDirectRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%8|801|grok|tt-b01-fg|deputy_a", nil
		}
		return "Grok 4.7\n> ", nil
	}
	stoppedDirectProcs := func() ([]procEntry, error) {
		return []procEntry{{PID: 801, PPID: 800, Stat: "T", Comm: "grok", Args: "grok -m grok-4.7"}}, nil
	}
	if p := probeTmuxSeatWithDeps("/usr/bin/tmux", "%8", "tt-b01-fg", "deputy_a", "grok", stoppedDirectRunner, stoppedDirectProcs); p.Status != seatStatusOffline {
		t.Fatalf("stopped CLI with matching paneCmd must NOT bypass foreground check, got %+v", p)
	}
	// Foreground CLI under shell (Stat has '+') is live.
	fgRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%8|800|node|tt-b01-fg|deputy_b", nil
		}
		return "Codex\n› Ask Codex to do anything", nil
	}
	fgProcs := func() ([]procEntry, error) {
		return []procEntry{
			{PID: 800, PPID: 1, Stat: "Ss", Comm: "zsh", Args: "-zsh"},
			{PID: 801, PPID: 800, Stat: "S+", Comm: "node", Args: "node /opt/homebrew/lib/node_modules/@openai/codex/bin/codex.js"},
		}, nil
	}
	if p := probeTmuxSeatWithDeps("/usr/bin/tmux", "%8", "tt-b01-fg", "deputy_b", "codex", fgRunner, fgProcs); p.Status != seatStatusReadyIdle {
		t.Fatalf("foreground codex under node must be READY_IDLE, got %+v", p)
	}

	// 5. All negative screens rejected by trio --send (both --message and --reset-idle) with 0 keystrokes.
	sdir := testStateDir(t)
	sid := "tongtou-r3-b01"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"}},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)

	codex900 := mockFGProcList(procEntry{PID: 900, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex"})
	for _, tc := range []struct {
		name, screen, wantErr string
	}{
		{"loading", "Loading…", "ERR_SEAT_UNKNOWN"},
		{"empty_prompt_loading", "> \nLoading…", "ERR_SEAT_UNKNOWN"},
		{"empty_prompt_line2_draft", "Codex\n› \n用户尚未提交的第二行", "ERR_SEAT_HAS_DRAFT"},
		{"ask_codex_draft", "Codex\n› Ask Codex to check X", "ERR_SEAT_HAS_DRAFT"},
		{"multiline_gt5_draft", multilineDraft, "ERR_SEAT_HAS_DRAFT"},
	} {
		for _, reset := range []bool{false, true} {
			keys := 0
			r := func(_ string, args ...string) (string, error) {
				if args[0] == "display-message" {
					return "%9|900|codex|" + sid + "|deputy_b", nil
				}
				if args[0] == "capture-pane" {
					return tc.screen, nil
				}
				keys++
				return "", nil
			}
			msg := "run check"
			if reset {
				msg = ""
			}
			err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", msg, reset, r, codex900)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || keys != 0 {
				t.Fatalf("%s reset=%v: expected %s with 0 keys, got err=%v keys=%d", tc.name, reset, tc.wantErr, err, keys)
			}
		}
	}
}

func TestR3TrioHonestReadinessBannerAndVerifyB02(t *testing.T) {
	// Direct unverified lead + 2 READY_IDLE deputies -> verifyTrioManifestSeats must report allOK=false!
	wt := t.TempDir()
	m := trioSessionManifest{
		Session: "tt-r3-b02", Backend: "iterm2", Worktree: wt, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "sh"},
			{Role: "deputy_a", CLI: "grok", TmuxSession: "tt-r3-b02-a"},
			{Role: "deputy_b", CLI: "codex", TmuxSession: "tt-r3-b02-b"},
		},
	}
	runner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			if strings.Contains(args[3], "-a") {
				return "%1|11|grok|tt-r3-b02|deputy_a|" + wt, nil
			}
			return "%2|22|codex|tt-r3-b02|deputy_b|" + wt, nil
		}
		return "ready\n> ", nil
	}
	checks, allOK := verifyTrioManifestSeats(m, runner, mockFGProcList(
		procEntry{PID: 11, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"},
		procEntry{PID: 22, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex"},
	))
	if allOK {
		t.Fatalf("DIRECT_UNVERIFIED lead must set allOK=false even when both deputies are READY_IDLE: %+v", checks)
	}
	if checks[0].Status != seatStatusDirectUnverified || checks[1].Status != seatStatusReadyIdle || checks[2].Status != seatStatusReadyIdle {
		t.Fatalf("unexpected checks: %+v", checks)
	}
	plan := trioPlan{
		Session: "tt-r3-b02",
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy"},
			{Role: "deputy_a", CLI: "grok"},
			{Role: "deputy_b", CLI: "codex"},
		},
	}
	banner := formatTrioStartupBanner(plan, checks, nil)
	if strings.Contains(banner, "三席已就绪") {
		t.Fatalf("must NEVER output 三席已就绪 while lead is DIRECT_UNVERIFIED: %q", banner)
	}
	if banner != "右两席（Grok / Codex）已实机就绪，正在启动左席主写席…" {
		t.Fatalf("unexpected direct-lead startup banner: %q", banner)
	}
}

func TestR3TrioPinPIDAndDraftOwnershipBeforeEnterB03(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-r3-b03"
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

	// 1. Same pane %23, PID changes 401 -> 402 before Enter -> ERR_PANE_INSTANCE_CHANGED, 0 Enter.
	dmCalls, capCalls := 0, 0
	sentEnter := false
	pidChangeRunner := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "display-message":
			dmCalls++
			if dmCalls == 1 {
				return "%23|401|grok|" + sid + "|deputy_a", nil
			}
			return "%23|402|grok|" + sid + "|deputy_a", nil
		case "capture-pane":
			capCalls++
			if capCalls == 1 {
				return "Grok 4.7\n> ", nil
			}
			return "Grok 4.7\n> check auth", nil
		case "send-keys":
			if slices.Contains(args, "Enter") {
				sentEnter = true
			}
		}
		return "", nil
	}
	b03Procs := mockFGProcList(
		procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"},
		procEntry{PID: 402, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"},
	)
	if err := runTrioControlledSendWithDeps(sdir, sid, "deputy_a", "check auth", false, pidChangeRunner, b03Procs); err == nil || !strings.Contains(err.Error(), "ERR_PANE_INSTANCE_CHANGED") || sentEnter {
		t.Fatalf("PID 401->402 must abort with ERR_PANE_INSTANCE_CHANGED and 0 Enter; err=%v sentEnter=%v", err, sentEnter)
	}

	// 2. Same pane %23 & PID 401, but user overwrote prompt with unrelated draft -> ERR_DRAFT_OWNERSHIP_MISMATCH, 0 Enter.
	for _, tc := range []struct {
		name      string
		role, cli string
		msg       string
		reset     bool
		afterCap  string
	}{
		{"msg_unrelated_draft", "deputy_a", "grok", "check auth", false, "Grok 4.7\n> user typed completely unrelated draft"},
		{"msg_still_empty", "deputy_a", "grok", "check auth", false, "Grok 4.7\n> "},
		{"msg_multiline_rewritten_line2", "deputy_b", "codex", "核对\n只看 A", false, "Codex\n› 核对\n用户改写 B\n───\nctx 1k"},
		{"msg_multiline_truncated_line1", "deputy_b", "codex", "核对\n只看 A", false, "Codex\n› 核对\n───\nctx 1k"},
		{"msg_long_tail_altered", "deputy_a", "grok", "123456789012345678901234-A", false, "Grok 4.7\n> 123456789012345678901234-B"},
		{"msg_collapsed_paste", "deputy_b", "codex", "核对\n只看 A", false, "Codex\n› [Pasted text #1 +2 lines]\n───\nctx 1k"},
		{"reset_unrelated_draft", "deputy_b", "codex", "", true, "Codex\n> user typed draft before reset"},
		{"reset_still_empty", "deputy_b", "codex", "", true, "Codex\n> "},
	} {
		caps := 0
		entered := false
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|" + tc.cli + "|" + sid + "|" + tc.role, nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return tc.cli + "\n> ", nil
				}
				return tc.afterCap, nil
			case "send-keys":
				if slices.Contains(args, "Enter") {
					entered = true
				}
			}
			return "", nil
		}
		err := runTrioControlledSendWithDeps(sdir, sid, tc.role, tc.msg, tc.reset, r, mockFGProcList(procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: tc.cli, Args: tc.cli}))
		if err == nil || !strings.Contains(err.Error(), "ERR_DRAFT_OWNERSHIP_MISMATCH") || entered {
			t.Fatalf("%s: expected ERR_DRAFT_OWNERSHIP_MISMATCH with 0 Enter, got err=%v entered=%v", tc.name, err, entered)
		}
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != 0 {
		t.Fatalf("aborted sends must write 0 bus records, got %d", len(recs))
	}

	// 3. Positive controls: exact multiline + width-verified soft-wrapped >24-char message with chrome pass and write bus records.
	for i, tc := range []struct{ role, cli, msg, afterCap string }{
		{"deputy_b", "codex", "核对\n只看 A", "Codex\n› 核对\n只看 A\n───\n  gpt-6.3-astra high · ? for shortcuts"},
		{"deputy_a", "grok", "123456789012345678901234-A", "Grok 4.7\n> 123456789012345678\n901234-A\nctx 2k"},
	} {
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|" + tc.cli + "|" + sid + "|" + tc.role + "||20", nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return tc.cli + "\n› Ask Codex to do anything\n───\n  gpt-6.3-astra high · ? for shortcuts", nil
				}
				return tc.afterCap, nil
			case "send-keys":
				if slices.Contains(args, "Enter") {
					enters++
				}
			}
			return "", nil
		}
		if err := runTrioControlledSendWithDeps(sdir, sid, tc.role, tc.msg, false, r, mockFGProcList(procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: tc.cli, Args: tc.cli})); err != nil || enters != 1 {
			t.Fatalf("positive control %d failed: err=%v enters=%d", i, err, enters)
		}
	}
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != 2 {
		t.Fatalf("expected 2 bus records for 2 positive controls, got %d", len(recs))
	}
}

func TestR3TrioExplicitEmptyMessageResetConflictB04(t *testing.T) {
	sid := "tongtou-r3-b04"
	t.Setenv("TONGTOU_BUS_SESSION", sid)

	combos := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"non_empty_msg_reset", []string{"trio", "--send", "--session", sid, "--to", "deputy_a", "--message", "hi", "--reset-idle"}, "mutually exclusive"},
		{"explicit_empty_msg_reset", []string{"trio", "--send", "--session", sid, "--to", "deputy_a", "--message", "", "--reset-idle"}, "mutually exclusive"},
		{"whitespace_msg_reset", []string{"trio", "--send", "--session", sid, "--to", "deputy_a", "--message", "   ", "--reset-idle"}, "mutually exclusive"},
		{"send_dry_run", []string{"trio", "--send", "--dry-run", "--session", sid, "--to", "deputy_a", "--message", "hi"}, "--dry-run cannot be combined with --send"},
	}
	for _, tc := range combos {
		sdir := testStateDir(t)
		fullArgs := append(append([]string(nil), tc.args...), "--state-dir", sdir)
		code, _, diag := captureRun(t, fullArgs...)
		if code == 0 || !strings.Contains(diag, tc.wantErr) {
			t.Fatalf("%s: expected error containing %q, got code=%d diag=%q", tc.name, tc.wantErr, code, diag)
		}
		if matches, _ := filepath.Glob(filepath.Join(sdir, "trio", "*.lock")); len(matches) != 0 {
			t.Fatalf("%s: must create 0 lockfiles, found %v", tc.name, matches)
		}
		if _, err := os.Stat(filepath.Join(sdir, "bus")); !os.IsNotExist(err) {
			t.Fatalf("%s: must not touch bus dir, stat err=%v", tc.name, err)
		}
	}

	// Direct function check: whitespace message + resetIdle triggers 0 tmux calls & 0 lockfiles.
	sdir := testStateDir(t)
	calls := 0
	noop := func(_ string, _ ...string) (string, error) { calls++; return "", nil }
	if err := runTrioControlledSendWithOpts(sdir, sid, "deputy_a", "   ", true, noop); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("expected mutually exclusive error for whitespace message, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("expected 0 tmux calls, got %d", calls)
	}
	if matches, _ := filepath.Glob(filepath.Join(sdir, "trio", "*.lock")); len(matches) != 0 {
		t.Fatalf("expected 0 lockfiles, found %v", matches)
	}
}

func TestR3TrioContinueBackendWorktreeWatermarkB10(t *testing.T) {
	sdir := testStateDir(t)
	wt := t.TempDir()
	sid := "tongtou-r3-b10"

	// 1. iTerm2 manifest exists + user invokes -c --backend tmux -> ERR_BACKEND_MISMATCH & manifest preserved.
	itermPlan := trioPlan{
		Session: sid, Backend: "iterm2", Worktree: wt, TmuxInstalled: true, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "deputy_b", CLI: "codex", Provider: "openai"},
		},
	}
	if err := saveTrioManifestWithState(sdir, itermPlan, map[string]string{"deputy_a": sid + "-a", "deputy_b": sid + "-b"}); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(sdir, "trio", sid+".json")
	origBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, explicit := range []bool{true, false} {
		tmuxPlan, err := buildTrioPlan("tmux", sid, wt, "agy", "grok", "codex")
		if err != nil {
			t.Fatal(err)
		}
		if !explicit {
			tmuxPlan.Session = "tongtou-fresh-auto"
		}
		if reused, cerr := applyContinueToPlanWithOpts(sdir, &tmuxPlan, trioContinueOpts{ExplicitSession: explicit}); cerr == nil || reused || !strings.Contains(cerr.Error(), "ERR_BACKEND_MISMATCH") {
			t.Fatalf("explicit=%v: expected ERR_BACKEND_MISMATCH switching iterm2->tmux, got reused=%v err=%v", explicit, reused, cerr)
		}
	}
	afterBytes, _ := os.ReadFile(manifestPath)
	if !bytes.Equal(origBytes, afterBytes) {
		t.Fatal("ERR_BACKEND_MISMATCH must preserve original iTerm2 manifest untouched")
	}

	// 2. inspectTmuxTrioSession checks backend BEFORE calling tmux has-session.
	hasSessionCalls := 0
	mockRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "has-session" {
			hasSessionCalls++
		}
		return "", nil
	}
	prevITerm := &trioSessionManifest{Session: sid, Backend: "iterm2", Worktree: wt}
	if st, det := inspectTmuxTrioSession("/usr/bin/tmux", trioPlan{Session: sid, Backend: "tmux", Worktree: wt}, prevITerm, mockRunner, nil); st != "degraded" || !strings.Contains(det, "ERR_BACKEND_MISMATCH") || hasSessionCalls != 0 {
		t.Fatalf("inspectTmuxTrioSession must check backend before has-session: st=%q det=%q calls=%d", st, det, hasSessionCalls)
	}

	// 3. Missing explicit --session fails closed with ERR_SESSION_NOT_FOUND.
	missingPlan, _ := buildTrioPlan("tmux", "tongtou-does-not-exist", wt, "agy", "grok", "codex")
	if reused, cerr := applyContinueToPlanWithOpts(sdir, &missingPlan, trioContinueOpts{ExplicitSession: true}); cerr == nil || reused || !strings.Contains(cerr.Error(), "ERR_SESSION_NOT_FOUND") {
		t.Fatalf("expected ERR_SESSION_NOT_FOUND for missing explicit --session, got reused=%v err=%v", reused, cerr)
	}

	// 4. Empty @tongtou_worktree watermark or missing manifest pane_id fails reuse in inspectTmuxTrioSession.
	basePlan := trioPlan{
		Session: sid, Backend: "tmux", Worktree: wt,
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy"},
			{Role: "deputy_a", CLI: "grok"},
			{Role: "deputy_b", CLI: "codex"},
		},
	}
	prevTmux := &trioSessionManifest{
		Session: sid, Backend: "tmux", Worktree: wt,
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy", TmuxSession: "%1"},
			{Role: "deputy_a", CLI: "grok", TmuxSession: "%2"},
			{Role: "deputy_b", CLI: "codex", TmuxSession: "%3"},
		},
	}
	blankWTRunner := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "has-session":
			return "", nil
		case "list-panes":
			return "%1|" + sid + "|lead|\n%2|" + sid + "|deputy_a|" + wt + "\n%3|" + sid + "|deputy_b|" + wt, nil
		case "display-message":
			return "%1|101|agy|" + sid + "|lead|", nil
		case "capture-pane":
			return "ready\n> ", nil
		}
		return "", nil
	}
	if st, det := inspectTmuxTrioSession("/usr/bin/tmux", basePlan, prevTmux, blankWTRunner, nil); st != "degraded" || !strings.Contains(det, "worktree") {
		t.Fatalf("empty @tongtou_worktree watermark must fail reuse, got st=%q det=%q", st, det)
	}

	prevMissingPane := &trioSessionManifest{
		Session: sid, Backend: "tmux", Worktree: wt,
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy", TmuxSession: ""},
			{Role: "deputy_a", CLI: "grok", TmuxSession: "%2"},
			{Role: "deputy_b", CLI: "codex", TmuxSession: "%3"},
		},
	}
	goodWTRunner := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "has-session":
			return "", nil
		case "list-panes":
			return "%1|" + sid + "|lead|" + wt + "\n%2|" + sid + "|deputy_a|" + wt + "\n%3|" + sid + "|deputy_b|" + wt, nil
		case "display-message":
			return "%2|102|grok|" + sid + "|deputy_a|" + wt, nil
		case "capture-pane":
			return "ready\n> ", nil
		}
		return "", nil
	}
	if st, det := inspectTmuxTrioSession("/usr/bin/tmux", basePlan, prevMissingPane, goodWTRunner, nil); st != "degraded" || !strings.Contains(det, "missing manifest pane_id") {
		t.Fatalf("blank manifest pane_id must fail reuse, got st=%q det=%q", st, det)
	}

	// 5. Empty @tongtou_worktree watermark fails iTerm2 deputy reuse (preserves live session).
	itermBlankWTRunner := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "has-session":
			return "", nil
		case "display-message":
			return "%1|101|grok|" + sid + "|deputy_a|", nil
		case "capture-pane":
			return "Grok 4.7\n> ", nil
		}
		return "", nil
	}
	if _, created, ierr := prepareITermTmuxSeat("/usr/bin/tmux", sid, sid+"-a", wt, trioPanePlan{Role: "deputy_a", CLI: "grok"}, true, true, itermBlankWTRunner, nil); ierr == nil || created || !strings.Contains(ierr.Error(), "ERR_SESSION_CONFLICT") {
		t.Fatalf("empty @tongtou_worktree in iTerm2 reuse must fail with ERR_SESSION_CONFLICT, got created=%v err=%v", created, ierr)
	}
}
