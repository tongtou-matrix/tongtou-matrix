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

func TestWebControlStopAfterDraftRelease(t *testing.T) {
	f := streamControlFixture(t)
	var calls atomic.Int32
	f.app.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
		calls.Add(1)
		emit("draft", false)
		return nil
	}
	const thread = "th-after-drafts"
	w := f.send(f.request(t, "POST", "/api/v1/stream", streamRequest{
		ThreadID: thread, Prompt: "review", Mode: "trio", Pipeline: "blind",
		Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}, {Role: "deputy_a", Route: "sim:offline"}},
	}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"complete":true`) || len(f.app.controls.runs) != 0 {
		t.Fatalf("drafts did not finish: %d %s", w.Code, w.Body.String())
	}
	run := f.app.studio.getThread(thread).Turns[0].RunID
	for range 2 {
		stop := f.send(f.request(t, "POST", "/api/v1/stream/stop", map[string]string{"run_id": run}))
		if !confirmedRunStop(stop) {
			t.Fatalf("unconfirmed stop: %d %s", stop.Code, stop.Body.String())
		}
	}
	assertStoppedCrossExam(t, f, thread, &calls)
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
