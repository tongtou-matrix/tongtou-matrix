package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func readTrioPaste(t *testing.T, args []string) string {
	t.Helper()
	raw, err := os.ReadFile(args[len(args)-1])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func clearTrioFixtureState(t *testing.T, dir, sid, role string) {
	t.Helper()
	st, err := readTrioSeatState(dir, sid, role)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(st.path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// Each transcript models a fresh pane. Insert only the transport header
// into the simulated redraw, retaining the exact recorded body and chrome.
func replayTrioScreen(t *testing.T, dir, sid, to, msg string, reset bool, r tmuxExecFn, l procListFn) error {
	t.Helper()
	defer clearTrioFixtureState(t, dir, sid, to)
	var prefix string
	runner := func(bin string, args ...string) (string, error) {
		screen, err := r(bin, args...)
		if args[0] == "display-message" {
			parts := strings.Split(screen, "|")
			if len(parts) == 5 {
				parts = append(parts, dir)
			}
			if len(parts) >= 6 && parts[5] == "" {
				parts[5] = dir
			}
			screen = strings.Join(parts, "|")
		}
		switch args[0] {
		case "load-buffer":
			payload := readTrioPaste(t, args)
			if !strings.HasSuffix(payload, msg) {
				t.Fatalf("body changed: %q", payload)
			}
			prefix = strings.TrimSuffix(payload, msg)
		case "capture-pane":
			if prefix != "" {
				lines := strings.Split(screen, "\n")
				reg := locateActiveInputRegion(lines)
				if reg.promptIdx >= 0 && reg.promptContent != "" {
					line := lines[reg.promptIdx]
					lines[reg.promptIdx] = strings.Replace(line, reg.promptContent, prefix+reg.promptContent, 1)
					screen = strings.Join(lines, "\n")
				}
			}
		}
		return screen, err
	}
	// Replayed screens are independent user rounds, including identical
	// text in a fresh composer after a denied draft.
	path, err := dispatchJournalPath(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	var offset int64
	if info, e := os.Stat(path); e == nil {
		offset = info.Size()
	} else if !os.IsNotExist(e) {
		t.Fatal(e)
	}
	return runTrioControlledSendWithSendDeps(dir, sid, to, msg, reset, trioSendDeps{
		runner: runner, lister: l, commandID: fmt.Sprintf("fixture-%d", offset),
	})
}

func TestTrioLeaseUnwrappedAndUnknown(t *testing.T) {
	dir, sid := testStateDir(t), "tt-unwrapped"
	t.Setenv("TONGTOU_BUS_SESSION", "")
	t.Setenv("TONGTOU_SEAT", "")
	if err := runTerminalPeer([]string{"--to", "lead", "test"}); err == nil || !strings.Contains(err.Error(), "ERR_CALLER_SEAT_UNKNOWN") {
		t.Fatal(err)
	}
	plan := trioPlan{Session: sid, Backend: "iterm2", Worktree: dir}
	roles := []string{"lead", "deputy_a", "deputy_b"}
	for _, r := range roles {
		plan.Panes = append(plan.Panes, trioPanePlan{CLI: "codex", Role: r})
	}
	if err := saveTrioManifestWithState(dir, plan, nil); err != nil {
		t.Fatal(err)
	}
	noKeys := func(string, ...string) (string, error) { t.Fatal("unexpected tmux invocation"); return "", nil }
	for i, r := range roles {
		t.Setenv("TONGTOU_SEAT", r)
		if err := runTrioControlledSend(dir, sid, r, "body", noKeys); err == nil || !strings.Contains(err.Error(), "ERR_SELF_DISPATCH") {
			t.Fatal(err)
		}
		if err := runTrioControlledSend(dir, sid, roles[(i+1)%3], "body", noKeys); err == nil || !strings.Contains(err.Error(), "ERR_SEAT_NOT_WRAPPED") {
			t.Fatal(err)
		}
	}
}

func TestTrioLeaseInterruptedSubmitAndProgress(t *testing.T) {
	dir, sid := testStateDir(t), "tt-lease"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	role := "deputy_a"
	plan := trioPlan{Session: sid, Worktree: dir, Panes: []trioPanePlan{{Role: role, CLI: "agy"}}}
	if err := saveTrioManifestWithState(dir, plan, map[string]string{role: "%2"}); err != nil {
		t.Fatal(err)
	}
	state := func() *trioSeatState {
		st, err := readTrioSeatState(dir, sid, role)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	screen := "initial\n› "
	enters, keys := 0, 0
	deps := trioSendDeps{lister: mockFGProcList(procEntry{PID: 22, Stat: "S+", Comm: "agy", Args: "agy"})}
	deps.runner = func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "display-message":
			return "%2|22|agy|" + sid + "|" + role + "|" + dir, nil
		case "capture-pane":
			return screen, nil
		case "load-buffer":
			keys++
			screen = "initial\n› " + readTrioPaste(t, args)
		case "send-keys":
			enters++
			st := state()
			if st.InboundLease == nil || st.InboundLease.State != "pending_submit" || st.RosterDelivered {
				t.Fatal(st)
			}
			info, err := os.Stat(st.path)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal(info, err)
			}
			return "", errors.New("interrupted")
		}
		return "", nil
	}
	send := func(to string, reset bool, want string) {
		t.Helper()
		msg := "test"
		if reset {
			msg = ""
		}
		err := runTrioControlledSendWithSendDeps(dir, sid, to, msg, reset, deps)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v want %s", err, want)
		}
	}
	send(role, false, "interrupted")
	send(role, false, "ERR_DISPATCH_RECONCILE_REQUIRED")
	t.Setenv("TONGTOU_SEAT", role)
	send("lead", false, "ERR_NESTED_DISPATCH_FORBIDDEN")
	if err := runTrio([]string{"--continue", "nested"}); err == nil || !strings.Contains(err.Error(), "ERR_NESTED_DISPATCH_FORBIDDEN") {
		t.Fatal(err)
	}
	screen = "initial\n\n› "
	send("lead", false, "ERR_NESTED_DISPATCH_FORBIDDEN")
	screen = "initial\n› "
	for _, status := range []string{"pending_submit", "unknown_delivery", "active"} {
		st := state()
		st.InboundLease.CreatedAt = time.Now().Add(-time.Hour)
		st.InboundLease.State = status
		if err := st.save(); err != nil {
			t.Fatal(err)
		}
		send("lead", true, "ERR_NESTED_DISPATCH_FORBIDDEN")
	}
	if done, err := checkWatchedLease(dir, sid, role, "stale-id"); err != nil || !done || state().InboundLease == nil {
		t.Fatal(err)
	}
	screen = "Thinking..."
	send("lead", false, "ERR_NESTED_DISPATCH_FORBIDDEN")
	if !state().InboundLease.Progress || enters != 1 || keys != 1 {
		t.Fatal(state(), enters, keys)
	}
	screen = "result\n› "
	start := time.Now()
	send("lead", false, "ERR_SEAT_NOT_WRAPPED")
	if state().InboundLease != nil || time.Since(start) < 400*time.Millisecond {
		t.Fatal("idle sampling skipped")
	}
}

func TestTrioLeaseTwoEnvelopesPerTier(t *testing.T) {
	for _, cli := range []string{"grok", "agy"} {
		dir, sid := testStateDir(t), "tt-two"
		role := "deputy_a"
		t.Setenv("TONGTOU_BUS_SESSION", sid)
		t.Setenv("TONGTOU_SEAT", "lead")
		plan := trioPlan{Session: sid, Worktree: dir, Panes: []trioPanePlan{{Role: role, CLI: cli}}}
		if cli == "grok" {
			plan.Panes[0].trioRosterInfo = trioRosterInfo{RosterMode: "tier1", RosterID: "test-roster"}
		}
		if err := saveTrioManifestWithState(dir, plan, map[string]string{role: "%3"}); err != nil {
			t.Fatal(err)
		}
		var staged, previous string
		enters := 0
		deps := trioSendDeps{lister: mockFGProcList(procEntry{PID: 33, Stat: "S+", Comm: cli, Args: cli})}
		deps.runner = func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%3|33|" + cli + "|" + sid + "|" + role + "|" + dir, nil
			case "capture-pane":
				return fmt.Sprintf("round %d\n› %s", enters, staged), nil
			case "load-buffer":
				staged = readTrioPaste(t, args)
			case "send-keys":
				st, err := readTrioSeatState(dir, sid, role)
				if err != nil || st.InboundLease == nil {
					t.Fatal(err, st)
				}
				id := st.InboundLease.DispatchID
				if id == previous || strings.Count(staged, id) != 2 || !strings.Contains(staged, "--reply-to "+id) || strings.Contains(staged, "[Peer Mesh]") != (cli == "agy" && enters == 0) {
					t.Fatal(staged)
				}
				previous, staged = id, ""
				enters++
			}
			return "", nil
		}
		for round := range 2 {
			deps.commandID = fmt.Sprintf("ask-%d", round)
			if err := runTrioControlledSendWithSendDeps(dir, sid, role, "ask", false, deps); err != nil {
				t.Fatal(err)
			}
		}
		if enters != 2 {
			t.Fatal(enters)
		}
	}
}

func TestTrioReplyCursorInstantAndStale(t *testing.T) {
	dir, sid := testStateDir(t), "tt-reply"
	path, err := resolveBusFile(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	appendReply := func(session, from, to, id, body string) {
		e, ok := mintBusEnvelope(session, "collab", from, to, "proposal", body)
		if !ok {
			t.Fatal("mint")
		}
		e.ArtifactRef = "reply_to:" + id
		if _, err := appendBusEnvelope(path, e); err != nil {
			t.Fatal(err)
		}
	}
	const a, b, id = "deputy_a", "deputy_b", "dsp-sample"
	appendReply(sid, b, a, id, "stale")
	var c trioReplyCursor
	if err := c.pin(dir, sid, a, b, id); err != nil {
		t.Fatal(err)
	}
	appendReply("other", b, a, id, "wrong-session")
	appendReply(sid, "lead", a, id, "wrong-from")
	appendReply(sid, b, "*", id, "broadcast")
	appendReply(sid, b, "lead", id, "wrong-target")
	appendReply(sid, b, a, "old", "late")
	appendReply(sid, b, a, id, "first")
	appendReply(sid, b, a, id, "duplicate")
	if got, err := c.await(time.Second); err != nil || got != "first" {
		t.Fatal(got, err)
	}
	if _, err := c.await(time.Millisecond); err == nil {
		t.Fatal("duplicate consumed")
	}
	if err := c.pin(dir, sid, a, b, "missing"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.await(time.Millisecond); err == nil || !strings.Contains(err.Error(), "ERR_PEER_REPLY_TIMEOUT submitted=true dispatch_id=missing") {
		t.Fatal(err)
	}
}
