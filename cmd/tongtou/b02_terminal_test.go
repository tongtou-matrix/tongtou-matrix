package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func b02TerminalReplay(t *testing.T, dir, session string) transcript.WALReplayResult {
	t.Helper()
	root, err := b02Directory(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	key, err := b02Key(root)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	rep := transcript.ReplayRecoveryWALForSession(b02Path(root, session), key, session, 0)
	if rep.AntiRollbackFailed || rep.TailTruncated {
		t.Fatalf("replay: %s", rep.Diagnostic)
	}
	return rep
}

func b02FakeTrio(t *testing.T, dir, sid string, keys *int) trioSendDeps {
	t.Helper()
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	const role = "deputy_a"
	plan := trioPlan{Session: sid, Worktree: dir, Panes: []trioPanePlan{{Role: role, CLI: "agy"}}}
	if err := saveTrioManifestWithState(dir, plan, map[string]string{role: "%2"}); err != nil {
		t.Fatal(err)
	}
	staged := ""
	runner := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "display-message":
			return "%2|22|agy|" + sid + "|" + role + "|" + dir, nil
		case "capture-pane":
			return "initial\n› " + staged, nil
		case "load-buffer":
			*keys++
			staged = readTrioPaste(t, args)
		case "send-keys":
			*keys++
			if args[len(args)-1] == "Enter" {
				staged = ""
			} else {
				staged = args[len(args)-1]
			}
		}
		return "", nil
	}
	return trioSendDeps{runner: runner, lister: mockFGProcList(procEntry{PID: 22, Stat: "S+", Comm: "agy", Args: "agy"}), commandID: "round1"}
}

func TestB02TrioDispatchCheckpoints(t *testing.T) {
	for _, mode := range []string{"send", "reset", "launcher"} {
		for n := 1; n <= 3; n++ {
			t.Run(fmt.Sprintf("%s-%d", mode, n), func(t *testing.T) {
				dir, sid := testStateDir(t), "tt-checkpoints"
				keys := 0
				deps := b02FakeTrio(t, dir, sid, &keys)
				caller, msg := callerPeerSeat, "prompt"
				if mode == "launcher" {
					caller = callerLauncher
					deps.brief = "brief contents"
				}
				if mode == "reset" {
					msg = ""
				}
				send := func() error { return sendTrioDispatch(dir, sid, "deputy_a", msg, mode == "reset", deps, caller, nil) }
				restore := b02Fault(t, n)
				err := send()
				restore()
				if !errors.Is(err, errB02Fault) || (n < 3 && keys != 0) || (n == 3 && keys == 0) {
					t.Fatalf("keys=%d err=%v", keys, err)
				}
				if n == 1 {
					return
				}
				rep := b02TerminalReplay(t, dir, sid)
				if n == 2 && rep.State != protocol.RecoveryPending || n == 3 && rep.State != protocol.RecoveryUnknown {
					t.Fatalf("state=%v", rep.State)
				}
				before := keys
				if err := send(); err == nil || keys != before {
					t.Fatalf("repeated dispatch: %v keys=%d", err, keys)
				}
			})
		}
	}
}

func TestB02TrioCorrelatedReplyOnlyAddsEvidence(t *testing.T) {
	dir, sid := testStateDir(t), "tt-reply-evidence"
	keys := 0
	deps := b02FakeTrio(t, dir, sid, &keys)
	cursor := &trioReplyCursor{wait: true}
	if err := sendTrioDispatch(dir, sid, "deputy_a", "prompt", false, deps, callerPeerSeat, cursor); err != nil {
		t.Fatal(err)
	}
	before := keys
	rep := b02TerminalReplay(t, dir, sid)
	if rep.State != protocol.RecoveryUnknown || rep.LastSeq != 3 {
		t.Fatalf("transport sealed: %+v", rep)
	}
	e, ok := mintBusEnvelope(sid, "collab", "deputy_a", "lead", "proposal", "completed")
	if !ok {
		t.Fatal("cannot mint reply")
	}
	e.ArtifactRef = "reply_to:" + cursor.dispatchID
	if _, err := appendBusEnvelope(cursor.path, e); err != nil {
		t.Fatal(err)
	}
	if out, err := cursor.await(time.Second); err != nil || out != "completed" {
		t.Fatalf("reply=%q err=%v", out, err)
	}
	rep = b02TerminalReplay(t, dir, sid)
	if rep.State != protocol.RecoveryUnknown || rep.LastSeq != 4 || rep.Records[3].Phase != protocol.PhaseLateEvidence || keys != before {
		t.Fatalf("evidence state %+v", rep)
	}
}

func TestB02PeerCLICheckpoints(t *testing.T) {
	for n := 0; n <= 3; n++ {
		t.Run(fmt.Sprintf("sync-%d", n), func(t *testing.T) {
			dir, sid := testStateDir(t), "peer-bridge"
			t.Setenv("TONGTOU_PEER_STATE_DIR", dir)
			t.Setenv("TONGTOU_PEER_SESSION", sid)
			t.Setenv("TONGTOU_PEER_URL", "http://127.0.0.1:17788")
			t.Setenv("TONGTOU_PEER_CAP", strings.Repeat("a", 64))
			calls := 0
			meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				rep := b02TerminalReplay(t, dir, sid)
				if rep.LastSeq != 2 || rep.Records[1].Phase != protocol.PhaseDispatchStarted {
					t.Fatal("missing start")
				}
				fmt.Fprintln(w, `{"ok":true,"replies":[{"role":"deputy_a","status":"done","output":"complete"}]}`)
			}))
			send := func() error { return runPeerCLI([]string{"--to", "deputy_a", "prompt"}) }
			restore := b02Fault(t, n)
			err := send()
			restore()
			if n == 0 && err != nil || n != 0 && !errors.Is(err, errB02Fault) {
				t.Fatal(err)
			}
			if (n == 1 || n == 2) && calls != 0 {
				t.Fatal("early HTTP call")
			}
			if n == 1 {
				return
			}
			rep := b02TerminalReplay(t, dir, sid)
			if n == 0 && rep.State != protocol.RecoveryClean || n == 3 && rep.State != protocol.RecoveryUnknown {
				t.Fatalf("%+v", rep)
			}
			before := calls
			if err := send(); !errors.Is(err, errB02Duplicate) || calls != before {
				t.Fatalf("resent HTTP: %v calls=%d", err, calls)
			}
		})
	}
}

func TestB02WatchRetryBeforeStartOnly(t *testing.T) {
	dir, sid := testStateDir(t), "tt-restart"
	calls := 0
	w := &trioWatchdog{Session: sid, StateDir: dir, Runner: func(string, ...string) (string, error) { calls++; return "", nil }}
	restart := func() error {
		return w.b02Restart("tmux", trioPaneManifest{Role: "lead"}, seatLiveProbe{PaneID: "%1", PanePID: 10}, "command", 1)
	}
	restore := b02Fault(t, 2)
	err := restart()
	restore()
	if !errors.Is(err, errB02Fault) || calls != 0 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	if err := restart(); err != nil || calls != 2 {
		t.Fatalf("retry calls=%d err=%v", calls, err)
	}
	if err := restart(); !errors.Is(err, errB02Duplicate) || calls != 2 {
		t.Fatalf("duplicate calls=%d err=%v", calls, err)
	}
	if rep := b02TerminalReplay(t, dir, sid); rep.State != protocol.RecoveryUnknown {
		t.Fatalf("restart sealed: %+v", rep)
	}
}

func TestB02TrioRestartOnlyAppendsNewCorrelatedEvidence(t *testing.T) {
	dir, sid := testStateDir(t), "tt-reconcile"
	keys := 0
	deps := b02FakeTrio(t, dir, sid, &keys)
	if err := b02ReconcileTrio(dir, sid); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, b02Folder)); !os.IsNotExist(err) {
		t.Fatalf("empty recovery created a WAL: %v", err)
	}
	dispatch := b02TrioID(sid, "lead", "deputy_a", "prompt", false, deps)
	path, err := resolveBusFile(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	reply := func(from, body string) {
		e, ok := mintBusEnvelope(sid, "collab", from, "lead", "proposal", body)
		if !ok {
			t.Fatal("invalid reply")
		}
		e.ArtifactRef = "reply_to:" + dispatch
		if _, err := appendBusEnvelope(path, e); err != nil {
			t.Fatal(err)
		}
	}
	reply("deputy_a", "stale")
	if err := sendTrioDispatch(dir, sid, "deputy_a", "prompt", false, deps, callerPeerSeat, nil); err != nil {
		t.Fatal(err)
	}
	before := keys
	reply("deputy_b", "wrong sender")
	reply("deputy_a", "ACK")
	if err := b02ReconcileTrio(dir, sid); err != nil {
		t.Fatal(err)
	}
	if rep := b02TerminalReplay(t, dir, sid); rep.LastSeq != 3 {
		t.Fatal("accepted stale or unrelated evidence")
	}
	reply("deputy_a", "verified reply")
	for i := 0; i < 2; i++ {
		if _, err := recoverPendingDispatches(dir, sid, nil); err != nil {
			t.Fatal(err)
		}
	}
	rep := b02TerminalReplay(t, dir, sid)
	if rep.LastSeq != 4 || rep.State != protocol.RecoveryUnknown || rep.Records[3].ResultDigest != digestHex([]byte("verified reply")) || keys != before {
		t.Fatalf("restart evidence was lost or duplicated: %+v", rep)
	}
}
