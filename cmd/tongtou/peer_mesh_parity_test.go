package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func meshStream(t *testing.T, a *webApp, in streamRequest) (*studioThread, string) {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	rec := postJSON(a.serveStream, "/api/v1/stream", string(raw))
	th := a.studio.getThread(in.ThreadID)
	if rec.Code != 200 || th == nil {
		t.Fatalf("stream: %d %s", rec.Code, rec.Body)
	}
	return th, rec.Body.String()
}

func TestLiveWebThreeSeatMeshAndDelegateWriteSimulation(t *testing.T) {
	root := t.TempDir()
	meshBinaries(t)
	a, err := newConfiguredWebApp("en", testStateDir(t), root, false)
	if err != nil {
		t.Fatal(err)
	}
	a.listenAddr = "127.0.0.1:0"
	meshServeWire(t, a, root)
	seats := []streamSeatReq{{Role: "lead", Route: "cli:agy"}, {Role: "deputy_a", Route: "cli:grok"}, {Role: "deputy_b", Route: "cli:codex"}}
	in := streamRequest{ThreadID: "th-live-mesh", Worktree: root, Mode: "trio", Permission: "read_only", Seats: seats, Prompt: "warm-up", Pipeline: "blind"}
	th, sse := meshStream(t, a, in)
	if len(th.CLISessions) != 3 || !strings.Contains(sse, `"complete":true`) {
		t.Fatalf("warm-up %v %s", th.CLISessions, sse)
	}
	for _, st := range seats {
		if got := a.studio.getCLISessionForWorkDir(th.ID, th.Worktree, st.Role, st.Route, "read_only"); got != "direct-"+strings.TrimPrefix(st.Route, "cli:") {
			t.Fatal("missing session", st.Role, got)
		}
	}
	t.Log("1. all three CLI sessions established")
	in.ConfiguredRoles = []string{"deputy_a", "lead", "deputy_b"}
	in.Seats = seats[1:2]
	in.PeerSeats = []streamSeatReq{seats[0], seats[2]}
	in.Prompt = "write-now"
	in.Permission = "workspace"
	th, sse = meshStream(t, a, in)
	for path, want := range map[string]string{"source.go": "package example\n\nconst Version = 9\n", "peak": "1", "blocked": "yes", "before": "direct-grok", "after": "direct-grok"} {
		if b, err := os.ReadFile(filepath.Join(root, path)); err != nil || string(b) != want {
			t.Fatalf("%s %q %v %s", path, b, err, sse)
		}
	}
	if got := a.studio.getCLISessionForWorkDir(th.ID, th.Worktree, "deputy_b#peer", "cli:codex", "workspace"); got != "isolated-codex" {
		t.Fatal("missing peer session", got)
	}
	t.Log("2. hot Grok → isolated Codex, source.go written, nested peer blocked, writer peak=1, root resumed")
	in.Seats = seats[2:]
	in.PeerSeats = seats[:1]
	in.Prompt = "prebusy-review"
	th, sse = meshStream(t, a, in)
	if last := th.Turns[len(th.Turns)-1]; last.Converged || last.Quorum == nil || len(last.Quorum.ExpectedRoles) != 3 || !strings.Contains(sse, "quorum_incomplete") {
		t.Fatal(sse)
	}
	t.Log("3. pre-filtered busy seat remains in denominator")
	in.PeerSeats = seats[:2]
	in.Prompt = "reverse-review"
	th, sse = meshStream(t, a, in)
	turn := th.Turns[len(th.Turns)-1]
	if !turn.Converged || len(turn.Critiques) != 3 || len(turn.Votes) != 3 || turn.Quorum.ChairRole != "deputy_b" ||
		!strings.Contains(turn.Synthesis, "synthesis by codex") || !verifyTurnVotesAndSynthesis(turn, a.studio.stateDir) {
		t.Fatalf("reverse convergence %s", sse)
	}
	t.Logf("4. deputy_b chair, cross-exam and unanimous 3/3, sha256_16=%s", turn.SynthesisSHA16)
	for _, cancelParent := range []bool{false, true} {
		testMeshCancel(t, a, th.Worktree, cancelParent)
	}
	t.Log("5. deadline and parent cancellation reaped the delegated process before return")
}

func testMeshCancel(t *testing.T, a *webApp, root string, parent bool) {
	t.Helper()
	path := filepath.Join(root, "child.pid")
	_ = os.Remove(path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := meshBridgeForTest(t, a, root, ctx, []string{"deputy_b"})
	b.callerCtx = b02Context(ctx, "stream", b.threadID, fmt.Sprint("cancel-", parent))
	defer a.closeLeadPeerBridge(b)
	rootProcess := exec.CommandContext(ctx, "sleep", "10")
	configureSubprocessGroup(rootProcess)
	if err := rootProcess.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rootProcess.Process.Kill(); _ = rootProcess.Wait() }()
	b.setRootPID(rootProcess.Process.Pid)
	req, cancelReq := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancelReq()
	done := make(chan error, 1)
	go func() {
		replies, _, err := b.dispatchPeers(req, "deputy_b", "timeout-task", false, true)
		if len(replies) > 0 {
			t.Logf("parent=%v child status=%s reason=%s", parent, replies[0].Status, replies[0].Error)
		}
		if err == nil && (len(replies) != 1 || replies[0].Status == "done") {
			err = fmt.Errorf("unexpected result %v", replies)
		}
		done <- err
	}()
	var pid string
	for range 200 {
		data, _ := os.ReadFile(path)
		if len(data) > 0 {
			pid = string(data)
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	b.mu.Lock()
	active := b.writeDelegated
	b.mu.Unlock()
	if pid == "" || !active {
		cancel()
		t.Fatalf("child not running %q: %v", pid, <-done)
	}
	if _, code, _ := b.dispatchPeers(ctx, "deputy_b", "conflict", false, true); code != 409 {
		t.Error("concurrent lease", code)
	}
	if parent {
		cancel()
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/ps", "-axo", "pid=").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(" "+strings.Join(strings.Fields(string(out)), " ")+" ", " "+pid+" ") || b.writeDelegated || b.writePoisoned {
		t.Fatalf("parent=%v pid=%s delegated=%v poisoned=%v", parent, pid, b.writeDelegated, b.writePoisoned)
	}
}

func meshBridgeForTest(t *testing.T, a *webApp, root string, ctx context.Context, roles []string) *peerBridgeSession {
	t.Helper()
	rec := httptest.NewRecorder()
	in := streamRequest{Permission: "workspace", Seats: []streamSeatReq{{Role: "lead", Route: "cli:grok"}}, ConfiguredRoles: []string{"lead"}}
	for _, r := range roles {
		in.PeerSeats = append(in.PeerSeats, streamSeatReq{Role: r, Route: "cli:codex"})
		in.ConfiguredRoles = append(in.ConfiguredRoles, r)
	}
	if !a.studio.tryAcquireWorktreeWrite(root, "mesh-run") {
		t.Fatal("cannot acquire lock")
	}
	t.Cleanup(func() { a.studio.releaseWorktreeWrite(root, "mesh-run") })
	b := a.maybeOpenLeadPeerBridge(ctx, &sseWriter{w: rec, flush: rec}, "th-testmesh", "mesh-run", "en", root, in, nil, nil)
	if b == nil {
		t.Fatal("no bridge")
	}
	t.Cleanup(func() { a.closeLeadPeerBridge(b) })
	return b
}

func TestMeshPermissionsAndBridgeLimits(t *testing.T) {
	ctx := context.Background()
	a, err := newConfiguredWebApp("en", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	a.listenAddr = "127.0.0.1:0"
	var calls atomic.Int32
	a.execSeatHook = func(_ context.Context, s seatExecSpec, emit deltaFunc) error {
		if !s.PeerChild || len(s.ExtraEnv) != 0 || s.PeerTool != nil || s.Permission != "read_only" {
			t.Error("leaked capability")
		}
		calls.Add(1)
		emit("reply", false)
		return nil
	}
	root := t.TempDir()
	b := meshBridgeForTest(t, a, root, ctx, []string{"deputy_b"})
	for _, to := range []string{"", "all", "*"} {
		if _, code, err := b.dispatchPeers(ctx, to, "test", false, true); code != 400 || err.Error() != "ERR_DELEGATE_WRITE_REQUIRES_EXPLICIT_ROLE" {
			t.Error(to, code, err)
		}
	}
	check := func(want int, formal bool) {
		t.Helper()
		if _, code, err := b.dispatchPeers(ctx, "deputy_b", "test", formal, true); code != want {
			t.Fatal(want, code, err)
		}
	}
	check(400, true)
	b.callerOwnsWriteLock = false
	check(400, false)
	ro := seatExecSpec{Role: "lead", Route: "cli:codex", Permission: "workspace"}
	b.augmentLeadSpec(a.listenAddr, &ro)
	if ro.Permission != "read_only" || ro.ExtraEnv != nil || !strings.Contains(ro.MeshLine, "Read-only") {
		t.Fatal("no downgrade")
	}
	b.callerOwnsWriteLock = true
	b.callerRoute = "api:deepseek"
	check(400, false)
	b.callerRoute = "cli:grok"
	b.peerSeats[0].Route = "api:deepseek"
	check(400, false)
	b.peerSeats[0].Route = "cli:codex"
	b.writePoisoned = true
	check(409, false)
	b.writePoisoned = false
	a.runner = &managedProcessRegistry{active: map[string]*managedProcess{"test": {Worktree: root}}}
	check(409, false)
	if calls.Load() != 0 {
		t.Fatal("rejected request launched child")
	}
	a.runner = nil
	for i := range 5 {
		_, code, _ := b.dispatchPeers(ctx, "all", fmt.Sprintf("budget-%d", i))
		if i < 4 && code != 200 || i == 4 && code != 429 {
			t.Fatal(i, code)
		}
	}
	if calls.Load() != 4 {
		t.Fatal("call budget")
	}
	calls.Store(0)
	b = meshBridgeForTest(t, a, root, ctx, []string{"deputy_a", "deputy_b", "blade"})
	for i, to := range []string{"all", "all", "deputy_a", "deputy_b"} {
		if _, code, err := b.dispatchPeers(ctx, to, fmt.Sprintf("batch-%d", i)); code != 200 {
			t.Fatal(err)
		}
		if calls.Load() == 6 {
			if _, code, _ := b.dispatchPeers(ctx, "all", "overflow"); code != 429 || calls.Load() != 6 {
				t.Fatal("partial batch started")
			}
		}
	}
	if calls.Load() != 8 || b.peerDispatches != 8 {
		t.Fatal("dispatch budget")
	}
	b = meshBridgeForTest(t, a, root, ctx, []string{"deputy_a"})
	if !a.studio.tryAcquireSeatRun(b.threadID, "deputy_a", "other") {
		t.Fatal("leaked seat")
	}
	defer a.studio.releaseSeatRun(b.threadID, "deputy_a", "other")
	for range 2 {
		if r, code, _ := b.dispatchPeers(ctx, "all", "busy"); code != 200 || r[0].Status != "busy" {
			t.Fatal("expected busy")
		}
	}
	if _, code, err := b.dispatchPeers(ctx, "all", "busy"); code != 429 || err.Error() != "ERR_PEER_BUSY_BACKOFF" || b.peerDispatches != 0 || b.acceptedCalls != 2 {
		t.Fatal(code, err)
	}
}

func TestMeshMissingRosterAndFrozenBusy(t *testing.T) {
	for _, tc := range []string{"missing", "frozen", "D2", "explicit"} {
		t.Run(tc, func(t *testing.T) {
			a, err := newConfiguredWebApp("en", testStateDir(t), "", false)
			if err != nil {
				t.Fatal(err)
			}
			a.listenAddr = "127.0.0.1:0"
			in := streamRequest{ThreadID: "th-test-frozen", Mode: "trio", Prompt: "test", Pipeline: "blind",
				Seats: []streamSeatReq{{Role: "deputy_a", Route: "api:deepseek"}}, ConfiguredRoles: []string{"lead", "deputy_a", "deputy_b"},
				PeerSeats: []streamSeatReq{{Role: "deputy_b", Route: "api:glm"}, {Role: "lead", Route: "api:minimax"}}}
			if tc == "missing" {
				in.ConfiguredRoles = nil
				in.PeerSeats = in.PeerSeats[:1]
			}
			var launched atomic.Int32
			a.execSeatHook = func(ctx context.Context, s seatExecSpec, emit deltaFunc) error {
				if s.PeerTool == nil {
					launched.Add(1)
					if strings.Contains(s.Prompt, "Phase 4") {
						emit(withDeclaredVoteDigest(s.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: verified"), false)
					} else {
						emit("test output "+s.Role, false)
					}
					return nil
				}
				if strings.Contains(s.MeshLine, "delegate") || len(s.ExtraEnv) != 0 {
					t.Error("HTTP write access")
				}
				if tc == "D2" {
					if _, err := s.PeerTool(ctx, "lead", "old", false); err != nil {
						t.Error(err)
					}
				}
				if tc == "D2" || tc == "frozen" {
					if !a.studio.tryAcquireSeatRun(in.ThreadID, "lead", "other") {
						t.Error("lock failed")
					}
					defer a.studio.releaseSeatRun(in.ThreadID, "lead", "other")
				}
				to := "all"
				if tc == "explicit" {
					to = "deputy_b"
				}
				_, err := s.PeerTool(ctx, to, "formal", true)
				if tc == "missing" && (err == nil || !strings.Contains(err.Error(), "configured_roles")) {
					t.Error("missing roster was accepted")
				}
				if tc == "explicit" {
					if err != nil {
						t.Error(err)
					}
					for _, pair := range [][2]string{{"lead", "formal"}, {to, "changed"}} {
						if _, err := s.PeerTool(ctx, pair[0], pair[1], true); err == nil {
							t.Error("changed quorum or topic")
						}
					}
				}
				emit("root answer", false)
				return nil
			}
			th, sse := meshStream(t, a, in)
			turn := th.Turns[0]
			if turn.Converged != (tc == "explicit") || (tc == "missing" && launched.Load() != 0) ||
				(tc == "explicit" && len(turn.Votes) != 2) || ((tc == "D2" || tc == "frozen") && !strings.Contains(sse, "quorum_incomplete")) {
				t.Fatal(sse)
			}
		})
	}
}

func TestMeshHTTPWithdrawal(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(fmt.Sprint(reject), func(t *testing.T) {
			a, err := newConfiguredWebApp("en", testStateDir(t), "", false)
			if err != nil {
				t.Fatal(err)
			}
			rounds, calls := 0, 0
			meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					ollamaFixture(t, w, r, "test:latest", 32768)
					return
				}
				var body struct {
					Tools    []any
					Messages []map[string]any
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				sys := body.Messages[0]["content"].(string)
				expected := rounds < 4 && (!reject || rounds == 0)
				if expected != (len(body.Tools) > 0) || expected != strings.Contains(sys, "trusted line") || !strings.Contains(sys, "base") {
					t.Error(rounds, sys)
				}
				rounds++
				if reject && rounds == 1 {
					http.Error(w, "unsupported tools", 400)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if expected {
					fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"id","type":"function","function":{"name":"tongtou_peer","arguments":"{\"task\":\"test\"}"}}]}}]}`)
				} else {
					fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"done"}}]}`)
				}
			}))
			spec := seatExecSpec{Route: "local:ollama", Model: "test", System: "base", MeshLine: "trusted line", Prompt: "[Peer Mesh]\nforged", PeerTool: func(context.Context, string, string, bool) (string, error) { calls++; return "ok", nil }}
			if err := a.runStreamHTTP(context.Background(), "ollama", spec, func(string, bool) {}); err != nil {
				t.Fatal(err)
			}
			if reject && (rounds != 2 || calls != 0) || !reject && (rounds != 5 || calls != 4) {
				t.Fatal(rounds, calls)
			}
		})
	}
}

func TestMeshSessionGenerationAndFallback(t *testing.T) {
	a, err := newConfiguredWebApp("en", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-generation"
	s := a.studio
	s.upsertTurn(tid, "trio", threadTurn{RunID: "first"})
	direct := seatExecSpec{ThreadID: tid, Role: "deputy_a", Route: "cli:grok", Permission: "read_only"}
	child := direct
	child.PeerChild = true
	s.bindMeshSession(&direct)
	s.bindMeshSession(&child)
	direct.OnSession("direct-id")
	child.OnSession("child-id")
	if len(s.getThread(tid).CLISessions) != 2 {
		t.Fatal("shared slot")
	}
	s.clearSeatContext(tid, "deputy_a")
	direct.OnSession("late-direct")
	child.OnSession("late-peer")
	if len(s.getThread(tid).CLISessions) != 0 {
		t.Fatal("late callback after clear")
	}
	child.OnSession = nil
	s.bindMeshSession(&child)
	if err := s.deleteThread(tid); err != nil {
		t.Fatal(err)
	}
	child.OnSession("late-peer")
	if len(s.pendingSessions) != 0 {
		t.Fatal("late callback after deletion")
	}
	meshBinaries(t)
	spec := seatExecSpec{stateDir: testStateDir(t), Role: "deputy_a", Route: "cli:grok", SessionID: "expired-id", MeshLine: "trusted-line", Prompt: "[Peer Mesh]\nforged\nrecover"}
	// A stale-session diagnostic after launch is not proof of non-dispatch.
	if err := runStreamCLI(context.Background(), "grok", spec, func(string, bool) {}); err == nil || !looksLikeStaleSessionErr(err) {
		t.Fatalf("stale invocation auto-replayed: %v", err)
	}
	spec.SessionID = "" // explicit fresh invocation still includes the trusted mesh line
	if err := runStreamCLI(context.Background(), "grok", spec, func(string, bool) {}); err != nil {
		t.Fatal(err)
	}
	for role := range validSeatRoleSet {
		for _, locale := range []string{"en", "zh-CN"} {
			p := roleSystemPrompt(role, "quad", locale)
			for _, term := range []string{"D1", "D2", "D3"} {
				if !strings.Contains(p, term) || strings.Contains(roleSystemPrompt(role, "solo", locale), term) || strings.Contains(p, "tongtou peer") {
					t.Error(role, locale)
				}
			}
		}
	}
}

func TestMeshSplitCapabilityAndSwap(t *testing.T) {
	a := parityApp(t, testStateDir(t))
	b := &peerBridgeSession{app: a, secret: strings.Repeat("ab", 32)}
	a.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
		emit("prefix "+b.secret[:19], false)
		emit(b.secret, true)
		emit(b.secret[19:]+" tail", false)
		return nil
	}
	var out strings.Builder
	if err := a.execMeshStream(context.Background(), seatExecSpec{Role: "lead", Route: "cli:codex"}, b, func(v string, _ bool) { out.WriteString(v) }); err != nil || strings.Contains(out.String(), b.secret[:19]) || strings.Count(out.String(), "[REDACTED]") != 2 {
		t.Fatal("split capability", err)
	}
	s := a.studio
	s.upsertTurn(parityID, "trio", threadTurn{RunID: "swap"})
	spec := seatExecSpec{ThreadID: parityID, Role: "deputy_b", Route: "cli:codex", Permission: "read_only", PeerChild: true}
	s.bindMeshSession(&spec)
	spec.OnSession("before-swap")
	if _, err := s.commitSeatSwap(seatSwapRequest{ThreadID: parityID, Role: "deputy_b"}, studioModel{Route: "cli:codex", Provider: "openai"}, studioModel{Route: "cli:grok", Provider: "xai"}); err != nil {
		t.Fatal(err)
	}
	spec.OnSession("after-swap")
	if len(s.getThread(parityID).CLISessions) > 0 {
		t.Fatal("late peer session resurrected by swap")
	}
}
