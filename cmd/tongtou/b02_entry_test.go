package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type b02ObservedSeat struct {
	adapter.SeatAdapter
	observe func()
}

func (s b02ObservedSeat) Dispatch(ctx context.Context, env protocol.Envelope) (adapter.DispatchResult, error) {
	s.observe()
	return s.SeatAdapter.Dispatch(ctx, env)
}

// Real production boundaries with only the terminal, wire or adapter replaced.
// A new webApp and dispatcher are constructed on each side of the process exit.
func b02OtherEntry(t *testing.T, dir, kind string, observe func()) bool {
	t.Helper()
	switch kind {
	case "trio":
		keys := 0
		deps := b02FakeTrio(t, dir, "tt-interrupted", &keys)
		runner := deps.runner
		deps.runner = func(name string, args ...string) (string, error) {
			if args[0] == "load-buffer" || args[0] == "send-keys" {
				observe()
			}
			return runner(name, args...)
		}
		_ = sendTrioDispatch(dir, "tt-interrupted", "deputy_a", "review", false, deps, callerPeerSeat, nil)
	case "peer-cli":
		t.Setenv("TONGTOU_PEER_STATE_DIR", dir)
		t.Setenv("TONGTOU_PEER_SESSION", "tt-interrupted")
		t.Setenv("TONGTOU_PEER_URL", "http://127.0.0.1:17788")
		t.Setenv("TONGTOU_PEER_CAP", strings.Repeat("a", 64))
		meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			observe()
			io.WriteString(w, `{"ok":true,"replies":[{"role":"deputy_a","status":"done","output":"confirmed"}]}`)
		}))
		_ = runPeerCLI([]string{"--to", "deputy_a", "review"})
	case "run":
		a := parityApp(t, dir)
		a.runs.factory = func(p runPlan) (adapter.SeatAdapter, error) {
			seat, err := makeRunAdapter(p)
			return b02ObservedSeat{seat, observe}, err
		}
		card, err := a.runs.preview(t.Context(), runInput{Prompt: "review", Route: "sim:offline"})
		if err != nil {
			t.Fatal(err)
		}
		card.ID = "stable-confirmed-batch"
		_, _ = a.runs.execute(t.Context(), card)
	case "http":
		a := parityApp(t, dir)
		fire := b02HTTPFixture(t, a, b02Context(t.Context(), "gateway", "tt-interrupted", "request"), "brief")
		meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			observe()
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"choices":[{"message":{"content":"confirmed"},"finish_reason":"stop"}]}`)
		}))
		_ = fire()
	default:
		return false
	}
	return true
}

func TestB02CLIRealProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	for n := range 4 {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := testStateDir(t)
			trace := filepath.Join(dir, "calls")
			// PATH contains only the mock. Read the full prompt before replying.
			script := "#!/bin/sh\nprintf x >> " + shellSingleQuote(trace) + "\n" +
				"/bin/cat >/dev/null || exit 1\n" +
				`printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"verified answer"}}'` + "\n"
			if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			fire := func() error {
				spec := seatExecSpec{stateDir: dir, ThreadID: "cli-probe", Role: "lead", Route: "cli:codex", Prompt: "review", Permission: "read_only"}
				return runStreamCLI(t.Context(), "codex", spec, func(string, bool) {})
			}
			defer b02Fault(t, n)()
			if err := fire(); (err == nil) != (n == 0) {
				t.Fatalf("dispatch: %v", err)
			}
			checkB02RunJournal(t, dir, "cli-probe", n)
			if n != 1 && !errors.Is(fire(), errB02Duplicate) {
				t.Fatal("CLI was not fenced")
			}
			data, err := os.ReadFile(trace)
			if n == 1 || n == 2 {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal("CLI launched before durable start")
				}
			} else if err != nil || string(data) != "x" {
				t.Fatalf("calls %q %v", data, err)
			}
		})
	}
}

func TestB02PeerUnverifiedResponses(t *testing.T) {
	for _, body := range []string{
		"broken", `{"ok":true}`,
		`{"ok":true,"replies":[{"role":"deputy_b","status":"done","output":"answer"}]}`,
		`{"ok":true,"replies":[{"role":"deputy_a","status":"done","output":"ACK"}]}`,
	} {
		t.Run(digestHex([]byte(body))[:8], func(t *testing.T) {
			dir := testStateDir(t)
			t.Setenv("TONGTOU_PEER_STATE_DIR", dir)
			t.Setenv("TONGTOU_PEER_URL", "http://127.0.0.1:17788")
			t.Setenv("TONGTOU_PEER_CAP", strings.Repeat("a", 64))
			calls := 0
			meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				io.WriteString(w, body)
			}))
			for range 2 {
				_ = runPeerCLI([]string{"--to", "deputy_a", "review"})
			}
			if calls != 1 || b02PendingRow(t, dir).Effect != protocol.PhaseUnknown {
				t.Fatalf("unverified response sealed or repeated, calls=%d", calls)
			}
		})
	}
}

func TestB02StableCallerIdentity(t *testing.T) {
	a := parityApp(t, testStateDir(t))
	scope := func(page string) context.Context {
		in := streamRequest{ThreadID: "th-guard", Prompt: "review", OllamaPage: page}
		return b02SeatContext(b02Request(t.Context(), "stream", in.ThreadID, "", in), seatExecSpec{Role: "lead"})
	}
	e := b02StreamEffect(scope("first"), seatExecSpec{stateDir: a.state.dir, Role: "lead", Route: "cli:codex", Prompt: "review"}, "codex")
	err := b02Stream(t.Context(), e, func(string, bool) {}, func(emit deltaFunc) error {
		emit("thought", true)
		emit("A", false)
		emit("CK", false)
		return nil
	})
	if !errors.Is(err, transcript.ErrResultUnknown) {
		t.Fatalf("ACK sealed: %v", err)
	}
	httpEffect := a.b02HTTP(scope("reload"), "https://relay.example/v1", []byte("review"), 0)
	err = b02Dispatch(httpEffect, func() (b02Result, error) { t.Fatal("changed route bypassed guard"); return b02Result{}, nil })
	if !errors.Is(err, transcript.ErrCommandConflict) {
		t.Fatal(err)
	}
}
