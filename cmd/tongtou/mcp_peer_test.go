package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func peerTestRound(t *testing.T) *peerRound {
	t.Helper()
	a := parityApp(t, testStateDir(t))
	return a.newPeerRound(parityID, "run-peer", "batch", []string{"lead", "deputy_a", "deputy_b"})
}

func bindTestPeer(t *testing.T, p *peerRound, role string) *peerBinding {
	t.Helper()
	ctx, cancel := p.app.beginSeat(t.Context(), p.task, "exec-"+role, role, "cli:codex")
	t.Cleanup(func() { p.app.endSeat(ctx, nil); cancel() })
	b, err := p.bind(ctx, seatExecSpec{ThreadID: p.thread, Role: role})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func peerCall(t *testing.T, b *peerBinding, name string, args any) []byte {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	result, err := b.server.CallPeer(t.Context(), name, raw)
	if err != nil {
		t.Fatal(name, err)
	}
	return result
}

func peerReadPage(t *testing.T, b *peerBinding, after int) peerPage {
	t.Helper()
	var page peerPage
	if err := json.Unmarshal(peerCall(t, b, "peer_read", map[string]int{"cursor": after}), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestMCPPeerBlindBus(t *testing.T) {
	p := peerTestRound(t)
	a, b := bindTestPeer(t, p, "lead"), bindTestPeer(t, p, "deputy_a")
	text := strings.Repeat("完整无损\r\n", 1200) + " last byte \n"
	in := protocol.PeerSend{To: "all", Kind: "critique", Body: text, DataClass: "P2", Summary: "private draft", InReplyTo: "env-abcd"}
	peerCall(t, a, "peer_send", in)
	// A lead's self-declared brief must not confer host authority.
	peerCall(t, a, "peer_send", protocol.PeerSend{To: "deputy_b", Kind: "brief", Summary: "direct only", DataClass: "P0"})
	if page := peerReadPage(t, b, 0); len(page.Messages) != 0 || page.Cursor != 0 {
		t.Fatal("blind leak")
	}
	if page := peerReadPage(t, a, 0); len(page.Messages) != 2 || page.Messages[0].Body != text {
		t.Fatal("self read")
	}
	peerCall(t, b, "peer_send", protocol.PeerSend{To: "lead", Kind: "vote", Summary: "own", DataClass: "P1"})
	self := peerReadPage(t, b, 0)
	if len(self.Messages) != 1 || self.Messages[0].From != b.seat || self.Cursor != blindCursorBase+3 {
		t.Fatal("blind cursor skipped withheld record")
	}
	path, _, err := p.ledger()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("private draft")) || bytes.Contains(raw, []byte("完整")) {
		t.Fatal("disk leak", err)
	}
	open := p.app.crossExamPeers(t.Context(), p.thread, p.task, []threadSeatTurn{{Role: "deputy_b", ConvergeBatchID: p.batch}, {Role: "lead"}, {Role: "deputy_a"}})
	reader := bindTestPeer(t, open, b.seat)
	got := peerReadPage(t, reader, self.Cursor)
	if len(got.Messages) != 2 || got.Cursor != 3 || got.Messages[0].From != "lead" || got.Messages[0].Body != text ||
		got.Messages[0].InReplyTo != in.InReplyTo || got.Messages[0].Summary != in.Summary {
		t.Fatal("loss or routing error")
	}
	if len(peerReadPage(t, b, 0).Messages) != 1 {
		t.Fatal("old blind transport gained privileges")
	}
	if len(peerReadPage(t, reader, 3).Messages) != 0 {
		t.Fatal("duplicate page")
	}
	changed := bytes.Replace(raw, []byte(`"from_seat":"lead"`), []byte(`"from_seat":"deputy_a"`), 1)
	if err = os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = reader.server.CallPeer(t.Context(), "peer_read", nil); err == nil {
		t.Fatal("tampered route accepted")
	}
}

func TestPeerTransportRevocation(t *testing.T) {
	for _, variant := range []string{"clear", "swap", "done", "instance", "task", "seat", "cancel"} {
		t.Run(variant, func(t *testing.T) {
			p := peerTestRound(t)
			b := bindTestPeer(t, p, "lead")
			if _, err := p.bind(b.live, seatExecSpec{ThreadID: p.thread, Role: "deputy_a"}); err == nil {
				t.Fatal("seat mismatch")
			}
			if _, err := p.bind(t.Context(), seatExecSpec{ThreadID: p.thread, Role: b.seat}); err == nil {
				t.Fatal("unregistered")
			}
			s := p.app.studio
			switch variant {
			case "clear":
				s.mu.Lock()
				s.bumpClearSeqLocked(p.thread, b.seat)
				s.mu.Unlock()
			case "swap":
				s.mu.Lock()
				s.invalidateSessionCallbacks(p.thread, b.seat)
				s.mu.Unlock()
			case "done":
				p.app.endSeat(b.live, nil)
			case "instance":
				b.instance = "other"
			case "task":
				p.task = "other"
			case "seat":
				b.seat = "deputy_a"
			case "cancel":
				currentExecution(b.live).cancel()
			}
			for name, args := range map[string]string{"peer_roster": "{}", "peer_read": "{}",
				"peer_send": `{"to":"*","kind":"vote","summary":"ok","data_class":"P0"}`} {
				if _, err := b.server.CallPeer(t.Context(), name, []byte(args)); err == nil {
					t.Fatal("stale", name)
				}
			}
			if err := b.Check(t.Context()); err == nil {
				t.Fatal("stale binding")
			}
		})
	}
}

func TestPeerConcurrentAppend(t *testing.T) {
	p := peerTestRound(t)
	a, b := bindTestPeer(t, p, "lead"), bindTestPeer(t, p, "deputy_a")
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			seat := []*peerBinding{a, b}[i%2]
			_, err := seat.server.CallPeer(t.Context(), "peer_send", []byte(`{"to":"*","kind":"vote","body":"review","data_class":"P0"}`))
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	path, _, err := p.ledger()
	if err != nil {
		t.Fatal(err)
	}
	rows, n, err := readBusLedger(path, "", 0)
	if err != nil || n != 12 || len(rows) != 12 {
		t.Fatal(n, len(rows), err)
	}
	for i, r := range rows {
		if r.Seq != i+1 || r.TaskID != p.task || r.Envelope.Validate() != nil {
			t.Fatal("bad sequence or header")
		}
	}
}

func TestPeerWindowsSocketCleanup(t *testing.T) {
	dir := testStateDir(t)
	for _, earlyClose := range []bool{false, true} {
		peer, err := listenWindowsPeer(dir)
		if err != nil {
			t.Fatal(err)
		}
		// Authentication can close the listener before the deferred cleanup.
		if earlyClose {
			if err := peer.Listener.Close(); err != nil {
				t.Fatal(err)
			}
		}
		_, before := os.Lstat(peer.Endpoint)
		peer.Cleanup()
		if before != nil {
			t.Fatalf("socket should remain until cleanup (early close %t): %v", earlyClose, before)
		}
		if _, err := os.Lstat(peer.Endpoint); !os.IsNotExist(err) {
			t.Fatalf("socket not removed (early close %t): %v", earlyClose, err)
		}
	}
}

func TestMCPPeerRelayChild(t *testing.T) {
	if os.Getenv("TT_PEER_TEST_CHILD") == "1" {
		os.Exit(run([]string{"mcp", "--peer-mode"}))
	}
}

func TestMCPPeerRelayProcess(t *testing.T) {
	p := peerTestRound(t)
	b := bindTestPeer(t, p, "deputy_b")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	token, closePeer, err := b.startStdio(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer closePeer()
	_, path, _ := strings.Cut(token, "@")
	var out bytes.Buffer
	if relayPeer(strings.Repeat("0", 64)+"@"+path, strings.NewReader(""), &out) == nil || out.Len() != 0 {
		t.Fatal("wrong proof accepted")
	}
	cmd := exec.CommandContext(ctx, selfBinaryPath(), "-test.run=^TestMCPPeerRelayChild$")
	cmd.Env = append(filteredCLIEnv("codex"), "TT_PEER_TEST_CHILD=1", adapter.PeerBindingEnv+"="+token, "GORACE=atexit_sleep_ms=0")
	cmd.Stdin = strings.NewReader(strings.Join([]string{
		`{"id":1,"jsonrpc":"2.0","method":"initialize","params":{}}`,
		`{"id":2,"jsonrpc":"2.0","method":"tools/list"}`,
		`{"id":3,"jsonrpc":"2.0","method":"tools/call","params":{"name":"peer_roster","arguments":{}}}`,
		`{"id":4,"jsonrpc":"2.0","method":"tools/call","params":{"name":"peer_send","arguments":{"kind":"vote","data_class":"P1","to":"*","body":"vote"}}}`,
	}, "\n") + "\n")
	raw, err := cmd.CombinedOutput()
	if err != nil || bytes.Count(raw, []byte("\n")) != 4 || !bytes.Contains(raw, []byte(b.instance)) ||
		!bytes.Contains(raw, []byte(b.seat)) || bytes.Contains(raw, []byte("tongtou_status")) || bytes.Contains(raw, []byte(token)) {
		t.Fatalf("stdio %v: %.300s", err, raw)
	}
	if page := peerReadPage(t, b, 0); len(page.Messages) != 1 || page.Messages[0].From != b.seat {
		t.Fatal("wrong transport identity")
	}
	if relayPeer(token, strings.NewReader(""), &out) == nil {
		t.Fatal("reused grant")
	}
}

func TestPeerNoShellConfig(t *testing.T) {
	t.Setenv(adapter.PeerBindingEnv, "inherited")
	for _, name := range []string{"agy", "grok", "codex", "claude"} {
		for _, perm := range []string{"workspace", "read_only"} {
			s := seatExecSpec{peerRound: &peerRound{}, Route: "cli:" + name, Permission: perm}
			args, _ := buildCLIInvocationArgs(name, s, "", "", "", "")
			if s.nativePeer() {
				var err error
				args, err = adapter.PeerCLIArgs(name, selfBinaryPath(), args)
				if err != nil {
					t.Fatal(err)
				}
			}
			cmd := fmt.Sprint(args)
			for _, bad := range []string{"--dangerously-skip-permissions", "--always-approve", `"allow":`, "tongtou peer"} {
				if strings.Contains(cmd, bad) {
					t.Fatal(name, bad)
				}
			}
			if strings.Contains(strings.Join(filteredCLIEnv(name), "\n"), adapter.PeerBindingEnv+"=") {
				t.Fatal("inherited grant")
			}
		}
	}
}
