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
	briefStatus(t, f.send(f.request(t, "POST", logoutPath, struct{}{})), 200)
	changeTestPage(f.app)
	raw := f.send(f.request(t, "GET", runnerList, nil)).Body.String()
	if !strings.Contains(raw, started.ID) {
		t.Fatal("test missing after pairing again")
	}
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
	other, closeOther := app.beginSeat(context.Background(), "other", "other:s0:lead", "lead", "sim:offline")
	defer closeOther()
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
	if ctx.Err() != context.Canceled || sibling.Err() != context.Canceled || app.endSeat(ctx, nil) {
		t.Fatal("stop ownership")
	}
	if app.endSeat(sibling, nil) || other.Err() != nil || !app.endSeat(other, nil) {
		t.Fatal("cancellation must cover exactly the matching run")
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

func TestCancelAfterRefreshAndPair(t *testing.T) {
	f := streamControlFixture(t)
	started, finished := make(chan struct{}), make(chan struct{})
	f.app.execSeatHook = func(ctx context.Context, _ seatExecSpec, emit deltaFunc) error {
		close(started)
		<-ctx.Done()
		emit("late", false)
		return ctx.Err()
	}
	req := f.request(t, "POST", "/api/v1/stream", streamRequest{
		Prompt: "local", Mode: "solo", Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}},
	})
	page, refresh := context.WithCancel(req.Context())
	defer refresh()
	defer f.app.controls.shutdown()
	go func() {
		defer close(finished)
		f.send(req.WithContext(page))
	}()
	awaitStream(t, started)
	before := f.callRunner(t, runnerList, nil, 200).Processes[0]
	refresh()
	changeTestPage(f.app)
	list := f.callRunner(t, runnerList, nil, 200)
	if list.Running != 1 || len(list.Processes) != 1 || list.Processes[0].ID != before.ID {
		t.Fatal("running seat lost after refresh")
	}
	const path = "/api/v1/stream/stop"
	key := map[string]string{"run_id": before.RunID, "role": before.Role}
	unsigned := f.request(t, "POST", path, key)
	unsigned.Header.Del("Cookie")
	briefStatus(t, f.send(unsigned), 401)
	for _, want := range []int{202, 200} {
		w := f.send(f.request(t, "POST", path, key))
		var ack stopResult
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &ack) != nil || ack.ID != before.ID ||
			!ack.Accepted || ack.ReapConfirmed != (want == 200) || ack.Stopped != (want == 200) {
			t.Fatal(w.Code, w.Body.String())
		}
		awaitStream(t, finished)
	}
}

func TestCancelPreferActiveAndFinishOnce(t *testing.T) {
	a := makeBriefTestApp(t)
	old, release := a.beginSeat(t.Context(), "r", "old", "lead", "sim:offline")
	if !a.endSeat(old, nil) {
		t.Fatal("first completion")
	}
	release()
	if a.endSeat(old, context.Canceled) || currentExecution(old).proc.State != "done" {
		t.Fatal("duplicate completion changed result")
	}
	a.controls.mu.Lock()
	currentExecution(old).finishLocked()
	a.controls.mu.Unlock()
	active, cancel := a.beginSeat(t.Context(), "r", "new", "lead", "sim:offline")
	defer cancel()
	key := stopTarget{run: "r", role: "lead"}
	browser := key
	browser.owner[0] = 1
	if list, _, _ := a.controls.snapshot(browser.owner); len(list) != 0 {
		t.Fatal("CLI entry visible to browser")
	}
	if _, status := a.controls.stop(browser); status != 404 || active.Err() != nil {
		t.Fatal("browser stopped CLI entry")
	}
	ack, status := a.controls.stop(key)
	if status != 202 || ack.ID != currentExecution(active).proc.ID || active.Err() != context.Canceled {
		t.Fatal("did not prefer the live seat", status)
	}
	a.endSeat(active, nil)
	a.controls.shutdown()
}

func TestCancelPruneUnresolved(t *testing.T) {
	now := time.Now()
	h := &controlHub{}
	live := &execution{failed: true}
	h.entries = append(h.entries, live)
	for i := range 150 {
		h.entries = append(h.entries, &execution{done: i%2 == 0, failed: i%2 == 0,
			proc: managedProcess{EvidencePending: i%2 != 0, EndedAt: now.Add(-time.Duration(i) * time.Second)}})
	}
	newest, last := h.entries[1], h.entries[64]
	h.prune(now)
	if len(h.entries) != 65 || h.entries[0] != live || h.entries[1] != newest || h.entries[64] != last {
		t.Fatal("expected active entry and newest 64 unresolved records")
	}
	h.prune(now.Add(time.Hour))
	if len(h.entries) != 1 || h.entries[0] != live {
		t.Fatal("expiry removed active work or retained stale evidence")
	}
}

func TestWebControlStopBetweenDraftAndCrossExam(t *testing.T) {
	f := streamControlFixture(t)
	var calls atomic.Int32
	f.app.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
		calls.Add(1)
		emit("draft", false)
		return nil
	}
	req := f.request(t, "POST", "/api/v1/stream", streamRequest{
		ThreadID: "th-stream-stop", Prompt: "review", Mode: "trio", Pipeline: "converge",
		Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}, {Role: "deputy_a", Route: "sim:offline"}},
	})
	rec := &sseInterceptRecorder{ResponseRecorder: httptest.NewRecorder()}
	var cancelled bool
	rec.onWrite = func(events string) {
		if cancelled || strings.Count(events, "event: seat_done") != 2 {
			return
		}
		h := &f.app.controls
		h.mu.Lock()
		id := h.entries[0].proc.RunID
		run := h.runs[id]
		h.mu.Unlock()
		w := f.send(f.request(t, "POST", "/api/v1/stream/stop", map[string]string{"run_id": id}))
		cancelled = confirmedRunStop(w) && run != nil && run.ctx.Err() == context.Canceled
	}
	f.handler.ServeHTTP(rec, req)
	out := rec.Body.String()
	if !cancelled || calls.Load() != 2 || len(f.app.controls.runs) != 0 ||
		strings.Contains(out, `"phase":"cross_exam"`) || !strings.Contains(out, `"complete":false`) {
		t.Fatalf("draft stop failed: cancelled=%v calls=%d body=%s", cancelled, calls.Load(), out)
	}
	assertStoppedCrossExam(t, f, "th-stream-stop", &calls)
}

func TestWebControlSeatStopCancelsBatchProbe(t *testing.T) {
	f := streamControlFixture(t)
	var calls atomic.Int32
	f.app.execSeatHook = func(context.Context, seatExecSpec, deltaFunc) error {
		calls.Add(1)
		return nil
	}
	var cancelled bool
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/ps" {
			t.Error("unexpected dispatch")
			return
		}
		list := f.callRunner(t, runnerList, nil, 200)
		if list.Running != 2 {
			t.Fatal("drafts not registered before preflight")
		}
		id := list.Processes[0].RunID
		stop := f.send(f.request(t, "POST", "/api/v1/stream/stop", map[string]string{"run_id": id, "role": "lead"}))
		cancelled = stop.Code == 202 && r.Context().Err() == context.Canceled
		ollamaFixture(t, w, r, "qwen3:8b", 32768)
	}))
	w := f.send(f.request(t, "POST", "/api/v1/stream", streamRequest{
		Prompt: "batch", Mode: "trio", Pipeline: "converge",
		Seats: []streamSeatReq{{Role: "lead", Route: "api:deepseek"}, {Role: "deputy_a", Route: "local:ollama", Model: "qwen3:8b"}},
	}))
	if !cancelled || calls.Load() != 0 || strings.Contains(w.Body.String(), `"phase":"cross_exam"`) {
		t.Fatalf("preflight survived stop: cancelled=%v calls=%d status=%d", cancelled, calls.Load(), w.Code)
	}
	for _, p := range f.callRunner(t, runnerList, nil, 200).Processes {
		if p.State != "stopped" || !p.ReapConfirmed {
			t.Fatal("draft not cancelled", p)
		}
	}
}

func TestControlHubRunLifetime(t *testing.T) {
	h := &controlHub{}
	owner := [32]byte{1}
	page, refresh := context.WithCancel(context.WithValue(t.Context(), webIdentityKey{}, webIdentity{session: owner}))
	first, endFirst := h.beginRun(page, "r")
	second, endSecond := h.beginRun(page, "r")
	refresh()
	endFirst()
	endFirst()
	if first.Err() != nil || second.Err() != nil || h.runs["r"].refs != 1 {
		t.Fatal("refresh or double release closed the run")
	}
	if _, status := h.stop(stopTarget{run: "r"}); status != 404 || second.Err() != nil {
		t.Fatal("zero identity reached a browser run")
	}
	if _, status := h.stop(stopTarget{owner: owner, run: "r", role: "unknown"}); status != 404 || second.Err() != nil {
		t.Fatal("invalid seat stopped the run")
	}
	other, endOther := h.beginRun(page, "other")
	if ack, status := h.stop(stopTarget{owner: [32]byte{2}, run: "r"}); status != 200 ||
		!ack.Accepted || !ack.Stopped || !ack.ReapConfirmed || ack.ProgressState != progressCancelled ||
		second.Err() != context.Canceled || other.Err() != nil {
		t.Fatal("wrong cancellation scope")
	}
	late, endLate := h.beginRun(page, "r")
	if late.Err() != context.Canceled {
		t.Fatal("stopped run restarted")
	}
	endLate()
	endSecond()
	h.shutdown()
	endOther()
	closed, endClosed := h.beginRun(page, "closed")
	endClosed()
	if other.Err() != context.Canceled || closed.Err() != context.Canceled || len(h.runs) != 0 {
		t.Fatal("shutdown did not close run registration")
	}
}

func TestControlHubRetainsUnconfirmedWriteLock(t *testing.T) {
	h := &controlHub{}
	now := time.Now()
	held := &execution{done: true, failed: true, holdsWriteLock: true,
		proc: managedProcess{ID: "held", Kind: "test_evidence", State: "failed", EndedAt: now.Add(-3 * time.Hour)}}
	for range 100 {
		h.entries = append(h.entries, &execution{done: true, failed: true, proc: managedProcess{EndedAt: now}})
	}
	h.entries = append(h.entries, held)
	list, _, pending := h.snapshot([32]byte{})
	if len(list) != 65 || pending != 65 || list[64].ID != "held" || list[64].CleanupState != "cleanup_unconfirmed" {
		t.Fatal("lost blocking worktree or ordinary failure quota", len(list), pending)
	}
	h.mu.Lock()
	held.holdsWriteLock = false
	h.prune(now)
	h.mu.Unlock()
	if len(h.entries) != 64 {
		t.Fatal("released lock blocked expiry")
	}
}

func TestWebControlRunnerWriteLockLifetime(t *testing.T) {
	f := newRunnerFixture(t, "sleep")
	p := f.callRunner(t, runnerRun, runPreset("pytest"), 202).Process
	h := &f.app.controls
	holds := func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, e := range h.entries {
			if e.proc.ID == p.ID {
				return e.holdsWriteLock
			}
		}
		t.Fatal("runner entry missing")
		return false
	}
	if !holds() || !f.app.studio.ownsMeshWrite(p.Worktree, p.ID) {
		t.Fatal("running test lacks write lock")
	}
	f.callRunner(t, runnerKill, map[string]string{"id": p.ID}, 202)
	f.assertStopped(t, p, "user_kill")
	if holds() || f.app.studio.ownsMeshWrite(p.Worktree, p.ID) {
		t.Fatal("confirmed cleanup retained the lock")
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
