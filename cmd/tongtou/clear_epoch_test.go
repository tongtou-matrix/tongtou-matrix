package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClearEpochBusyThenIdle(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	const tid = "th-epochbusy"
	const body = `{"thread_id":"th-epochbusy","role":"lead"}`
	clearSeat := func() *httptest.ResponseRecorder {
		return postJSON(a.serveThreadClearSeat, "/api/v1/threads/clear-seat", body)
	}
	start, finish := make(chan struct{}), make(chan struct{})
	done := make(chan *httptest.ResponseRecorder, 1)
	a.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
		close(start)
		<-finish
		emit("before clear", false)
		return nil
	}
	go func() {
		done <- postJSON(a.serveStream, "/api/v1/stream",
			`{"thread_id":"th-epochbusy","mode":"solo","prompt":"first","seats":[{"role":"lead","route":"sim:offline"}]}`)
	}()
	select {
	case <-start:
	case rec := <-done:
		t.Fatalf("stream failed to start: %d %s", rec.Code, rec.Body)
	}
	busy := clearSeat()
	close(finish)
	rec := <-done
	if busy.Code != http.StatusConflict || a.studio.seatClearSeq(tid, "lead") != 0 ||
		rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
		t.Fatalf("busy=%d stream=%s", busy.Code, rec.Body)
	}
	if idle := clearSeat(); idle.Code != http.StatusOK {
		t.Fatalf("idle clear: %d %s", idle.Code, idle.Body)
	}
	a = parityApp(t, dir)
	a.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
		if len(spec.History) != 0 || spec.SessionID != "" || strings.Contains(spec.Prompt, "before clear") {
			t.Error("cleared history resumed")
		}
		emit("fresh", false)
		return nil
	}
	parityPost(t, a, "stream", streamRequest{ThreadID: tid, Mode: "solo", Prompt: "next",
		Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}}}, http.StatusOK)
	th := newStudioState("", dir).getThread(tid)
	if th == nil || th.ClearSeq["lead"] != 1 || len(th.Turns) != 2 || th.Turns[1].Seats[0].ClearEpoch != 1 {
		t.Fatalf("new turn lost clear boundary: %+v", th)
	}
}

func TestClearEpochReloadRejectsStaleSessionAndTurn(t *testing.T) {
	dir := testStateDir(t)
	const tid, role, route, perm = "th-epochreload", "deputy_a", "cli:grok", "read_only"
	s := newStudioState("", dir)
	s.upsertTurn(tid, "trio", threadTurn{ID: "first", RunID: "r1", Prompt: "first"})
	for epoch := range uint64(2) {
		snap := s.snapshotClearSeqs(tid)
		s.setCLISession(tid, role, route, perm, "old")
		s.setCLISession(tid, role+"#peer", route, perm, "peer")
		if _, _, err := s.tryClearSeatContext(tid, role); err != nil {
			t.Fatal(err)
		}
		s = newStudioState("", dir)
		for _, slot := range []string{role, role + "#peer"} {
			s.setCLISessionForWorkDir(tid, "", slot, route, perm, "replay", sessionGeneration{clear: epoch})
			if got := s.getCLISession(tid, slot, route, perm); got != "" {
				t.Fatalf("resumed stale session %s for %s", got, slot)
			}
		}
		seat := threadSeatTurn{Role: role, Route: route, ClearEpoch: epoch, Status: "done", Output: "late", Tokens: 42000}
		turn := threadTurn{ID: "late", RunID: "late", Mode: "solo", Seats: []threadSeatTurn{seat}}
		for _, seq := range []map[string]uint64{snap, s.snapshotClearSeqs(tid)} {
			if _, err := s.tryUpsertTurnWithClearSnapshot(tid, "solo", "", turn, seq); err != errStaleClearEpoch {
				t.Fatalf("stale turn with snapshot %v: %v", seq, err)
			}
		}
		if _, err := s.tryRecordTurnLifecycle(tid, "late", "blind", turn.Seats); err != nil {
			t.Fatal(err)
		}
		th := newStudioState("", dir).getThread(tid)
		if th.ClearSeq[role] != epoch+1 || len(th.Turns) != 1 || th.Ledger != nil || th.Lifecycle.DeputyATokens != 0 {
			t.Fatalf("replay altered active state: %+v", th)
		}
	}
	s.setCLISessionForWorkDir(tid, "", role, route, perm, "current", sessionGeneration{clear: 2})
	if got := newStudioState("", dir).getCLISession(tid, role, route, perm); got != "current" {
		t.Fatalf("current session not persisted: %q", got)
	}
}

func TestClearEpochBeforeFirstTurnSurvivesRestart(t *testing.T) {
	dir := testStateDir(t)
	const tid = "th-early-clear"
	s := newStudioState("", dir)
	before := s.snapshotClearSeqs(tid)
	s.setCLISession(tid, "deputy_a", "cli:grok", "read_only", "other")
	if _, _, err := s.tryClearSeatContext(tid, "lead"); err != nil {
		t.Fatal(err)
	}
	s = newStudioState("", dir)
	if got := s.getCLISession(tid, "deputy_a", "cli:grok", "read_only"); got != "other" {
		t.Fatalf("lost pending session for another seat: %q", got)
	}
	turn := threadTurn{ID: "first", RunID: "r", Prompt: "fresh", Seats: []threadSeatTurn{{Role: "lead"}}}
	if _, err := s.tryUpsertTurnWithClearSnapshot(tid, "trio", "", turn, before); err != errStaleClearEpoch {
		t.Fatalf("old first turn: %v", err)
	}
	th := s.upsertTurn(tid, "trio", turn)
	if len(th.Turns) != 1 || th.Turns[0].Seats[0].ClearEpoch != 1 || th.Title != "fresh" {
		t.Fatalf("first turn after clear: %+v", th)
	}
}

func TestClearEpochCloseAfterReloadDoesNotReviveSynthesis(t *testing.T) {
	dir := testStateDir(t)
	const tid = "th-closed-epoch"
	s := newStudioState("", dir)
	s.upsertTurn(tid, "trio", threadTurn{ID: "t", RunID: "r", Synthesis: "retired",
		Seats: []threadSeatTurn{{Role: "lead", Status: "done", Output: "retired"}}})
	if _, err := s.tryCloseSliceGovernance(tid, "retired", "", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.tryClearSeatContext(tid, "lead"); err != nil {
		t.Fatal(err)
	}
	s = newStudioState("", dir)
	lc, err := s.tryCloseSliceGovernance(tid, "", "", true)
	if err != nil || strings.Contains(lc.CompactedBrief, "retired") || !lc.HandoffCleared["lead"] {
		t.Fatalf("old handoff revived: %+v %v", lc, err)
	}
	s.upsertTurn(tid, "trio", threadTurn{ID: "t2", RunID: "r2", Prompt: "current"})
	th := newStudioState("", dir).getThread(tid)
	if strings.Contains(prependLifecycleContext(th, "lead", "now"), "retired") ||
		!strings.Contains(prependLifecycleContext(th, "deputy_a", "now"), "retired") {
		t.Fatal("manual clear must isolate only its own role")
	}
}
