package main

import (
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProbeTmuxSeatProcessTreeAndScreenStates(t *testing.T) {
	// 1. Bare zsh shell with no child CLI must be rejected as SHELL_ONLY.
	shellRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%1|500|zsh|tt-s1|deputy_a", nil
		}
		return "user@host %", nil
	}
	shellProcs := func() ([]procEntry, error) {
		return []procEntry{{PID: 500, PPID: 1, Comm: "zsh", Args: "-zsh"}}, nil
	}
	pShell := probeTmuxSeatWithDeps("/usr/bin/tmux", "%1", "tt-s1", "deputy_a", "grok", shellRunner, shellProcs)
	if pShell.Status != seatStatusShellOnly {
		t.Fatalf("expected SHELL_ONLY for bare zsh, got %+v", pShell)
	}

	// 2. Node wrapper child running @openai/codex under zsh must match codex and detect AWAITING_USER.
	nodeRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%2|600|node|tt-s1|deputy_b", nil
		}
		return "Welcome to Codex\nDo you trust the contents of this directory? [y/N]", nil
	}
	nodeProcs := func() ([]procEntry, error) {
		return []procEntry{
			{PID: 600, PPID: 1, Comm: "zsh", Args: "-zsh"},
			{PID: 601, PPID: 600, Comm: "node", Args: "node /opt/homebrew/lib/node_modules/@openai/codex/bin/codex.js --no-alt-screen"},
		}, nil
	}
	pAwait := probeTmuxSeatWithDeps("/usr/bin/tmux", "%2", "tt-s1", "deputy_b", "codex", nodeRunner, nodeProcs)
	if pAwait.Status != seatStatusAwaitingUser {
		t.Fatalf("expected AWAITING_USER for trust prompt, got %+v", pAwait)
	}

	// 3. Node running unrelated server.js must NOT falsely match codex.
	wrongNodeProcs := func() ([]procEntry, error) {
		return []procEntry{{PID: 600, PPID: 1, Comm: "node", Args: "node server.js"}}, nil
	}
	pWrong := probeTmuxSeatWithDeps("/usr/bin/tmux", "%2", "tt-s1", "deputy_b", "codex", nodeRunner, wrongNodeProcs)
	if pWrong.Status != seatStatusOffline {
		t.Fatalf("expected OFFLINE for unrelated node process, got %+v", pWrong)
	}

	// 4. Live CLI with active indicator -> BUSY; clean screen -> READY_IDLE.
	busyRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%3|700|grok|tt-s1|deputy_a", nil
		}
		return "Working (4s • esc to interrupt)", nil
	}
	grok700 := mockFGProcList(procEntry{PID: 700, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"})
	pBusy := probeTmuxSeatWithDeps("/usr/bin/tmux", "%3", "tt-s1", "deputy_a", "grok", busyRunner, grok700)
	if pBusy.Status != seatStatusBusy {
		t.Fatalf("expected BUSY, got %+v", pBusy)
	}

	idleRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%3|700|grok|tt-s1|deputy_a", nil
		}
		return "Grok 4.7 (medium)\n> ", nil
	}
	pIdle := probeTmuxSeatWithDeps("/usr/bin/tmux", "%3", "tt-s1", "deputy_a", "grok", idleRunner, grok700)
	if pIdle.Status != seatStatusReadyIdle {
		t.Fatalf("expected READY_IDLE, got %+v", pIdle)
	}
}

func TestVerifyLiveReturnsErrorInBothTextAndJSONModes(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-verify-fail-01"
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "tmux", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy", TmuxSession: "nonexistent-lead-pane-xyz"},
			{Role: "deputy_a", CLI: "grok", TmuxSession: "nonexistent-a-pane-xyz"},
			// Deliberately omit deputy_b to verify missing-role detection too.
		},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)

	if err := runTrioVerifyLiveWithState(sdir, sid, false); err == nil {
		t.Fatal("expected non-zero error in text mode when seats are offline/missing")
	}
	if err := runTrioVerifyLiveWithState(sdir, sid, true); err == nil {
		t.Fatal("expected non-zero error in --json mode when seats are offline/missing")
	}
}

func TestControlledSendMultilinePasteGatesAndResetIdle(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-send-gates-01"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")

	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy"},
			{Role: "deputy_a", CLI: "grok", TmuxSession: sid + "-a"},
			{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"},
		},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)

	setTestFGProcs(t,
		procEntry{PID: 999999, PPID: 1, Stat: "Ss+", Comm: "zsh", Args: "-zsh"},
		procEntry{PID: 1234, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"},
		procEntry{PID: 2222, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex"},
	)

	// 1. Bare zsh shell -> ERR_SEAT_SHELL_ONLY
	zshRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%1|999999|zsh|" + sid + "|deputy_a|" + sdir, nil
		}
		return "user@mac %", nil
	}
	if err := runTrioControlledSendWithOpts(sdir, sid, "deputy_a", "review plan", false, zshRunner); err == nil || !strings.Contains(err.Error(), "ERR_SEAT_SHELL_ONLY") {
		t.Fatalf("expected ERR_SEAT_SHELL_ONLY, got %v", err)
	}

	// 2. AWAITING_USER -> ERR_SEAT_AWAITING_USER (never presses Enter!)
	awaitCalls := 0
	awaitRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%1|1234|grok|" + sid + "|deputy_a|" + sdir, nil
		}
		if args[0] == "capture-pane" {
			return "Trust this folder? [y/N]", nil
		}
		awaitCalls++
		return "", nil
	}
	if err := runTrioControlledSendWithOpts(sdir, sid, "deputy_a", "review plan", false, awaitRunner); err == nil || !strings.Contains(err.Error(), "ERR_SEAT_AWAITING_USER") {
		t.Fatalf("expected ERR_SEAT_AWAITING_USER, got %v", err)
	}
	if awaitCalls != 0 {
		t.Fatalf("must never send keys when AWAITING_USER, got %d calls", awaitCalls)
	}

	// 3. Multiline message -> load-buffer + paste-buffer -p -d + Enter (preserving newlines!)
	var pasteCalls [][]string
	var pastedContent string
	pasteCaps := 0
	multilineRunner := func(_ string, args ...string) (string, error) {
		pasteCalls = append(pasteCalls, args)
		switch args[0] {
		case "display-message":
			return "%1|1234|grok|" + sid + "|deputy_a|" + sdir, nil
		case "capture-pane":
			pasteCaps++
			if pasteCaps == 1 {
				return "Grok 4.7\n> ", nil
			}
			return "Grok 4.7\n> " + pastedContent, nil
		case "load-buffer":
			b, _ := os.ReadFile(args[len(args)-1])
			pastedContent = string(b)
		}
		return "", nil
	}
	msg := "Line 1: review auth\nLine 2: check race conditions"
	if err := runTrioControlledSendWithOpts(sdir, sid, "deputy_a", msg, false, multilineRunner); err != nil {
		t.Fatalf("multiline send failed: %v", err)
	}
	if !strings.HasSuffix(pastedContent, msg) || !strings.Contains(pastedContent, " · dispatch=") {
		t.Fatalf("multiline structure not preserved: got %q, want %q", pastedContent, msg)
	}
	if len(pasteCalls) != 7 || pasteCalls[2][0] != "load-buffer" || pasteCalls[3][0] != "paste-buffer" || pasteCalls[3][1] != "-p" || pasteCalls[3][2] != "-d" || pasteCalls[3][6] != "%1" || pasteCalls[4][0] != "display-message" || pasteCalls[5][0] != "capture-pane" || pasteCalls[6][0] != "send-keys" || pasteCalls[6][2] != "%1" || pasteCalls[6][3] != "Enter" {
		t.Fatalf("expected pinned bracketed paste + pre-Enter re-probe + Enter sequence, got %v", pasteCalls)
	}

	// 4. --reset-idle rejected when BUSY -> ERR_SEAT_BUSY
	busyRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%2|2222|codex|" + sid + "|deputy_b|" + sdir, nil
		}
		if args[0] == "capture-pane" {
			return "Thinking...", nil
		}
		return "", nil
	}
	if err := runTrioControlledSendWithOpts(sdir, sid, "deputy_b", "", true, busyRunner); err == nil || !strings.Contains(err.Error(), "ERR_SEAT_BUSY") {
		t.Fatalf("expected ERR_SEAT_BUSY on busy --reset-idle, got %v", err)
	}

	// 5. --reset-idle succeeds on READY_IDLE: /new for codex, /clear for grok
	var resetCalls [][]string
	resetCaps := 0
	readyCodexRunner := func(_ string, args ...string) (string, error) {
		resetCalls = append(resetCalls, args)
		if args[0] == "display-message" {
			return "%2|2222|codex|" + sid + "|deputy_b|" + sdir, nil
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
	if err := runTrioControlledSendWithOpts(sdir, sid, "deputy_b", "", true, readyCodexRunner); err != nil {
		t.Fatalf("expected --reset-idle success on READY_IDLE codex, got %v", err)
	}
	if len(resetCalls) != 6 || resetCalls[2][3] != "%2" || resetCalls[2][len(resetCalls[2])-1] != "/new" || resetCalls[3][0] != "display-message" || resetCalls[4][0] != "capture-pane" || resetCalls[5][2] != "%2" || resetCalls[5][3] != "Enter" {
		t.Fatalf("expected pinned /new + pre-Enter re-probe + Enter for codex reset-idle, got %v", resetCalls)
	}
}

func TestContinueLiveReattachCLIRestoreAndExplicitSession(t *testing.T) {
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux binary not installed")
	}
	t.Setenv("TMUX", "")
	tmuxTmp, err := os.MkdirTemp("/tmp", "tt-cont-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", tmuxTmp)
	t.Cleanup(func() {
		_ = exec.Command(tmuxBin, "kill-server").Run()
		_ = os.RemoveAll(tmuxTmp)
	})

	sdir := testStateDir(t)
	wt := t.TempDir()
	sid := "tongtou-ghostty-live-01"

	// Create a live 3-pane tmux session for Ghostty/tmux backend with real CLI-named processes & watermarks.
	binDir := t.TempDir()
	fakeCat := buildFakeCatBinary(t, binDir)
	fakeCmd := func(name string) string {
		p := filepath.Join(binDir, name)
		if err := os.Symlink(fakeCat, p); err != nil {
			t.Fatalf("symlink %s: %v", name, err)
		}
		return "/bin/sh -c " + shellSingleQuote("printf '"+name+" ready\\n> '; exec "+shellSingleQuote(p))
	}
	p0Raw, err := exec.Command(tmuxBin, "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", sid, "-c", wt, fakeCmd("claude")).CombinedOutput()
	if err != nil {
		t.Fatalf("new-session: %v (%s)", err, p0Raw)
	}
	p0 := strings.TrimSpace(string(p0Raw))
	p1Raw, err := exec.Command(tmuxBin, "split-window", "-h", "-P", "-F", "#{pane_id}", "-t", p0, "-c", wt, fakeCmd("gemini")).CombinedOutput()
	if err != nil {
		t.Fatalf("split1: %v (%s)", err, p1Raw)
	}
	p1 := strings.TrimSpace(string(p1Raw))
	p2Raw, err := exec.Command(tmuxBin, "split-window", "-v", "-P", "-F", "#{pane_id}", "-t", p1, "-c", wt, fakeCmd("qwen")).CombinedOutput()
	if err != nil {
		t.Fatalf("split2: %v (%s)", err, p2Raw)
	}
	p2 := strings.TrimSpace(string(p2Raw))
	for _, pair := range [][2]string{{p0, "claude ready"}, {p1, "gemini ready"}, {p2, "qwen ready"}} {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			out, _ := exec.Command(tmuxBin, "capture-pane", "-p", "-t", pair[0]).Output()
			if strings.Contains(string(out), pair[1]) {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
	}

	// Persist manifest with custom CLIs (claude/gemini/qwen) and apply real pane watermarks.
	prevPlan := trioPlan{
		Session: sid, Backend: "tmux", Worktree: wt, TmuxInstalled: true, TmuxPath: tmuxBin,
		IndependenceGrade: "cross_vendor_independent",
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "claude", Provider: "anthropic"},
			{Role: "deputy_a", CLI: "gemini", Provider: "google"},
			{Role: "deputy_b", CLI: "qwen", Provider: "qwen"},
		},
	}
	configureTmuxTrioLayout(tmuxBin, prevPlan, [3]string{p0, p1, p2})
	if err := saveTrioManifestWithState(sdir, prevPlan, map[string]string{"lead": p0, "deputy_a": p1, "deputy_b": p2}); err != nil {
		t.Fatal(err)
	}

	// 1. Default -c (no explicit --session / CLI) restores previous session, CLIs, and sets reusedLive=true.
	plan1, err := buildTrioPlan("tmux", "", wt, "agy", "grok", "codex")
	if err != nil {
		t.Fatal(err)
	}
	reused, cerr1 := applyContinueToPlanWithOpts(sdir, &plan1, trioContinueOpts{})
	if cerr1 != nil || !reused {
		t.Fatalf("expected reusedLive=true for live 3-pane Ghostty/tmux session, got reused=%v err=%v", reused, cerr1)
	}
	if plan1.Session != sid || plan1.Panes[0].CLI != "claude" || plan1.Panes[1].CLI != "gemini" || plan1.Panes[2].CLI != "qwen" {
		t.Fatalf("expected restored session & CLIs, got session=%s panes=%+v", plan1.Session, plan1.Panes)
	}

	// 2. Missing explicit --session must fail closed (ERR_SESSION_NOT_FOUND) without overwriting session.
	plan2, err := buildTrioPlan("tmux", "tongtou-explicit-99", wt, "agy", "grok", "codex")
	if err != nil {
		t.Fatal(err)
	}
	reused2, cerr2 := applyContinueToPlanWithOpts(sdir, &plan2, trioContinueOpts{ExplicitSession: true})
	if cerr2 == nil || !strings.Contains(cerr2.Error(), "ERR_SESSION_NOT_FOUND") || reused2 || plan2.Session != "tongtou-explicit-99" {
		t.Fatalf("missing explicit --session must fail closed with ERR_SESSION_NOT_FOUND: reused=%v err=%v session=%s", reused2, cerr2, plan2.Session)
	}

	// 3. iTerm2 smart reuse must NOT set reusedLive=true if a deputy sub-session is bare zsh (SHELL_ONLY).
	itermSID := "tongtou-iterm-shell-01"
	_, _ = exec.Command(tmuxBin, "new-session", "-d", "-s", itermSID+"-a", "-c", wt, "/bin/sh").CombinedOutput()
	_, _ = exec.Command(tmuxBin, "new-session", "-d", "-s", itermSID+"-b", "-c", wt, "/bin/sh").CombinedOutput()
	_ = exec.Command(tmuxBin, "set-option", "-t", itermSID+"-a", "@tongtou_session", itermSID).Run()
	_ = exec.Command(tmuxBin, "set-option", "-t", itermSID+"-a", "@tongtou_role", "deputy_a").Run()
	_ = exec.Command(tmuxBin, "set-option", "-t", itermSID+"-a", "@tongtou_worktree", wt).Run()
	_ = exec.Command(tmuxBin, "set-option", "-t", itermSID+"-b", "@tongtou_session", itermSID).Run()
	_ = exec.Command(tmuxBin, "set-option", "-t", itermSID+"-b", "@tongtou_role", "deputy_b").Run()
	_ = exec.Command(tmuxBin, "set-option", "-t", itermSID+"-b", "@tongtou_worktree", wt).Run()
	planITerm := trioPlan{
		Session: itermSID, Backend: "iterm2", Worktree: wt, TmuxInstalled: true, TmuxPath: tmuxBin,
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "deputy_b", CLI: "codex", Provider: "openai"},
		},
	}
	if err := saveTrioManifestWithState(sdir, planITerm, map[string]string{"deputy_a": itermSID + "-a", "deputy_b": itermSID + "-b"}); err != nil {
		t.Fatal(err)
	}
	if reusedITerm, errITerm := applyContinueToPlanWithOpts(sdir, &planITerm, trioContinueOpts{ExplicitSession: true}); errITerm != nil || reusedITerm {
		t.Fatalf("iTerm2 smart reuse must NOT reuse SHELL_ONLY sub-sessions: reused=%v err=%v", reusedITerm, errITerm)
	}
}

func TestShellPromptReadyConciseBriefAndScopedQuotaLines(t *testing.T) {
	// 1. shellPromptReady checks ONLY the last non-empty line (ignoring earlier MOTD %).
	motdOnly := "Last login: Mon Dec 16 100%\nLoading zsh plugins...\n"
	if shellPromptReady(motdOnly) {
		t.Fatal("shellPromptReady must not false-trigger on earlier MOTD line")
	}
	if !shellPromptReady(motdOnly + "dev@mac % \n\n") {
		t.Fatal("shellPromptReady should match trailing shell prompt")
	}

	// 2. Concise lead brief includes --session on --send, fixed blade --mode plan --prompt, and optional user task.
	plan := trioPlan{
		Session: "tt-concise-01", Worktree: "/tmp/demo",
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy"},
			{Role: "deputy_a", CLI: "grok"},
			{Role: "deputy_b", CLI: "codex"},
		},
	}
	brief := buildTrioLeadBriefWithPrompt(plan, map[string]string{"deputy_a": "tt-concise-01-a", "deputy_b": "tt-concise-01-b"}, "修复登录竞态")
	if !strings.Contains(brief, "trio --send --session tt-concise-01") ||
		!strings.Contains(brief, `blade --mode plan --prompt "..."`) ||
		!strings.Contains(brief, "修复登录竞态") ||
		strings.Contains(brief, "trio --verify") {
		t.Fatalf("unexpected concise brief: %q", brief)
	}

	// 3. Scoped Grok & Claude quota lines avoid cross-project pollution (show 未知) and Grok warns at >=300k.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	otherWT := filepath.Join(fakeHome, "other-proj")
	myWT := filepath.Join(fakeHome, "my-proj")

	// Seed Grok & Claude logs ONLY for other-proj.
	grokOtherDir := filepath.Join(fakeHome, ".grok", "sessions", url.PathEscape(otherWT), "s1")
	_ = os.MkdirAll(grokOtherDir, 0o700)
	_ = os.WriteFile(filepath.Join(grokOtherDir, "chat_history.jsonl"), make([]byte, 40000), 0o600)

	claudeOtherDir := filepath.Join(fakeHome, ".claude", "projects", claudeProjectSlug(otherWT))
	_ = os.MkdirAll(claudeOtherDir, 0o700)
	_ = os.WriteFile(filepath.Join(claudeOtherDir, "sess.jsonl"), []byte(`{"cwd":"`+otherWT+`","message":{"usage":{"input_tokens":50000}}}`+"\n"), 0o600)

	since := time.Now().Add(-5 * time.Second).Unix()
	if got := renderTerminalQuotaLineScoped("grok", myWT, since, false); !strings.Contains(got, "未知") {
		t.Fatalf("expected grok 未知 for unmatched worktree, got %q", got)
	}
	if got := renderTerminalQuotaLineScoped("claude", myWT, since, false); !strings.Contains(got, "未知") {
		t.Fatalf("expected claude 未知 for unmatched worktree, got %q", got)
	}

	// Under M02 neutrality, Grok status bar reports neutral usage without private 300k policy advice.
	if got := formatGrokQuotaLine(305000, true, true); strings.Contains(got, "达300k建议清屏") || !strings.Contains(got, "/256k") {
		t.Fatalf("expected neutral /256k display without private 300k advice at 305k, got %q", got)
	}
	if got := formatGrokQuotaLine(120000, true, false); strings.Contains(got, "达300k建议清屏") || !strings.Contains(got, "/256k") {
		t.Fatalf("expected neutral /256k display at 120k, got %q", got)
	}
}
