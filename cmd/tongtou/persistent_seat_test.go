package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// Run the test executable behind the real CLI resolver and managed pipes.
// Count every inbound line, including any accidental idle probe.
func init() {
	if os.Getenv("TT_W6_FIXTURE") == "" {
		return
	}
	wire, err := os.OpenFile(os.Getenv("TT_W6_FIXTURE"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		os.Exit(20)
	}
	fmt.Fprintln(wire, "launch", os.Getpid(), strings.Join(os.Args[1:], " "))
	scan := bufio.NewScanner(os.Stdin)
	var seq int
	for scan.Scan() {
		fmt.Fprintln(wire, scan.Text())
		var msg struct {
			ID           int
			Method, Type string
		}
		if json.Unmarshal(scan.Bytes(), &msg) != nil {
			os.Exit(21)
		}
		switch msg.Method {
		case "initialize":
			fmt.Printf(`{"id":%d,"result":{"userAgent":"test"}}`+"\n", msg.ID)
		case "initialized":
		case "thread/start":
			fmt.Printf(`{"id":%d,"result":{"thread":{"id":"thread1"}}}`+"\n", msg.ID)
		case "turn/start":
			fakePersistentTurn(msg.ID)
		default:
			if msg.Type != "user" || os.Getenv("CLAUDE_CODE_DISABLE_BACKGROUND_TASKS") != "1" {
				os.Exit(22)
			}
			seq++
			fmt.Printf(`{"type":"result","uuid":"id%d","subtype":"success","is_error":false,"result":"answer","session_id":"session1"}`+"\n", seq)
		}
	}
	os.Exit(0)
}

func fakePersistentTurn(id int) {
	fmt.Printf(`{"id":%d,"result":{"turn":{"id":"turn%d","status":"inProgress"}}}`+"\n", id, id)
	fmt.Printf(`{"method":"item/agentMessage/delta","params":{"threadId":"thread1","turnId":"turn%d","itemId":"a","delta":"answer"}}`+"\n", id)
	switch os.Getenv("TT_W6_FAULT") {
	case "eof":
		os.Stdout.Close()
		time.Sleep(15 * time.Second)
	case "stall":
		time.Sleep(15 * time.Second)
	case "half":
		os.Stdin.Close() // stdout and leader stay live through the next write
	case "approval":
		fmt.Println(`{"method":"item/commandExecution/requestApproval","id":88,"params":{}}`)
		time.Sleep(15 * time.Second)
	}
	fmt.Printf(`{"method":"turn/completed","params":{"threadId":"thread1","turn":{"id":"turn%d","status":"completed"}}}`+"\n", id)
	if os.Getenv("TT_W6_FAULT") == "half" {
		time.Sleep(15 * time.Second)
	}
}

func persistentFixture(t *testing.T, fault string) (*webApp, seatExecSpec, func() string) {
	t.Helper()
	a := runApp(t, false)
	cli := installWireCLI(t, "codex")
	log := filepath.Join(t.TempDir(), "wire")
	t.Setenv("PATH", filepath.Dir(cli.Path)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("TT_W6_FIXTURE", log)
	t.Setenv("TT_W6_FAULT", fault)
	t.Setenv("TONGTOU_CODEX_TRANSPORT", "persistent")
	t.Cleanup(a.controls.shutdown)
	spec := seatExecSpec{ThreadID: "thread-local", Role: "lead", Route: "cli:codex", Permission: "read_only", DirectChat: true,
		WorkDir: t.TempDir(), Prompt: "local test message", SessionID: "retained-session"}
	return a, spec, func() string {
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
}

func persistentRequest(ctx context.Context, a *webApp, s seatExecSpec, id string, emit deltaFunc) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return a.execSeatStream(b02Context(ctx, "stream", s.ThreadID, id), s, emit)
}

func persistentOK(t *testing.T, a *webApp, s seatExecSpec, id string) {
	t.Helper()
	var b strings.Builder
	err := persistentRequest(t.Context(), a, s, id, func(text string, reason bool) {
		if !reason {
			b.WriteString(text)
		}
	})
	if err != nil || b.String() != "answer" {
		t.Fatalf("%s: %q %v", id, b.String(), err)
	}
}

type idleClock struct {
	t    time.Time
	due  time.Time
	fire func()
}

func (c *idleClock) install(p *persistentSeats) {
	p.now = func() time.Time { return c.t }
	p.after = func(d time.Duration, f func()) func() {
		c.due, c.fire = c.t.Add(d), f
		return func() { c.fire = nil }
	}
}

func (c *idleClock) advance(d time.Duration) {
	c.t = c.t.Add(d)
	if c.fire != nil && !c.t.Before(c.due) {
		c.fire()
	}
}

func TestDormancy24HoursSilentAndFreshWake(t *testing.T) {
	a, s, log := persistentFixture(t, "")
	p := &a.controls.persistent
	var clock idleClock
	clock.install(p)
	a.studio.upsertTurn(s.ThreadID, "solo", threadTurn{ID: "stored", RunID: "old", Prompt: "already durable", PackID: "proof1"})
	a.studio.setCLISessionForWorkDir(s.ThreadID, s.WorkDir, s.Role, s.Route, s.Permission, s.SessionID)
	persistentOK(t, a, s, "one")
	seat := p.seats[persistentKey{thread: s.ThreadID, role: s.Role}]
	first := seat.conn.tree
	pid := first.Direct().PID
	stale := clock.fire
	clock.advance(time.Minute)
	persistentOK(t, a, s, "two")
	stale()
	if first != seat.conn.tree || !processAlive(pid) || seat.state.Load().State != observe.IdleWarm {
		t.Fatal("warm reuse failed")
	}
	before := log()
	if strings.Count(before, "turn/start") != 2 || strings.Count(before, "launch ") != 1 {
		t.Fatal(before)
	}
	clock.advance(persistentGrace - time.Nanosecond)
	if !processAlive(pid) {
		t.Fatal("early shutdown")
	}
	clock.advance(time.Nanosecond)
	clock.advance(24*time.Hour - persistentGrace)
	assertDormant(t, seat, false)
	if processAlive(pid) || !first.app.ZeroOrphansInScope || before != log() {
		t.Fatal("idle traffic or live child")
	}
	th := newStudioState("", a.state.dir).getThread(s.ThreadID)
	if th == nil || len(th.Turns) != 1 || th.Turns[0].PackID != "proof1" || len(th.CLISessions) != 1 {
		t.Fatal("lost durable data")
	}
	persistentOK(t, a, s, "three")
	raw := log()
	if strings.Count(raw, "thread/start") != 2 || strings.Count(raw, "turn/start") != 3 ||
		strings.Contains(raw, "resume") || strings.Contains(raw, s.SessionID) {
		t.Fatal(raw)
	}
}

func assertDormant(t *testing.T, s *persistentSeat, broken bool) {
	t.Helper()
	st := s.state.Load()
	if st.State != observe.Dormant || !st.ExitConfirmed || st.TransportBroken != broken ||
		st.PendingApproval || st.InFlight {
		t.Fatalf("unexpected state %+v", st)
	}
}

func TestPersistentBrokenUnknownNoRetry(t *testing.T) {
	for _, fault := range []string{"half", "eof", "approval", "stall"} {
		t.Run(fault, func(t *testing.T) {
			a, s, log := persistentFixture(t, fault)
			if fault == "half" {
				persistentOK(t, a, s, "warm")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := persistentRequest(ctx, a, s, "broken", func(string, bool) {
				inputs := a.controls.persistent.observations([32]byte{})
				if len(inputs) != 1 || inputs[0].Lifecycle.State != observe.Active {
					t.Error("missing active state")
				}
				if fault == "stall" {
					cancel()
				}
			})
			if err == nil || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("missed %s: %v", fault, err)
			}
			seat := a.controls.persistent.seats[persistentKey{thread: s.ThreadID, role: s.Role}]
			assertDormant(t, seat, true)
			rows, err := b02Scan(a.state.dir)
			if err != nil || len(rows) != 1 || rows[0].Effect != protocol.PhaseUnknown {
				t.Fatalf("%+v %v", rows, err)
			}
			before := log()
			err = persistentRequest(t.Context(), a, s, "broken", func(string, bool) { t.Error("replayed") })
			if !errors.Is(err, errB02Duplicate) || log() != before || strings.Count(before, "launch ") != 1 {
				t.Fatalf("%s %v", log(), err)
			}
		})
	}
}

func TestPersistentSeatIsolationAndShutdown(t *testing.T) {
	a, s, log := persistentFixture(t, "")
	persistentOK(t, a, s, "first")
	other := s
	other.Role = "deputy_a"
	persistentOK(t, a, other, "second")
	p := &a.controls.persistent
	if len(p.seats) != 2 || len(p.observations([32]byte{1})) != 0 {
		t.Fatal("seat ownership")
	}
	snap, err := a.snapshot()
	if err != nil || len(snap["seat_lifecycles"].(map[string]observe.SeatLifecycle)) != 2 {
		t.Fatal("snapshot", err)
	}
	a.studio.mu.Lock()
	a.studio.invalidateSessionCallbacks(s.ThreadID, s.Role)
	a.studio.mu.Unlock()
	persistentOK(t, a, s, "after-swap")
	s.Permission = "workspace"
	persistentOK(t, a, s, "write")
	if strings.Count(log(), "launch ") != 4 || !strings.Contains(log(), "workspace-write") {
		t.Fatal(log())
	}
	if err := a.controls.shutdownBounded(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, seat := range p.seats {
		assertDormant(t, seat, false)
	}
}

func TestPersistentOptInAndClaude(t *testing.T) {
	s := seatExecSpec{ThreadID: "id", Role: "lead", Route: "cli:claude", SessionID: "old-session"}
	t.Setenv("TONGTOU_CLAUDE_TRANSPORT", "")
	if persistentEnabled(s) {
		t.Fatal("unrequested persistent process")
	}
	t.Setenv("TONGTOU_CLAUDE_TRANSPORT", "persistent")
	if !persistentEnabled(s) {
		t.Fatal("missing Claude opt-in")
	}
	s.peerRound = &peerRound{}
	if persistentEnabled(s) {
		t.Fatal("peer capability retained")
	}
	s.peerRound = nil
	cli := adapter.CLIExecutable{Name: "claude"}
	args := persistentCommand(cli, s, "model", "medium", nil).Args
	if !strings.Contains(strings.Join(args, " "), "--input-format stream-json --output-format stream-json") ||
		slices.Contains(args, "--resume") {
		t.Fatal(args)
	}
	s.Route = "cli:grok"
	t.Setenv("TONGTOU_GROK_TRANSPORT", "persistent")
	if persistentEnabled(s) {
		t.Fatal("one-way Grok stream advertised as persistent")
	}
}

func TestPersistentClaudeManagedTurns(t *testing.T) {
	a, s, log := persistentFixture(t, "")
	cli := installWireCLI(t, "claude")
	t.Setenv("PATH", filepath.Dir(cli.Path)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TONGTOU_CLAUDE_TRANSPORT", "persistent")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HOME", s.WorkDir)
	t.Setenv("USERPROFILE", s.WorkDir)
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	old := bladeClaudeSubProbe
	t.Cleanup(func() { bladeClaudeSubProbe = old; resetCLISubSnapshots() })
	probes := 0
	bladeClaudeSubProbe = func(context.Context, string) string { probes++; return "verified" }
	s.Route = "cli:claude"
	persistentOK(t, a, s, "one")
	persistentOK(t, a, s, "two")
	raw := log()
	if probes != 2 || strings.Count(raw, "launch ") != 1 || strings.Count(raw, `"type":"user"`) != 2 ||
		strings.Contains(raw, s.SessionID) || strings.Contains(raw, "--resume") {
		t.Fatal(probes, raw)
	}
}

func TestPersistentGlobalStopDrainsWarmSeats(t *testing.T) {
	a, s, log := persistentFixture(t, "")
	persistentOK(t, a, s, "one")
	seat := a.controls.persistent.seats[persistentKey{thread: s.ThreadID, role: s.Role}]
	pid := seat.conn.tree.Direct().PID
	ack, status := a.controls.stop(stopTarget{global: true, reason: "kill_all_privileged"})
	if status != 200 || !ack.ReapConfirmed || processAlive(pid) {
		t.Fatal(status, ack)
	}
	assertDormant(t, seat, false)
	persistentOK(t, a, s, "two")
	if strings.Count(log(), "launch ") != 2 {
		t.Fatal(log())
	}
}

func TestPersistentRejectLateFrameAcrossTurns(t *testing.T) {
	for _, idle := range []bool{true, false} {
		p := &persistentOutput{}
		if !idle {
			old := &turnInbox{done: make(chan struct{})}
			close(old.done)
			p.inbox.Store(old)
		}
		if _, err := p.Write([]byte(`{"type":"result","uuid":"late"}`)); err != nil {
			t.Fatal(err)
		}
		box := &turnInbox{frames: make(chan []byte, 1)}
		p.inbox.Store(box)
		if _, err := p.Write([]byte("\n")); !errors.Is(err, errPersistentBroken) || len(box.frames) != 0 {
			t.Fatal("accepted prior partial result")
		}
	}
}

func TestDormancyPendingAndUnconfirmed(t *testing.T) {
	a, s, _ := persistentFixture(t, "")
	p := &a.controls.persistent
	var clock idleClock
	clock.install(p)
	persistentOK(t, a, s, "one")
	key := persistentKey{thread: s.ThreadID, role: s.Role}
	seat := p.seats[key]
	seat.publish(observe.Lifecycle(false, true, false, false))
	clock.advance(24 * time.Hour)
	if seat.state.Load().State != observe.Active || !processAlive(seat.conn.tree.Direct().PID) {
		t.Fatal("approval lost")
	}
	seat.publish(observe.Lifecycle(false, false, false, false))
	clock.fire()
	assertDormant(t, seat, false)
	seat.publish(observe.Lifecycle(false, false, true, false))
	got, err := p.acquire(key)
	if got != nil {
		got.release()
	}
	if !errors.Is(err, errGroupUnconfirmed) {
		t.Fatalf("unconfirmed tree should remain quarantined, got %v", err)
	}
}
