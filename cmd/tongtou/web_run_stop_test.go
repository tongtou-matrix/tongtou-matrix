package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testStopAfterPeerDisconnect(t *testing.T, pipeline string) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("en", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.listenAddr = "127.0.0.1:0"
	req, drop := context.WithCancel(t.Context())
	defer drop()
	app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
		if spec.Role == "lead" {
			if spec.PeerTool == nil {
				t.Error("missing peer tool")
				return context.Canceled
			}
			_, _ = spec.PeerTool(req, "deputy_a", "review", false)
			return context.DeadlineExceeded
		}
		emit("partial deputy output", false)
		// Let the disconnect callback set the cause while the seat is still live.
		drop()
		select {
		case <-ctx.Done():
			if context.Cause(ctx) != context.DeadlineExceeded {
				t.Errorf("unexpected peer cause: %v", context.Cause(ctx))
			}
		case <-time.After(5 * time.Second):
			t.Error("peer did not observe disconnect")
		}
		id := currentExecution(ctx).proc.ExecID
		if code, accepted := callStopSeat(app, id, spec.Role); code != 202 || !accepted {
			t.Errorf("stop before completion: code=%d accepted=%v", code, accepted)
		}
		return ctx.Err()
	}
	th, raw := meshStream(t, app, streamRequest{
		ThreadID: "th-stop-drop", Prompt: "check", Mode: "trio", Pipeline: pipeline,
		Seats:     []streamSeatReq{{Role: "lead", Route: "api:deepseek"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "api:gemini", Model: "gemini-4-neon"}},
	})
	assertStoppedStream(t, dir, th.ID, raw)
}

func assertStoppedStream(t *testing.T, dir, id, raw string) {
	t.Helper()
	seen := map[string]bool{}
	for event := range strings.SplitSeq(raw, "\n\n") {
		data, ok := strings.CutPrefix(event, "event: seat_done\ndata: ")
		if !ok {
			continue
		}
		var seat struct{ Role, Status, Error string }
		if json.Unmarshal([]byte(data), &seat) != nil || seat.Status != "stopped" || seat.Error != "" || seen[seat.Role] {
			t.Errorf("unexpected seat_done: %s", data)
		}
		seen[seat.Role] = true
	}
	if len(seen) != 2 || !seen["lead"] || !seen["deputy_a"] {
		t.Errorf("missing stopped seats: %v", seen)
	}
	reloaded, err := newConfiguredWebApp("en", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	th := reloaded.studio.getThread(id)
	if th == nil || len(th.Turns) != 1 || len(th.Turns[0].Seats) != 2 {
		t.Fatalf("missing persisted lead or peer: %+v", th)
	}
	for _, seat := range th.Turns[0].Seats {
		if !seen[seat.Role] || seat.Status != "stopped" || seat.Error != "" {
			t.Errorf("reloaded %s status=%q error=%q", seat.Role, seat.Status, seat.Error)
		}
		delete(seen, seat.Role)
	}
}

func TestStreamDeadlineBeforeRegistration(t *testing.T) {
	app := makeBriefTestApp(t)
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	seat, release := app.beginSeat(ctx, "run", "exec", "lead", "sim:offline")
	defer release()
	if currentExecution(seat) != nil || app.finishStreamSeat(seat, seat.Err()) {
		t.Fatal("expired seat must remain a timeout without an accepted stop")
	}
}

func confirmedRunStop(w *httptest.ResponseRecorder) bool {
	var ack stopResult
	return w.Code == 200 && json.Unmarshal(w.Body.Bytes(), &ack) == nil && ack.OK &&
		ack.Accepted && ack.Stopped && ack.ReapConfirmed && ack.ProgressState == progressCancelled
}

func assertStoppedCrossExam(t *testing.T, f runnerFixture, thread string, calls *atomic.Int32) {
	t.Helper()
	th := f.app.studio.getThread(thread)
	if th == nil || len(th.Turns) != 1 {
		t.Fatal("missing persisted drafts")
	}
	run := th.Turns[0].RunID
	_, drafts := collectThreadMultiSeatDrafts(th, run)
	h := &f.app.controls
	if len(drafts) != 2 || len(h.runs) != 0 || !h.isRunStopped(run) {
		t.Fatal("expected two valid drafts and only a stop record")
	}
	changeTestPage(f.app)
	key := map[string]string{"thread_id": thread, "run_id": run}
	w := f.send(f.request(t, "POST", "/api/v1/crossexam", key))
	if w.Code != 409 || strings.TrimSpace(w.Body.String()) != "run_stopped" ||
		calls.Load() != 2 || f.app.studio.getThread(thread).Turns[0].FormalStarted || len(h.runs) != 0 {
		t.Fatalf("stopped review restarted: %d %s calls=%d", w.Code, w.Body.String(), calls.Load())
	}
}

func completedBlindDrafts(t *testing.T, thread string) (runnerFixture, *atomic.Int32) {
	t.Helper()
	f := streamControlFixture(t)
	var calls atomic.Int32
	f.app.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
		calls.Add(1)
		emit("draft", false)
		return nil
	}
	w := f.send(f.request(t, "POST", "/api/v1/stream", streamRequest{
		ThreadID: thread, Prompt: "review", Mode: "trio", Pipeline: "blind",
		Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}, {Role: "deputy_a", Route: "sim:offline"}},
	}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"complete":true`) || len(f.app.controls.runs) != 0 {
		t.Fatalf("drafts did not finish: %d %s", w.Code, w.Body.String())
	}
	return f, &calls
}

func TestWebControlStopAfterDraftRelease(t *testing.T) {
	const thread = "th-after-drafts"
	f, calls := completedBlindDrafts(t, thread)
	run := f.app.studio.getThread(thread).Turns[0].RunID
	for range 2 {
		stop := f.send(f.request(t, "POST", "/api/v1/stream/stop", map[string]string{"run_id": run}))
		if !confirmedRunStop(stop) {
			t.Fatalf("unconfirmed stop: %d %s", stop.Code, stop.Body.String())
		}
	}
	assertStoppedCrossExam(t, f, thread, calls)
}

func TestWebControlKillAllAfterDraftRelease(t *testing.T) {
	const thread = "th-kill-all"
	f, calls := completedBlindDrafts(t, thread)
	w := f.send(f.request(t, "POST", "/api/v1/autonomous/kill-all", struct{}{}))
	briefStatus(t, w, 200)
	assertStoppedCrossExam(t, f, thread, calls)
}

func TestControlHubKillAllRetainsNewestRuns(t *testing.T) {
	h := &controlHub{}
	now := time.Now()
	// Unresolved entries have a separate quota, so all 257 survive pruning.
	for i := range 257 {
		h.entries = append(h.entries, &execution{done: true, failed: i == 256,
			proc: managedProcess{RunID: fmt.Sprint(i), EndedAt: now.Add(-time.Duration(i) * time.Second)}})
	}
	// A prior stop must not leave a recently seen run at the eviction end.
	h.markRunStoppedLocked("1")
	h.entries = append(h.entries, &execution{done: true, proc: managedProcess{RunID: "expired", EndedAt: now.Add(-time.Hour)}})
	ack, status := h.stop(stopTarget{global: true})
	if status != 200 || !ack.Accepted || !ack.Stopped || len(h.stoppedOrder) != 256 || len(h.stoppedRuns) != 256 {
		t.Fatalf("global stop: %d %+v, retained %d", status, ack, len(h.stoppedRuns))
	}
	for i, id := range h.stoppedOrder {
		if id != fmt.Sprint(255-i) || !h.isRunStopped(id) {
			t.Fatalf("wrong stop order at %d: %s", i, id)
		}
	}
}

func TestWebControlCrossExamStoredConflict(t *testing.T) {
	for _, tc := range []struct{ run, status, want string }{
		{"", "done", "run_id required for cross-examination"},
		{"run-stopped", "stopped", "run_stopped"},
		{"run-error", "error", "run_incomplete"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			f := streamControlFixture(t)
			const thread = "th-conflict"
			f.app.studio.upsertTurn(thread, "trio", threadTurn{
				ID: "turn-test", RunID: tc.run, Prompt: "review", Seats: []threadSeatTurn{
					{Role: "lead", Status: "done", Output: "draft"},
					{Role: "deputy_a", Status: tc.status, Output: "draft"},
				},
			})
			key := map[string]string{"thread_id": thread, "run_id": tc.run}
			w := f.send(f.request(t, "POST", "/api/v1/crossexam", key))
			if w.Code != 409 || strings.TrimSpace(w.Body.String()) != tc.want {
				t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestControlHubLateSeatKeys(t *testing.T) {
	a := makeBriefTestApp(t)
	h := &a.controls
	run, end := h.beginRun(t.Context(), "r")
	defer end()
	first, cancelFirst := a.beginSeat(run, "r", "a", "lead", "sim:offline")
	defer cancelFirst()
	second, cancelSecond := a.beginSeat(run, "r", "b", "deputy_a", "sim:offline")
	defer cancelSecond()
	if !a.endSeat(first, nil) {
		t.Fatal("first seat did not finish")
	}
	for _, key := range []stopTarget{
		{role: "lead", run: "r"}, {role: "lead", exec: "a"}, {role: "lead", run: "r", exec: "a"},
	} {
		ack, status := h.stop(key)
		if status != 200 || ack.Accepted || ack.Stopped || !ack.ReapConfirmed || ack.ID != currentExecution(first).proc.ID ||
			second.Err() != nil || run.Err() != nil || h.isRunStopped("r") {
			t.Fatalf("late key %+v changed the run: %d %+v", key, status, ack)
		}
	}
	ack, status := h.stop(stopTarget{run: "r"})
	if status != 202 || !ack.Accepted || ack.Stopped || ack.ReapConfirmed || ack.ProgressState != progressCancelling ||
		second.Err() != context.Canceled || run.Err() != context.Canceled || !h.isRunStopped("r") {
		t.Fatalf("whole run not cancelling: %d %+v", status, ack)
	}
	a.endSeat(second, context.Canceled)
	if ack, status = h.stop(stopTarget{run: "r"}); status != 200 || !ack.Stopped || !ack.ReapConfirmed {
		t.Fatal("reaped run not confirmed")
	}
}

func TestControlHubStoppedRunFIFO(t *testing.T) {
	h := &controlHub{}
	for i := range 257 {
		id := fmt.Sprint(i)
		_, end := h.beginRun(t.Context(), id)
		for range 2 {
			if ack, code := h.stop(stopTarget{run: id}); code != 200 || !ack.Stopped {
				t.Fatalf("stop %s: %d %+v", id, code, ack)
			}
		}
		end()
	}
	if len(h.runs) != 0 || len(h.stoppedRuns) != 256 || len(h.stoppedOrder) != 256 ||
		h.isRunStopped("0") || !h.isRunStopped("1") || !h.isRunStopped("256") {
		t.Fatal("FIFO limit or eviction order violated")
	}
	late, end := h.beginRun(t.Context(), "256")
	defer end()
	if late.Err() != context.Canceled || len(h.runs) != 0 {
		t.Fatal("recreated stopped control")
	}
}

func TestControlHubUnconfirmedRunStop(t *testing.T) {
	h := &controlHub{entries: []*execution{{done: true, failed: true,
		proc: managedProcess{RunID: "r", EndedAt: time.Now()}}}}
	ack, code := h.stop(stopTarget{run: "r"})
	if code != 202 || !ack.Accepted || ack.Stopped || ack.ReapConfirmed ||
		ack.ProgressState != progressCancelling || !h.isRunStopped("r") {
		t.Fatalf("unconfirmed cleanup: %d %+v", code, ack)
	}
}
