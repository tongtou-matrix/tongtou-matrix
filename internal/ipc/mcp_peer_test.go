package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type testPeerBinding struct {
	stale  atomic.Bool
	calls  atomic.Int32
	roster any
}

func (p *testPeerBinding) Check(context.Context) error {
	if p.stale.Load() {
		return errors.New("stale identity")
	}
	return nil
}

func (p *testPeerBinding) Send(_ context.Context, in protocol.PeerSend) (any, error) {
	p.calls.Add(1)
	return in, nil
}

func (p *testPeerBinding) Read(_ context.Context, in protocol.PeerRead) (any, error) {
	p.calls.Add(1)
	return in, nil
}

func (p *testPeerBinding) Roster(context.Context) (any, error) {
	p.calls.Add(1)
	if failure, ok := p.roster.(error); ok {
		return nil, failure
	}
	return p.roster, nil
}

func peerFixture(t *testing.T) (*Server, *testPeerBinding) {
	t.Helper()
	p := &testPeerBinding{roster: map[string]string{"seat": "a"}}
	s, err := NewPeerServer(p)
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

func peerRequest(name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":42,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
}

func TestMCPPeerStdioNamespaceAndDrain(t *testing.T) {
	s, _ := peerFixture(t)
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{},"clientInfo":{"name":"seat"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		strings.Repeat("a", MaxMCPFrameBytes+1),
		peerRequest("peer_roster", "{}"),
	}
	var out bytes.Buffer
	if err := s.Serve(t.Context(), strings.NewReader(strings.Join(lines, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(rows) != 4 || !strings.Contains(rows[0], "serverInfo") || !strings.Contains(rows[2], "ERR_FRAME_TOO_LARGE") {
		t.Fatalf("wrong MCP replies: %v", rows)
	}
	var list struct {
		Result struct{ Tools []toolDescriptor }
	}
	if err := json.Unmarshal([]byte(rows[1]), &list); err != nil || len(list.Result.Tools) != 3 {
		t.Fatalf("expected three tools: %v %s", err, rows[1])
	}
	for i, name := range []string{"peer_send", "peer_read", "peer_roster"} {
		tool := list.Result.Tools[i]
		if tool.Name != name || tool.Annotations.ReadOnlyHint != (i != 0) || tool.InputSchema["additionalProperties"] != false {
			t.Fatalf("wrong descriptor: %+v", tool)
		}
	}
	var env testEnvelope
	if err := json.Unmarshal([]byte(rows[3]), &env); err != nil {
		t.Fatal(err)
	}
	if _, got := decodeToolResult(t, env); got["seat"] != "a" {
		t.Fatal(got)
	}
}

func TestMCPPeerCallbacksMatchStdio(t *testing.T) {
	s, p := peerFixture(t)
	for _, tc := range []struct {
		name, args, field string
		want              any
	}{
		{"peer_send", `{"to":"*","kind":"vote","data_class":"P2","body":"真实\n原文","in_reply_to":"env-1234"}`, "body", "真实\n原文"},
		{"peer_send", `{"to":"b","kind":"proposal","data_class":"P0","summary":"ok"}`, "summary", "ok"},
		{"peer_read", `{"since_seq":2}`, "since_seq", float64(2)},
		{"peer_read", `{"cursor":7}`, "since_seq", float64(7)},
		{"peer_read", `{}`, "since_seq", float64(0)},
		{"peer_roster", `{}`, "seat", "a"},
	} {
		env, _ := mustCallLine(t, s, peerRequest(tc.name, tc.args))
		res, payload := decodeToolResult(t, env)
		data, err := s.CallPeer(t.Context(), tc.name, json.RawMessage(tc.args))
		if err != nil || res.IsError || payload[tc.field] != tc.want || string(data) != res.Content[0].Text {
			t.Fatalf("call %v: %v %v %s", tc, err, res, data)
		}
	}
	if p.calls.Load() != 12 {
		t.Fatal("unexpected callback count")
	}
}

func TestMCPPeerRejectsBeforeEffects(t *testing.T) {
	s, p := peerFixture(t)
	prefix := `{"to":"*","kind":"vote","body":"ok","data_class":"P2"`
	for _, tc := range []struct{ name, args string }{
		{"peer_send", prefix + `,"from":"b"}`},
		{"peer_send", prefix + `,"seat":"b"}`},
		{"peer_send", prefix + `,"task":"other"}`},
		{"peer_send", prefix + `,"epoch":99}`},
		{"peer_send", prefix + `,"instance":"b"}`},
		{"peer_send", prefix + `,"\u0062ody":"two"}`},
		{"peer_send", prefix + `,"data_class":"P3"}`},
		{"peer_send", strings.Replace(prefix, "P2", "P3", 1) + "}"},
		{"peer_send", strings.Replace(prefix, "to", "TO", 1) + "}"},
		{"peer_send", prefix + `,"summary":"sk-\u0061bcdefgh1234"}`},
		{"peer_send", prefix + `,"summary":"\u002fhome\u002falice\u002fsecret"}`},
		{"peer_send", prefix + `,"summary":"C:\\Users\\alice\\private"}`},
		{"peer_send", prefix + `,"summary":"P3"}`},
		{"peer_send", prefix + `,"summary":"{\"token\":\"hidden\"}"}`},
		{"peer_read", `{"since_seq":null}`},
		{"peer_read", `{"since_seq":10,"cursor":1}`},
		{"peer_read", `{"cursor":-1}`},
		{"peer_read", `{"seat":"a"}`},
		{"peer_roster", `{"task":"b"}`},
		{"peer_roster", `null`},
		{"tongtou_status", `{}`},
	} {
		env, _ := mustCallLine(t, s, peerRequest(tc.name, tc.args))
		_, err := s.CallPeer(t.Context(), tc.name, json.RawMessage(tc.args))
		if env.Error == nil || !errors.Is(err, ErrInvalidParams) || p.calls.Load() != 0 {
			t.Errorf("accepted %v, rpc=%+v err=%v", tc, env.Error, err)
		}
	}
}

func TestMCPPeerBindingAndStrictOuterRequest(t *testing.T) {
	if _, err := NewPeerServer(nil); err == nil {
		t.Fatal("missing provider accepted")
	}
	if _, err := NewPeerServer((*testPeerBinding)(nil)); err == nil {
		t.Fatal("typed nil provider accepted")
	}
	s, p := peerFixture(t)
	req := peerRequest("peer_roster", "{}")
	for _, line := range []string{
		strings.Replace(req, `"id":42,`, "", 1),
		strings.Replace(req, `"id":42`, `"id":null`, 1),
		strings.Replace(req, `"method"`, `"from":"other","method"`, 1),
		strings.Replace(req, `"name"`, `"seat":"other","name"`, 1),
		strings.Replace(req, `"arguments"`, `"arguments":{"from":"b"},"arguments"`, 1),
	} {
		if env, _ := mustCallLine(t, s, line); env.Error == nil || p.calls.Load() != 0 {
			t.Fatal("invalid envelope accepted")
		}
	}
	p.stale.Store(true)
	for _, method := range []string{"initialize", "tools/list", "ping", "tools/call"} {
		if env, _ := mustCallLine(t, s, strings.Replace(req, "tools/call", method, 1)); env.Error == nil {
			t.Fatal("stale binding", method)
		}
	}
	if _, err := s.CallPeer(t.Context(), "peer_roster", nil); err == nil || p.calls.Load() != 0 {
		t.Fatal("stale callback accepted")
	}
	defaultServer, _ := NewServer(ToolProviders{})
	if _, err := defaultServer.CallPeer(t.Context(), "peer_roster", nil); err == nil {
		t.Fatal("unbound callback accepted")
	}
}

func TestMCPPeerEgressAndLimits(t *testing.T) {
	s, p := peerFixture(t)
	secret := "sk-" + "abcdefgh123456"
	path := "/Users/" + "alice/file"
	for _, out := range []any{errors.New(secret + " " + path), map[string]string{"body": secret + " " + path}} {
		p.roster = out
		_, reply := mustCallLine(t, s, peerRequest("peer_roster", "{}"))
		data, err := s.CallPeer(t.Context(), "peer_roster", nil)
		for _, wire := range [][]byte{reply, data, []byte(fmt.Sprint(err))} {
			if bytes.Contains(wire, []byte(secret)) || bytes.Contains(wire, []byte(path)) || redact.VerifyCleanFinalBytes(wire) != nil {
				t.Fatal("sensitive output")
			}
		}
	}
	p.roster = strings.Repeat("x", MaxMCPFrameBytes)
	if _, err := s.CallPeer(t.Context(), "peer_roster", nil); err == nil {
		t.Fatal("oversize response accepted")
	}
	args := json.RawMessage(strings.Repeat(" ", MaxMCPFrameBytes) + "{}")
	if _, err := s.CallPeer(t.Context(), "peer_roster", args); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatal("oversize callback accepted")
	}
}

func TestMCPPeerConcurrentBoundCalls(t *testing.T) {
	s, p := peerFixture(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := s.CallPeer(t.Context(), "peer_roster", nil); err != nil {
				t.Error(err)
			}
			line, ok := s.HandleLine(t.Context(), []byte(peerRequest("peer_read", "{}")))
			if !ok || !json.Valid(line) || !bytes.Contains(line, []byte("since_seq")) {
				t.Error("bad reply")
			}
		})
	}
	wg.Wait()
	if p.calls.Load() != 16 {
		t.Fatal("unexpected callback count")
	}
}
