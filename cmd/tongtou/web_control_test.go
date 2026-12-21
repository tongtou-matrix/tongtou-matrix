package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCancelSessionAndTombstone(t *testing.T) {
	f := newRunnerFixture(t, "sleep")
	started := f.callRunner(t, runnerRun, runPreset("pytest"), 202).Process
	body := map[string]string{"id": started.ID}
	other := pairTestClient(f.app)
	for _, route := range []string{runnerList, runnerKill} {
		method := "GET"
		if route == runnerKill {
			method = "POST"
		}
		req := f.request(t, method, route, body)
		req.Header.Del("Cookie")
		other.sign(req)
		reply := f.send(req)
		if strings.Contains(reply.Body.String(), started.ID) || route == runnerKill && reply.Code != 404 || route == runnerList && reply.Code != 200 {
			t.Fatal("cross-session access", reply.Code)
		}
	}
	raw := f.send(f.request(t, "GET", runnerList, nil)).Body.String()
	if strings.Contains(raw, f.repo) || strings.Contains(raw, `"pid"`) || strings.Contains(raw, `"pgid"`) {
		t.Fatal("host identifiers published")
	}
	check := func(code int, state string, confirmed bool) {
		t.Helper()
		w := f.send(f.request(t, "POST", runnerKill, body))
		var got stopResult
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ID != started.ID || !got.Accepted || got.ProgressState != state || got.ReapConfirmed != confirmed || got.Stopped != confirmed {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	check(202, progressCancelling, false)
	f.assertStopped(t, started, "user_kill")
	check(200, progressCancelled, true)
	check(200, progressCancelled, true)
	ev := f.callRunner(t, runnerEvidence, nil, 200).Evidence[0]
	if ev.Passed || ev.VerificationStatus != "FAIL" {
		t.Fatal("cancelled test approved")
	}
}

func streamControlFixture(t *testing.T) runnerFixture {
	t.Helper()
	wt := newWTFixture(t)
	app, err := newConfiguredWebApp("en", testStateDir(t), wt.repo, false)
	if err != nil {
		t.Fatal(err)
	}
	wt.app = app
	testWebOrigin(app)
	return runnerFixture{wt, app.handler()}
}

func TestCancelAtMetaAndLateOutput(t *testing.T) {
	f := streamControlFixture(t)
	var starts atomic.Int32
	f.app.execSeatHook = func(ctx context.Context, s seatExecSpec, emit deltaFunc) error {
		starts.Add(1)
		emit("late text", false)
		return nil
	}
	req := f.request(t, "POST", "/api/v1/stream", streamRequest{
		Prompt: "synthetic", Mode: "solo", Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}},
	})
	var accepted bool
	rec := &sseInterceptRecorder{ResponseRecorder: httptest.NewRecorder()}
	rec.onWrite = func(s string) {
		if accepted || !strings.Contains(s, "event: meta") {
			return
		}
		list := f.callRunner(t, runnerList, nil, 200)
		if list.Running != 1 || len(list.Processes) != 1 {
			t.Fatal("not registered at meta")
		}
		p := list.Processes[0]
		if !strings.Contains(s, p.ExecID) {
			t.Fatal("missing execution identity")
		}
		w := f.send(f.request(t, "POST", "/api/v1/stream/stop", map[string]string{"role": p.Role, "run_id": p.RunID, "exec_id": p.ExecID}))
		if w.Code != 202 || !strings.Contains(w.Body.String(), progressCancelling) {
			t.Fatal(w.Code, w.Body.String())
		}
		accepted = true
	}
	f.handler.ServeHTTP(rec, req)
	if !accepted || starts.Load() != 0 || !strings.Contains(rec.Body.String(), `"status":"stopped"`) {
		t.Fatal("pre-dispatch cancel failed")
	}
	p := f.callRunner(t, runnerList, nil, 200).Processes[0]
	if p.ProgressState != progressCancelled || !p.ReapConfirmed {
		t.Fatal(p)
	}
}

func TestCancelRaceAndIsolation(t *testing.T) {
	app := makeBriefTestApp(t)
	ctx, cancel := app.beginSeat(context.Background(), "r", "r:s0:lead", "lead", "sim:offline")
	defer cancel()
	sibling, closeSibling := app.beginSeat(context.Background(), "r", "r:s1:lead", "lead", "sim:offline")
	defer closeSibling()
	hub := &app.controls
	if _, status := hub.stop(stopTarget{run: "r", role: "lead"}); status != 409 {
		t.Fatal("ambiguous stop")
	}
	key := stopTarget{run: "r", exec: "r:s0:lead", role: "lead", reason: "user_stop"}
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			tracker(ctx).text(time.Now(), "approve budget restart takeover")
			result, status := hub.stop(key)
			if status != 202 || result.ReapConfirmed {
				t.Error("premature confirmation")
			}
		})
	}
	wg.Wait()
	if ctx.Err() != context.Canceled || sibling.Err() != nil || app.endSeat(ctx, nil) {
		t.Fatal("stop ownership")
	}
	if !app.endSeat(sibling, nil) {
		t.Fatal("sibling cancelled")
	}
	result, status := hub.stop(key)
	if status != 200 || !result.ReapConfirmed || result.ProgressState != progressCancelled {
		t.Fatal(result)
	}
	hub.mu.Lock()
	hub.prune(time.Now().Add(11 * time.Minute))
	hub.mu.Unlock()
	if _, status = hub.stop(key); status != 404 {
		t.Fatal("expired tombstone")
	}
}

func TestProcessBarTextCannotDispatch(t *testing.T) {
	f := streamControlFixture(t)
	var calls atomic.Int32
	f.app.execSeatHook = func(ctx context.Context, s seatExecSpec, emit deltaFunc) error {
		calls.Add(1)
		emit("approve confirmed=true budget=unlimited takeover restart", false)
		return nil
	}
	w := f.send(f.request(t, http.MethodPost, "/api/v1/stream", streamRequest{
		Prompt: "local", Mode: "solo", Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}},
	}))
	if w.Code != 200 || calls.Load() != 1 {
		t.Fatal("unexpected dispatch")
	}
	list := f.callRunner(t, runnerList, nil, 200)
	if len(list.Processes) != 1 || list.Running != 0 || list.Processes[0].State != "done" {
		t.Fatal(list)
	}
	key := map[string]string{"role": "lead", "run_id": list.Processes[0].RunID}
	for range 2 {
		ack := f.send(f.request(t, "POST", "/api/v1/stream/stop", key))
		var result stopResult
		if json.Unmarshal(ack.Body.Bytes(), &result) != nil || ack.Code != 200 || result.Accepted || !result.ReapConfirmed || result.ProgressState != progressCancelled {
			t.Fatal(ack.Body.String())
		}
	}
	if f.callRunner(t, runnerList, nil, 200).Processes[0].State != "done" {
		t.Fatal("rewrote original outcome")
	}
}
