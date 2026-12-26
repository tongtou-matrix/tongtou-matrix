package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestPeerStructuredBlindToCrossExam(t *testing.T) {
	a := parityApp(t, testStateDir(t))
	var released atomic.Bool
	a.execSeatHook = func(ctx context.Context, s seatExecSpec, emit deltaFunc) error {
		if s.peer == nil {
			if strings.Contains(s.Prompt, "Phase 4") {
				emit(withDeclaredVoteDigest(s.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: verified"), false)
			} else {
				emit("agreed synthesis", false)
			}
			return nil
		}
		if s.PeerTool != nil || len(s.ExtraEnv) > 0 || !strings.Contains(s.MeshLine+s.System, peerPrefix) {
			t.Error("wrong capability")
		}
		switch {
		case strings.Contains(s.Prompt, "[Untrusted local peer_read result]"):
			visible := strings.Contains(s.Prompt, "sealed-value")
			if visible != s.peerRound.unsealed {
				t.Error("incorrect blind visibility")
			}
			if visible {
				released.Store(true)
			}
			emit("independent check", false)
		case s.Role == "deputy_a":
			emit("TONGTOU_", false)
			emit("PEER_CALL peer_read {}", false)
		case s.peerRound.unsealed || strings.Contains(s.Prompt, "[Untrusted local peer_send result]"):
			emit("complete analysis", false)
		default:
			emit(peerPrefix+`peer_send {"to":"*","kind":"vote","body":"sealed-value","data_class":"P2"}`, false)
		}
		return nil
	}
	in := streamRequest{ThreadID: parityID, Prompt: "review", Mode: "dual", Pipeline: "converge", Locale: "en",
		Seats: []streamSeatReq{{Role: "lead", Route: "cli:agy"}, {Role: "deputy_a", Route: "api:deepseek"}}}
	th, events := meshStream(t, a, in)
	if !released.Load() || !th.Turns[0].Converged || strings.Contains(events, "sealed-value") || strings.Contains(events, peerPrefix) {
		t.Fatalf("release=%v, convergence=%v, events %.1200s", released.Load(), th.Turns[0].Converged, events)
	}
}

func TestPeerStructuredHTTP(t *testing.T) {
	p := peerTestRound(t)
	reader := bindTestPeer(t, p, "deputy_a")
	sender := bindTestPeer(t, p, "lead")
	peerCall(t, sender, "peer_send", protocol.PeerSend{To: "*", Kind: "critique", Body: "withheld", DataClass: "P2"})
	calls := 0
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			ollamaFixture(t, w, r, "test:latest", 32768)
			return
		}
		var wire struct {
			Messages []chatMessage
			Tools    []any
		}
		if json.NewDecoder(r.Body).Decode(&wire) != nil || len(wire.Messages) < 2 || len(wire.Tools) != 0 {
			t.Error("wire")
			return
		}
		sys := wire.Messages[0].Content
		task := wire.Messages[len(wire.Messages)-1].Content
		if !strings.Contains(sys, peerPrefix) || strings.Contains(sys, "tongtou_peer") || strings.Contains(task, "withheld") {
			t.Error("peer prompt or privacy")
		}
		answer := peerPrefix + "peer_roster {}"
		switch calls {
		case 1:
			if !strings.Contains(task, reader.instance) || !strings.Contains(task, `"blind_phase":true`) {
				t.Error("caller missing")
			}
			answer = peerPrefix + "peer_read {}"
		case 2:
			if !strings.Contains(task, `"messages":[]`) {
				t.Error("blind read")
			}
			answer = "final result"
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, answer)
	}))
	spec := seatExecSpec{peerRound: p, ThreadID: p.thread, Role: reader.seat, Route: "local:ollama", Model: "test", System: "review", Prompt: "check"}
	var final strings.Builder
	err := p.app.execSeatStream(reader.live, spec, func(s string, reason bool) {
		if !reason {
			final.WriteString(s)
		}
	})
	if err != nil || calls != 3 || final.String() != "final result" {
		t.Fatal(err, calls, final.String())
	}
}

func TestPeerResponseRefusals(t *testing.T) {
	for _, args := range []string{
		`{"to":"*","kind":"vote","body":"ok","data_class":"P3"}`,
		`{"to":"*","kind":"vote","body":"ok","data_class":"P2","seat":"lead"}`,
		`{"to":"*","kind":"vote","body":"ok","data_class":"P2","epoch":2}`,
		`{"to":"unknown","kind":"vote","body":"ok","data_class":"P2"}`,
		`{"to":"lead","kind":"vote","body":"ok","data_class":"P2"}`,
		`{"to":"*","kind":"vote","body":"ok","data_class":"P2"} {}`,
		`{"to":"*","kind":"vote","body":"/home/alice/file","data_class":"P2"}`,
		strings.Repeat(" ", ipc.MaxMCPFrameBytes) + "{}",
	} {
		p := peerTestRound(t)
		b := bindTestPeer(t, p, "lead")
		p.app.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
			emit(peerPrefix+"peer_send "+args, false)
			return nil
		}
		s := seatExecSpec{peerRound: p, Role: b.seat, ThreadID: p.thread, Route: "cli:agy", Prompt: "review"}
		if err := p.app.execSeatStream(b.live, s, func(string, bool) {}); err == nil {
			t.Fatal("accepted untrusted response")
		}
		if len(peerReadPage(t, b, 0).Messages) != 0 {
			t.Fatal("unexpected effect")
		}
	}
}

func TestPeerPageReplayAndBatchScope(t *testing.T) {
	p := peerTestRound(t)
	a, b := bindTestPeer(t, p, "lead"), bindTestPeer(t, p, "deputy_a")
	peerCall(t, a, "peer_send", protocol.PeerSend{To: "*", Kind: "vote", Summary: "hidden", DataClass: "P0"})
	body := strings.Repeat("文", 45000)
	for range 2 {
		peerCall(t, b, "peer_send", protocol.PeerSend{To: "*", Kind: "proposal", Body: body, DataClass: "P2"})
	}
	first := peerReadPage(t, b, 0)
	next := peerReadPage(t, b, first.Cursor)
	if !first.More || next.More || len(first.Messages) != 1 || len(next.Messages) != 1 || first.Cursor >= next.Cursor ||
		next.Messages[0].Body != body {
		t.Fatal("blind pagination stalled")
	}
	open := p.app.newPeerRound(p.thread, p.task, p.batch, p.roles)
	open.unsealed = true
	after := peerReadPage(t, bindTestPeer(t, open, b.seat), next.Cursor)
	if !after.More || len(after.Messages) != 2 || after.Messages[0].Summary != "hidden" {
		t.Fatal("lost withheld vote")
	}
	fresh := p.app.newPeerRound(p.thread, p.task, "next", p.roles)
	fresh.unsealed = true
	if len(peerReadPage(t, bindTestPeer(t, fresh, b.seat), 0).Messages) != 0 {
		t.Fatal("other batch visible")
	}
}

func TestPeerFormalCallerOnlySeesStatus(t *testing.T) {
	p := peerTestRound(t)
	a := p.app
	a.listenAddr = "127.0.0.1:0"
	a.execSeatHook = func(ctx context.Context, s seatExecSpec, emit deltaFunc) error {
		if s.PeerTool != nil {
			result, err := s.PeerTool(ctx, "all", "neutral brief", true)
			if err != nil || strings.Contains(result, "secret draft") || !strings.Contains(result, "withheld") {
				t.Error("formal draft returned to caller", err)
			}
			if _, err = s.PeerTool(ctx, "all", "repeat", false); err == nil {
				t.Error("consult during blind")
			}
			emit("independent root", false)
		} else if s.peer != nil && !s.peerRound.unsealed {
			emit("secret draft", false)
		} else {
			emit("check complete", false)
		}
		return nil
	}
	in := streamRequest{ThreadID: parityID, Mode: "dual", Prompt: "review", Pipeline: "blind", ConfiguredRoles: []string{"lead", "deputy_a"},
		Seats: []streamSeatReq{{Role: "lead", Route: "api:deepseek"}}, PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "cli:agy"}}}
	th, _ := meshStream(t, a, in)
	if len(th.Turns[0].Seats) != 2 || th.Turns[0].Seats[1].Output != "secret draft" {
		t.Fatal("host lost draft")
	}
}
