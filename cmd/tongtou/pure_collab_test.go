package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func TestPureCollabCLIAndResumeIsolation(t *testing.T) {
	a := parityApp(t, testStateDir(t))
	s := seatExecSpec{ThreadID: parityID, Role: "lead", Route: "cli:claude", Permission: "read_only",
		Prompt: "task with trailing newline\r\n", Locale: "en"}
	a.studio.bindMeshSession(&s)
	s.OnSession("ordinary-session")
	s.OnSession = nil
	original := buildCLIFullPrompt(s)
	s.PureCollab = true
	a.studio.bindMeshSession(&s)
	if s.SessionID != "" || buildCLIFullPrompt(s) != adapter.PureCollabPrompt("claude", true, original) {
		t.Fatal("mixed sessions or altered task bytes")
	}
	s.OnSession("pure-session")
	s.OnSession = nil
	a.studio.bindMeshSession(&s)
	if s.SessionID != "pure-session" || !strings.HasPrefix(buildCLIFullPrompt(s), "Use a neutral") ||
		!strings.HasSuffix(buildCLIFullPrompt(s), s.Prompt) {
		t.Fatal("resume missing neutral preamble or original task")
	}
	args, _ := buildCLIInvocationArgs("claude", s, "", s.SessionID, "", "")
	if !slices.Contains(args, "--safe-mode") || !slices.Contains(args, "--disallowedTools") {
		t.Fatal("expected native isolation with permission controls")
	}
	s.peerRound = &peerRound{}
	s.SessionID, s.OnSession = "", nil
	a.studio.bindMeshSession(&s)
	args, _ = buildCLIInvocationArgs("claude", s, "", "", "", "")
	if s.SessionID != "" || slices.Contains(args, "--safe-mode") || collabMode(s.Route, true, true) != "prompt_preamble_only" {
		t.Fatal("MCP reused native isolation")
	}
	if _, err := adapter.PeerCLIArgs("claude", os.Args[0], args); err != nil {
		t.Fatal(err)
	}
	s.PureCollab, s.OnSession = false, nil
	a.studio.bindMeshSession(&s)
	if s.SessionID != "ordinary-session" || strings.HasPrefix(buildCLIFullPrompt(s), "Use a neutral") {
		t.Fatal("disabled mode did not restore the ordinary conversation")
	}
}

func TestW3PersistentRecyclesOnBothTransitions(t *testing.T) {
	a, s, log := persistentFixture(t, "")
	for i, enabled := range []bool{false, true, true, false} {
		s.PureCollab = enabled
		persistentOK(t, a, s, []string{"first", "enable", "reuse", "disable"}[i])
	}
	wire := log()
	if strings.Count(wire, "launch ") != 3 || strings.Count(wire, "turn/start") != 4 ||
		strings.Count(wire, "Use a neutral") != 2 {
		t.Fatal("expected 3 launches and neutral instructions on both opted-in turns only")
	}
}

func TestW3FormalSeats(t *testing.T) {
	for _, manual := range []bool{true, false} {
		a := parityApp(t, testStateDir(t))
		var calls atomic.Int32
		a.execSeatHook = func(_ context.Context, s seatExecSpec, emit deltaFunc) error {
			calls.Add(1)
			if !s.PureCollab || !strings.HasPrefix(buildCLIFullPrompt(s), "Use a neutral") {
				t.Error("lost request mode on", s.Role)
			}
			if strings.Contains(s.System, "Cast an explicit") {
				emit(withDeclaredVoteDigest(s.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: verified"), false)
			} else {
				emit("confirmed decision", false)
			}
			return nil
		}
		var body string
		want := int32(7)
		if manual {
			turn := frozenMeshTurn("lead", "lead", "deputy_a", "deputy_b")
			a.studio.upsertTurn(parityID, "trio", turn)
			body = parityPost(t, a, "crossexam", map[string]any{
				"thread_id": parityID, "run_id": turn.RunID, "pure_collab": true, "locale": "en",
			}, 200)
		} else {
			want += 3
			in := streamRequest{ThreadID: parityID, Locale: "en", Mode: "trio", Pipeline: "converge",
				PureCollab: true, Prompt: "compare proposals", Permission: "read_only",
				Seats: []streamSeatReq{{Role: "lead", Route: "cli:agy"}, {Role: "deputy_a", Route: "cli:grok"}, {Role: "deputy_b", Route: "cli:codex"}}}
			body = parityPost(t, a, "stream", in, 200)
		}
		if calls.Load() != want || !strings.Contains(body, "prompt_preamble_only") {
			t.Fatalf("manual=%t calls=%d body=%s", manual, calls.Load(), body)
		}
	}
}

func TestW7SeatStreamBoundToExecution(t *testing.T) {
	a := parityApp(t, testStateDir(t))
	var calls atomic.Int32
	a.execSeatHook = func(_ context.Context, s seatExecSpec, emit deltaFunc) error {
		calls.Add(1)
		if s.Process == nil || !s.PureCollab {
			t.Error("missing seat stream options")
			return context.Canceled
		}
		s.Process.frame("codex", `{"type":"item.started","item":{"id":"private-id","type":"command_execution","command":"go test private-arg"}}`)
		s.Process.frame("codex", `{"type":"item.completed","item":{"id":"private-id","type":"command_execution","exit_code":0,"aggregated_output":"result sentinel"}}`)
		emit("confirmed answer", false)
		return nil
	}
	body := parityPost(t, a, "handoff", map[string]any{"thread_id": parityID, "from_role": "lead",
		"to_role": "deputy_b", "to_route": "cli:codex", "content": "review this", "pure_collab": true}, 200)
	var events []processStepFrame
	for _, part := range strings.Split(body, "event: process_step\ndata: ")[1:] {
		line, _, _ := strings.Cut(part, "\n")
		var frame processStepFrame
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			t.Fatal(err)
		}
		events = append(events, frame)
	}
	if calls.Load() != 1 || len(events) != 2 || strings.Contains(body, "private-") ||
		events[0].Role != "deputy_b" || events[0].Phase != "handoff" || events[0].ExecID == "" ||
		events[0].ExecID != events[1].ExecID || events[0].ID != events[1].ID || events[1].Count != 1 ||
		events[0].Status != "running" || events[1].Status != "done" || events[1].Raw != "result sentinel" ||
		!strings.Contains(body, "prompt_preamble_only") || !strings.Contains(body, "event: seat_done") {
		t.Fatal(body)
	}
	stored, err := json.Marshal(a.studio.getThread(parityID))
	if err != nil || strings.Contains(string(stored), "sentinel") || !strings.Contains(string(stored), "confirmed answer") {
		t.Fatal("process output persisted or answer lost", err)
	}
}

func TestW7WebCredentialsFilteredBeforePreview(t *testing.T) {
	req := httptest.NewRequest("POST", "/api/v1/stream", nil)
	req.Header.Set("Cookie", "tongtou_session_1234=local-cookie-serial")
	req.Header.Set("X-Tongtou-CSRF", "sample-header")
	req.Header.Set("X-Tongtou-Instance", "sample-instance")
	req.Header.Set("X-Tongtou-Request", "sample-request")
	rec := httptest.NewRecorder()
	writer := &sseWriter{w: rec, flush: rec, request: req}
	p := writer.startSeat(nil, false, map[string]any{"route": "cli:codex", "exec_id": "run-one", "role": "lead"})
	for _, data := range []string{"local-cookie-serial", "sample-header", "sample-instance", "sample-request", "tab_ticket=sample", "pair_code=sample"} {
		if p.cleanOutput(strings.Repeat("test ", 410)+data) != "[REDACTED]" {
			t.Fatal("web credential not withheld before truncating")
		}
	}
}

func TestW3StudioActions(t *testing.T) {
	a := parityApp(t, testStateDir(t))
	turn := frozenMeshTurn("lead", "lead", "deputy_a", "deputy_b")
	a.studio.upsertTurn(parityID, "trio", turn)
	var calls atomic.Int32
	a.execSeatHook = func(_ context.Context, s seatExecSpec, emit deltaFunc) error {
		calls.Add(1)
		if !s.PureCollab || s.Permission != "read_only" {
			t.Error("incorrect action options")
		}
		if s.Process != nil {
			s.Process.frame("codex", `{"type":"item.completed","item":{"type":"command_execution","command":"go test","aggregated_output":"PASS","exit_code":0}}`)
		}
		emit("1. Verify results\n2. Record results\n3. Report", false)
		return nil
	}
	const mode = `"pure_collab_mode":"prompt_preamble_only"`
	synth := parityPost(t, a, "synthesize", map[string]any{"thread_id": parityID, "run_id": turn.RunID, "route": "cli:codex", "pure_collab": true}, 200)
	decomp := parityPost(t, a, "decompose", map[string]any{"thread_id": "th-decompose", "prompt": "review", "route": "cli:codex", "pure_collab": true}, 200)
	if calls.Load() != 2 || !strings.Contains(synth, mode) || !strings.Contains(decomp, mode) ||
		!strings.Contains(synth, "event: process_step") || !strings.Contains(synth, "event: seat_done") {
		t.Fatal("incomplete action responses", synth, decomp)
	}
}
