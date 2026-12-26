package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func b02HTTPReplay(t *testing.T, a *webApp) transcript.WALReplayResult {
	t.Helper()
	root := filepath.Join(a.state.dir, b02Folder)
	files, err := filepath.Glob(filepath.Join(root, "*.wal"))
	if err != nil || len(files) != 1 {
		t.Fatalf("journal count %d, err=%v", len(files), err)
	}
	key, err := b02Key(root)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	return transcript.ReplayRecoveryWAL(files[0], key, 1)
}

func TestB02HTTPPerPostDurability(t *testing.T) {
	for _, kind := range []string{gatewayOpenAI, gatewayAnthropic, "brief"} {
		for nth := 0; nth <= 3; nth++ {
			t.Run(fmt.Sprintf("%s/sync%d", kind, nth), func(t *testing.T) {
				a := gatewayApp(t)
				ctx := b02Context(t.Context(), "test-http", "http-session", "stable-id")
				dispatch := b02HTTPFixture(t, a, ctx, kind)
				posts := 0
				meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					posts++
					rep := b02HTTPReplay(t, a)
					if rep.LastSeq != 2 || rep.Records[1].Phase != protocol.PhaseDispatchStarted {
						t.Fatal("early POST")
					}
					if kind == gatewayAnthropic {
						io.WriteString(w, anthropicFixture)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"choices":[{"message":{"content":"answer"},"finish_reason":"stop"}]}`)
				}))
				if nth != 0 {
					defer b02Fault(t, nth)()
				}
				err := dispatch()
				if (err == nil) != (nth == 0) {
					t.Fatalf("unexpected result: %v", err)
				}
				if nth == 1 || nth == 2 {
					if posts != 0 {
						t.Fatal("sent before both checkpoints")
					}
					return
				}
				want := protocol.RecoveryClean
				if nth == 3 {
					want = protocol.RecoveryUnknown
				}
				if rep := b02HTTPReplay(t, a); rep.State != want {
					t.Fatalf("replayed %s, want %s", rep.State, want)
				}
				if dispatch() == nil || posts != 1 {
					t.Fatalf("repeated request: %d POSTs", posts)
				}
			})
		}
	}
}

func b02HTTPFixture(t *testing.T, a *webApp, ctx context.Context, kind string) func() error {
	t.Helper()
	emit := func(string, bool) {}
	if kind == "brief" {
		t.Setenv("TONGTOU_XAI_API_KEY", "unit-test-wire")
		req := briefSeatDispatch{Provider: "xai", Prompt: "task", System: "review", IdempotencyKey: "stable-id"}
		req.Role, req.Route, req.Model = "lead", "api:grok", "grok-4"
		return func() error { _, err := a.runBriefSeat(ctx, req); return err }
	}
	g := addGateway(t, a, kind, "https://relay.example/v1", "demo")
	spec := seatExecSpec{Role: "lead", Route: g.route(), Prompt: "task", System: "review"}
	return func() error { return a.runStreamHTTP(ctx, g.route(), spec, emit) }
}

func TestB02HTTPNoUnconfirmedFallback(t *testing.T) {
	for _, kind := range []string{"ambiguous", "rejected-seal-failure", "missing-termination", "tool-seal-failure"} {
		t.Run(kind, func(t *testing.T) {
			a := gatewayApp(t)
			g := addGateway(t, a, gatewayOpenAI, "https://relay.example/v1", "demo")
			spec := seatExecSpec{Route: g.route(), Prompt: "test", System: "review", PeerTool: func(context.Context, string, string, bool) (string, error) {
				t.Fatal("unsealed tool invocation")
				return "", nil
			}}
			posts := 0
			meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts++
				w.Header().Set("Content-Type", "application/json")
				switch kind {
				case "ambiguous":
					http.Error(w, "tool result unknown", http.StatusBadRequest)
				case "rejected-seal-failure":
					http.Error(w, "unsupported tools", http.StatusBadRequest)
				case "missing-termination":
					io.WriteString(w, `{"choices":[{"message":{"content":"ACK"}}]}`)
				case "tool-seal-failure":
					io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"id":"one","type":"function","function":{"name":"tongtou_peer","arguments":"{\"task\":\"review\"}"}}]},"finish_reason":"tool_calls"}]}`)
				}
			}))
			if kind == "rejected-seal-failure" || kind == "tool-seal-failure" {
				defer b02Fault(t, 3)()
			}
			err := a.runStreamHTTP(t.Context(), g.route(), spec, func(string, bool) {})
			if (kind == "rejected-seal-failure" || kind == "tool-seal-failure") && (err == nil || !strings.Contains(err.Error(), errB02Fault.Error())) {
				t.Fatalf("receipt write not exercised: %v", err)
			}
			if err == nil || errors.Is(err, errB02ToolsRejected) || posts != 1 || b02HTTPReplay(t, a).State != protocol.RecoveryUnknown {
				t.Fatalf("uncertain response allowed follow-up: posts=%d err=%v", posts, err)
			}
		})
	}
}

func TestB02HTTPSeparateRounds(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(fmt.Sprintf("reject_%t", reject), func(t *testing.T) {
			a := gatewayApp(t)
			g := addGateway(t, a, gatewayOpenAI, "https://relay.example/v1", "demo")
			ctx := b02Context(t.Context(), "test-http", "turn", "multi")
			tools, posts := 0, 0
			spec := seatExecSpec{Route: g.route(), System: "review", Prompt: "task", PeerTool: func(context.Context, string, string, bool) (string, error) {
				tools++
				if rep := b02HTTPReplay(t, a); rep.LastSeq != 3 || rep.State != protocol.RecoveryClean {
					t.Fatal("tool before sealed result")
				}
				return "reviewed", nil
			}}
			meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts++
				w.Header().Set("Content-Type", "application/json")
				if posts == 1 {
					if reject {
						http.Error(w, "unsupported tools", http.StatusBadRequest)
						return
					}
					io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"id":"one","type":"function","function":{"name":"tongtou_peer","arguments":"{\"task\":\"review\"}"}}]},"finish_reason":"tool_calls"}]}`)
					return
				}
				if rep := b02HTTPReplay(t, a); rep.LastSeq != 5 || rep.Records[2].Phase != protocol.PhaseReceiptSealed {
					t.Fatal("missing first receipt or second dispatch checkpoint")
				}
				io.WriteString(w, `{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`)
			}))
			if err := a.runStreamHTTP(ctx, g.route(), spec, func(string, bool) {}); err != nil {
				t.Fatal(err)
			}
			rep := b02HTTPReplay(t, a)
			if rep.State != protocol.RecoveryClean || len(rep.Commands) != 2 || posts != 2 || reject && tools != 0 || !reject && tools != 1 {
				t.Fatalf("independent commands: state=%s commands=%d posts=%d tools=%d", rep.State, len(rep.Commands), posts, tools)
			}
		})
	}
}
