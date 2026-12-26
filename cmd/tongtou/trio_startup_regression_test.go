package main

import (
	"errors"
	"os"
	"testing"
)

func TestTrioR5ContinueUsesBoundManifest(t *testing.T) {
	dir := testStateDir(t)
	plan := trioPlan{Worktree: t.TempDir(), Backend: "tmux"}
	for _, session := range []string{"bound-01", "newer-01"} {
		plan.Session = session
		if err := saveTrioManifestWithState(dir, plan, nil); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GROK_WINDOW_TASK", "bound-01")
	t.Setenv("TONGTOU_BUS_SESSION", "")
	m, err := selectContinueManifest(dir, &plan, false)
	if err != nil || m == nil || m.Session != "bound-01" || plan.Session != m.Session {
		t.Fatalf("selection=%+v plan=%+v err=%v", m, plan, err)
	}
	plan.Session = "newer-01"
	if _, err := selectContinueManifest(dir, &plan, true); err == nil {
		t.Fatal("explicit foreign session accepted")
	}
	t.Setenv("GROK_WINDOW_TASK", "missing-01")
	if _, err := selectContinueManifest(dir, &plan, false); err == nil {
		t.Fatal("missing bound session fell back to latest")
	}
}

func TestTrioR5AliasesAreRoleSpecific(t *testing.T) {
	plan := trioPlan{Session: "task-01", Continue: true, Panes: []trioPanePlan{
		{Role: "lead", CLI: "agy"}, {Role: "deputy_a", CLI: "grok"}, {Role: "deputy_b", CLI: "codex"},
	}}
	targets := map[string]string{"lead": "task-01", "deputy_a": "task-01-grok", "deputy_b": "task-01-b"}
	if err := planRosterSessions(plan, targets); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"b", "codex", "deputy-b", "lead", "agy"} {
		targets["deputy_a"] = "task-01-" + bad
		targets["deputy_b"] = "task-01-deputy-b"
		if err := planRosterSessions(plan, targets); err == nil {
			t.Errorf("borrowed %q accepted", bad)
		}
	}
	targets["deputy_a"] = "task-01-a"
	targets["blade"] = "task-01-blade"
	if err := planRosterSessions(plan, targets); err == nil {
		t.Fatal("unplanned target")
	}
}

func TestTrioR5ConfiguredSeats(t *testing.T) {
	for _, cli := range []string{"agy", "codex", "grok", "gemini", "qwen", "claude"} {
		args, badge := trioSeatDefaultArgs(cli)
		if processArgsContradict(formatShellArgs(cli, args), cli) || !screenShowsModelAndEffort(badge, cli) {
			t.Errorf("%s: %v and %q failed verification", cli, args, badge)
		}
	}
}

func TestTrioR5ReadinessRequiresCurrentExactConfiguration(t *testing.T) {
	wt := t.TempDir()
	const process = "codex -m gpt-6.3-astra -c model_reasoning_effort=high"
	const footer = "GPT-6.3-Astra · high | 90% context left"
	probe := seatLiveProbe{MatchedProcess: process, WatermarkWT: wt, Status: seatStatusReadyIdle, ScreenText: "› Ask Codex anything\n" + footer}
	if state, err := classifySeatBoot(probe, "codex", wt); state != "dispatch_ready" || err != nil {
		t.Fatalf("%s: %v", state, err)
	}
	for _, raw := range []string{"codex", "codex -m gpt-6.3-astra", "codex --model=unknown --effort high", process + " --effort low", process + " --model", "codex --model gpt-6.3-astra -c model_reasoning_effort high"} {
		probe.MatchedProcess = raw
		if state, _ := classifySeatBoot(probe, "codex", wt); state == "dispatch_ready" {
			t.Errorf("accepted %q", raw)
		}
	}
	probe.MatchedProcess = process
	for _, screen := range []string{footer + "\n› Ask Codex anything", "GPT-6.3-Astra-mini · high", "GPT-6.3-Astra-high", footer + " | low", "GPT-6.3-Astra · xhigh", "GPT-6.3-Astra\nhigh", "GPT-6.3-Astra · low\n90% context left", "90% context left"} {
		probe.ScreenText = screen
		if state, _ := classifySeatBoot(probe, "codex", wt); state == "dispatch_ready" {
			t.Errorf("accepted %q", screen)
		}
	}
	if _, badge := trioSeatDefaultArgs("kimi"); badge != "unknown" {
		t.Fatal(badge)
	}
	if state, _ := classifySeatBoot(probe, "kimi", wt); state == "dispatch_ready" {
		t.Fatal("wrong process for kimi")
	}
	probe.MatchedProcess = "kimi"
	if state, err := classifySeatBoot(probe, "kimi", wt); state != "dispatch_ready" || err != nil {
		t.Fatalf("%s: %v", state, err)
	}
	probe.Status = seatStatusBusy
	if state, _ := classifySeatBoot(probe, "kimi", wt); state == "dispatch_ready" {
		t.Fatal("busy kimi")
	}
}

func TestTrioR5ManifestUndoRequiresOwnership(t *testing.T) {
	dir := testStateDir(t)
	plan := trioPlan{Session: "task-manifest", Worktree: t.TempDir(), Panes: []trioPanePlan{{Role: "lead", CLI: "agy"}}}
	publish := func(target string) manifestClaim {
		c, err := publishTrioManifestClaim(dir, plan, map[string]string{"lead": target})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := publish("%4")
	later := publish("%5")
	if err := first.undo(); err == nil {
		t.Fatal("stale rollback accepted")
	}
	if err := later.undo(); err != nil {
		t.Fatal(err)
	}
	if err := first.undo(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first.path); !os.IsNotExist(err) {
		t.Fatal("orphaned manifest")
	}
}

func TestTrioR5RollbackIdentity(t *testing.T) {
	const owner = "77|$4|task-name"
	for _, bad := range []string{"78|$4|task-name|", "77|$5|task-name|", owner + "|inst-other", "77|$4|foreign|"} {
		if _, err := ownedSessionID(bad, "task-name", "inst-here", owner); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := ownedSessionID(owner+"|", "task-name", "inst-here", ""); err == nil {
		t.Fatal("missing token after startup")
	}
	if id, err := ownedSessionID(owner+"|", "task-name", "inst-here", owner); err != nil || id != "$4" {
		t.Fatal(id, err)
	}
	if id, err := ownedSessionID(owner+"|inst-here", "task-name", "inst-here", ""); err != nil || id != "$4" {
		t.Fatal(id, err)
	}
}

func TestTrioR5ConnectFailureIsScoped(t *testing.T) {
	dir := testStateDir(t)
	plan := trioPlan{Session: "task-name", TmuxPath: "missing-trio-tmux-command"}
	if err := attachRecorded(plan, dir, plan.Session, "first", "inst-old"); err == nil {
		t.Fatal("attach unexpectedly succeeded")
	}
	for _, c := range []struct{ instance, task, want string }{
		{"inst-old", "first", "connect_failed"}, {"inst-new", "first", ""}, {"inst-old", "next", ""}, {"inst-new", "next", ""},
	} {
		phase, err := readTrioPhase(dir, plan.Session, c.instance, c.task)
		if err != nil || phase != c.want {
			t.Fatal(c, phase, err)
		}
	}
}

func TestTrioR5PostPublicationRollback(t *testing.T) {
	failed := errors.New("failed")
	fail := func() error { return failed }
	for _, pair := range [][2]func() error{{fail, nil}, {nil, fail}} {
		calls := 0
		err := runTrioDeliveryGate(firstTurnScope{}, nil, nil, nil, pair[0], pair[1], func() error { calls++; return nil })
		if !errors.Is(err, failed) || calls != 1 {
			t.Fatal(calls, err)
		}
	}
}
