package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func watchLocalSeat(t *testing.T, dir, session string, screen, mode *string) *trioWatchdog {
	t.Helper()
	wt := t.TempDir()
	writeWatchTestManifest(t, dir, session, wt, "claude")
	w := newTrioWatchdog(dir, session, 0, 0, 0, true)
	w.Lister = func() ([]procEntry, error) {
		return []procEntry{{PID: 4242, PPID: 1, Stat: "S+", Comm: "claude", Args: "claude --model sonnet"}}, nil
	}
	w.Runner = func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "display-message":
			if args[len(args)-1] == "#{pane_in_mode}" {
				return *mode, nil
			}
			return fmt.Sprintf("%%2|4242|claude|%s|deputy_b|%s|120", session, wt), nil
		case "capture-pane":
			return *screen, nil
		default:
			t.Fatalf("watch issued a non-observation command: %q", args)
			return "", nil
		}
	}
	return w
}

func expectWatchWake(t *testing.T, w *trioWatchdog, want ...string) {
	t.Helper()
	res, err := w.Tick()
	if err != nil || !res.SessionAlive || !slices.Equal(res.Wake, want) {
		t.Fatalf("want wake %v, got %+v, %v", want, res, err)
	}
}

func TestWatchOnlyNewSessionReceipts(t *testing.T) {
	const session = "tt-local-events"
	dir := testStateDir(t)
	screen, mode := "Working...\n⠋ Thinking", "0"
	w := watchLocalSeat(t, dir, session, &screen, &mode)
	path, err := resolveBusFile(dir, session)
	if err != nil {
		t.Fatal(err)
	}
	post := func(sid, kind, ref string) {
		t.Helper()
		env, ok := mintBusEnvelope(sid, "review", "deputy_b", "lead", kind, "result")
		if !ok {
			t.Fatal("invalid test envelope")
		}
		env.ArtifactRef = ref
		if _, err := appendBusEnvelope(path, env); err != nil {
			t.Fatal(err)
		}
	}
	file := func(sid, task string) {
		t.Helper()
		if err := saveBladeSeatReceipt(dir, bladeSeatReceipt{Session: sid, Provider: "anthropic", TaskID: task}); err != nil {
			t.Fatal(err)
		}
	}
	post(session, "vote", "")
	file(session, "old")
	expectWatchWake(t, w)
	file("tt-other", "irrelevant")
	post("tt-other", "verdict", "")
	post(session, "brief", "")
	post(session, "handoff", "")
	ack, ok := mintBusEnvelope(session, "review", "deputy_b", "lead", "critique", "ACK")
	if !ok {
		t.Fatal("invalid test acknowledgement")
	}
	if _, err := appendBusEnvelope(path, ack); err != nil {
		t.Fatal(err)
	}
	expectWatchWake(t, w)
	file(session, "new")
	expectWatchWake(t, w, "RECEIPT")
	expectWatchWake(t, w)
	post(session, "proposal", "reply_to:dispatch-1")
	expectWatchWake(t, w, "RECEIPT")
	expectWatchWake(t, w)
	post(session, "vote", "")
	screen = "Bash(git push)\nDo you want to proceed?\n1. Yes\n2. No"
	expectWatchWake(t, w, "RECEIPT", "NEEDS_USER")
	expectWatchWake(t, w)
}

func TestP08LocalAlertsStaySilentAndPromptsNeverApprove(t *testing.T) {
	dir := testStateDir(t)
	screen, mode := "Working...\n⠋ Thinking", "0"
	w := watchLocalSeat(t, dir, "tt-prompts", &screen, &mode)
	if err := saveBladeSeatReceipt(dir, bladeSeatReceipt{Session: "tt-other", Provider: "anthropic"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	w.Now = func() time.Time { return now }
	expectWatchWake(t, w)
	now = now.Add(24 * time.Hour)
	expectWatchWake(t, w)
	mode = "1"
	expectWatchWake(t, w)
	mode, screen = "0", "⠋ Compacting context..."
	expectWatchWake(t, w)
	now = now.Add(24 * time.Hour)
	expectWatchWake(t, w)
	for _, command := range []string{"git push", "rm -rf work", "git clean -fd", "curl https://example.invalid"} {
		screen = "Bash(" + command + ")\nDo you want to proceed?\n1. Yes\n2. No"
		expectWatchWake(t, w, "NEEDS_USER")
		expectWatchWake(t, w)
	}
}

func TestClearEpochStaleSeatCannotBecomeHandoff(t *testing.T) {
	th := &studioThread{
		ClearSeq: map[string]uint64{"lead": 1},
		Turns:    []threadTurn{{Seats: []threadSeatTurn{{Role: "lead", Output: "cleared"}}}},
	}
	_, lc, err := applyCloseSliceOnThread(th, "", "", false, nil, "")
	if err != nil || lc.LatestHandoffBrief != "" || lc.LatestHandoffSHA16 != "" {
		t.Fatalf("stale handoff: %+v, %v", lc, err)
	}
}

func TestWatchRestartOnlyUsesUnpromptedCLI(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "")
	dir, session := testStateDir(t), "tt-restart-launch"
	w := newTrioWatchdog(dir, session, 0, 0, 0, true)
	w.BusEmit = func(_, _, _, _ string) error { return nil }
	var sent [][]string
	w.Runner = func(_ string, args ...string) (string, error) {
		sent = append(sent, args)
		return "", nil
	}
	pane := trioPaneManifest{Role: "deputy_a", CLI: "claude", Command: "git push"}
	probe := seatLiveProbe{PaneID: "%2", PanePID: 42, WatermarkWT: t.TempDir()}
	var snap watchSeatSnapshot
	w.handleShellOnly("tmux", pane, probe, w.seatState(pane.Role), true, &snap)
	_, want, _, err := trioSeatCommand(pane.CLI, session, pane.Role)
	if err != nil || len(sent) != 2 || sent[0][len(sent[0])-1] != want || sent[1][len(sent[1])-1] != "Enter" {
		t.Fatalf("unexpected restart: %+v %v", snap, sent)
	}
}

func TestP09CheckpointOnlyAtWatermark(t *testing.T) {
	const key = "lead|cli:agy|workspace"
	for _, pct := range []int{59, 60, 100} {
		th := &studioThread{
			Lifecycle:   &threadLifecycle{LeadTokens: pct * 10000, LeadPct: pct, ClaudeLastActive: map[string]int64{"lead": 12}},
			CLISessions: map[string]string{key: "live"},
		}
		dropped, lc, err := applyCloseSliceOnThread(th, "step complete", "aabbccddeeff0011", false, nil, "")
		if err != nil || len(dropped) != 0 || th.CLISessions[key] != "live" || lc.ClaudeLastActive["lead"] != 12 {
			t.Fatalf("%d%% modified client state: %+v, %v", pct, th, err)
		}
		if (lc.CompactedBrief != "") != (pct >= 60) || strings.Contains(lc.LastEvent, "lead compacted") {
			t.Fatalf("%d%% checkpoint accounting: %+v", pct, lc)
		}
		for _, styled := range []bool{false, true} {
			line := formatClaudeQuotaLine(pct*2000, 0, 0, styled)
			if strings.Contains(line, "自动压缩") || strings.Contains(line, "/compact") || !strings.Contains(line, fmt.Sprintf("%d%%", pct)) {
				t.Fatalf("unexpected quota line %q", line)
			}
		}
	}
}
