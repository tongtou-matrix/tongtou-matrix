package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

func TestB03PersistentDrainIsolation(t *testing.T) {
	a, spec, log := persistentFixture(t, "")
	persistentOK(t, a, spec, "first")
	key := persistentKey{thread: spec.ThreadID, role: spec.Role}
	seat := a.controls.persistent.seats[key]
	seat.conn.tree.lease.BeginDrain(3 * time.Second)
	other := spec
	other.ThreadID, other.WorkDir = "independent", t.TempDir()
	persistentOK(t, a, other, "independent")
	before := log()
	if strings.Count(before, "launch ") != 2 {
		t.Fatal(before)
	}
	if err := persistentRequest(t.Context(), a, spec, "blocked", func(string, bool) {}); err == nil || log() != before {
		t.Fatalf("draining seat accepted another turn: %v", err)
	}
}

func TestB03LogicalSeatQuarantine(t *testing.T) {
	base := seatExecSpec{ThreadID: "a", Role: "lead"}
	ctx := b02Context(t.Context(), "stream", "scope", "turn1")
	web := func(session, page byte) context.Context {
		id := webIdentity{session: [32]byte{session}, page: [32]byte{page}}
		return context.WithValue(ctx, webIdentityKey{}, id)
	}
	area, other := t.TempDir(), t.TempDir()
	scope := func(c context.Context, spec seatExecSpec, dir string) ipc.TreeScope {
		return managedScope(withTreeSeat(c, spec), dir, " CoDeX ")
	}
	var reg ipc.TreeRegistry
	bad := scope(web(1, 1), base, area)
	l, err := reg.Reserve(ctx, bad)
	if err != nil {
		t.Fatal(err)
	}
	l.Finish(false)
	l.Finish(true)
	rotated := base
	rotated.SessionID, rotated.generation = "replacement", sessionGeneration{clear: 5, swap: 8}
	for _, check := range []struct {
		name    string
		scope   ipc.TreeScope
		blocked bool
	}{
		{"new page and generation", scope(web(1, 2), rotated, other), true},
		{"new session", scope(web(2, 1), base, other), false},
		{"new thread", scope(web(1, 1), seatExecSpec{ThreadID: "b", Role: "lead"}, other), false},
		{"new role", scope(web(1, 1), seatExecSpec{ThreadID: "a", Role: "deputy_a"}, other), false},
		{"same workspace", scope(web(2, 1), base, area), true},
		{"nested workspace", scope(web(2, 1), base, filepath.Join(area, "sub")), true},
		{"missing role", scope(web(2, 1), seatExecSpec{ThreadID: "a"}, other), true},
		{"missing session", scope(t.Context(), base, other), true},
		{"missing thread", scope(ctx, seatExecSpec{Role: "lead"}, other), true},
		{"other cli", managedScope(withTreeSeat(web(1, 1), base), other, "agy"), false},
	} {
		if reg.Quarantined(check.scope) != check.blocked {
			t.Error(check.name)
		}
	}
}

func TestB03LegacyQuarantine(t *testing.T) {
	var legacy ipc.TreeRegistry
	ctx := b02Context(t.Context(), "stream", "scope", "turn1")
	l, err := legacy.Reserve(ctx, treeScope("", "codex"))
	if err != nil {
		t.Fatal(err)
	}
	l.Finish(false)
	seat := withTreeSeat(ctx, seatExecSpec{ThreadID: "a", Role: "lead"})
	if !legacy.Quarantined(managedScope(seat, t.TempDir(), "codex")) {
		t.Fatal("legacy quarantine bypassed")
	}
}

func TestB03OneShotSeatQuarantine(t *testing.T) {
	t.Setenv("TT_W2_CHILD", "wire")
	ctx := b02Context(t.Context(), "stream", "scope", "turn1")
	name := "fixture-" + filepath.Base(t.TempDir()) + time.Now().Format("150405.000000000")
	spec := seatExecSpec{ThreadID: "a", Role: "lead"}
	l, err := processTrees.Reserve(ctx, managedScope(withTreeSeat(ctx, spec), "", name))
	if err != nil {
		t.Fatal(err)
	}
	l.Finish(false)
	for _, tc := range []struct {
		session, thread string
		allowed         bool
	}{
		{"scope", "a", false}, {"scope", "b", true}, {"other", "a", true}, {"", "a", false},
	} {
		spec.ThreadID = tc.thread
		cmd := b03Command(t.TempDir(), "wire")
		run := b02Context(t.Context(), "stream", tc.session, "turn2")
		err := runPreparedCLI(run, name, spec, func(string, bool) {}, cmd, false)
		if (err == nil) != tc.allowed || (!tc.allowed && (cmd.Process != nil || !strings.Contains(err.Error(), "quarantined"))) {
			t.Fatalf("case %+v: %v", tc, err)
		}
	}
}

func TestB03StreamStatusSeat(t *testing.T) {
	home, dir := subscriptionFixture(t)
	t.Setenv("USERPROFILE", home)
	ctx := b02Context(t.Context(), "stream", "scope", "one")
	spec := seatExecSpec{ThreadID: "a", Role: "lead", WorkDir: dir, Permission: "workspace"}
	old := bladeExecStatus
	t.Cleanup(func() { bladeExecStatus = old; resetCLISubSnapshots() })
	for _, cli := range []string{"agy", "claude"} {
		spec.Route = "cli:claude"
		if cli == "agy" {
			spec.Route = "cli:agy-claude"
		}
		want := managedScope(withTreeSeat(ctx, spec), dir, cli)
		calls := 0
		bladeExecStatus = func(probe context.Context, work string, argv ...string) (string, int, error) {
			calls++
			if got := managedScope(probe, work, argv[0]); got != want || got.LogicalSeat == [32]byte{} {
				t.Errorf("missing seat on %s probe", cli)
			}
			return "", 1, nil
		}
		if err := runStreamCLIOnce(ctx, cli, spec, func(string, bool) {}); err == nil || calls != 1 {
			t.Fatalf("expected one rejected %s probe: calls=%d err=%v", cli, calls, err)
		}
	}
}

func TestB03ProbeFlightScope(t *testing.T) {
	var group cliProbeGroup[string]
	ctx := b02Context(t.Context(), "stream", "scope", "one")
	seat := func(thread string) context.Context {
		return withTreeSeat(ctx, seatExecSpec{ThreadID: thread, Role: "lead"})
	}
	key := cliProbeKey{name: "agy", dir: t.TempDir()}
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		group.do(seat("a"), key, "", func() string { close(started); <-release; return "blocked" })
	}()
	<-started
	defer func() { close(release); <-done }()
	for _, c := range []context.Context{seat("b"), ctx} {
		run, cancel := context.WithTimeout(c, time.Second)
		got := group.do(run, key, "", func() string { return "independent" })
		cancel()
		if got != "independent" {
			t.Fatalf("probe shared across scopes: %q", got)
		}
	}
}
