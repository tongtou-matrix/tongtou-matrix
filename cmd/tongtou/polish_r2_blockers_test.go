package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type sseInterceptRecorder struct {
	*httptest.ResponseRecorder
	mu          sync.Mutex
	onWrite     func(allText string)
	triggered   bool
	accumulated strings.Builder
}

func (r *sseInterceptRecorder) Write(b []byte) (int, error) {
	n, err := r.ResponseRecorder.Write(b)
	r.mu.Lock()
	r.accumulated.Write(b)
	all := r.accumulated.String()
	cb := r.onWrite
	already := r.triggered
	r.mu.Unlock()
	if cb != nil && !already {
		cb(all)
	}
	return n, err
}

func (r *sseInterceptRecorder) Flush() {
	r.ResponseRecorder.Flush()
}

func postJSON(handler http.HandlerFunc, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func callStopSeat(app *webApp, execID, role string) (int, bool) {
	rec := postJSON(app.serveStopSeat, "/api/v1/stream/stop", `{"exec_id":"`+execID+`","role":"`+role+`"}`)
	var resp struct {
		Accepted bool `json:"accepted"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec.Code, resp.Accepted
}

func TestR2P01PeerBridgeLinearizableStopBothPipelines(t *testing.T) {
	execIDRe := regexp.MustCompile(`"exec_id":"([^"]+:d\d+:deputy_a)"`)

	for _, pipeline := range []string{"blind", "converge"} {
		t.Run("StopWinsAfterDisconnect_"+pipeline, func(t *testing.T) {
			testStopAfterPeerDisconnect(t, pipeline)
		})

		t.Run("StopWinsBeforeCompletion_"+pipeline, func(t *testing.T) {
			dir := testStateDir(t)
			app, err := newConfiguredWebApp("zh-CN", dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			app.listenAddr = "127.0.0.1:0"
			var stopConfirmed atomic.Bool
			var depExecID atomic.Value
			rec := &sseInterceptRecorder{ResponseRecorder: httptest.NewRecorder()}
			rec.onWrite = func(all string) {
				if m := execIDRe.FindStringSubmatch(all); len(m) == 2 {
					depExecID.Store(m[1])
				}
			}
			app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
				switch spec.Role {
				case "lead":
					if spec.PeerTool != nil {
						_, _ = spec.PeerTool(ctx, "deputy_a", "blind review task", false)
					}
					emit("lead summary", false)
				case "deputy_a":
					emit("partial deputy output", false)
					eid, _ := depExecID.Load().(string)
					if code, stopped := callStopSeat(app, eid, "deputy_a"); code == http.StatusAccepted && stopped {
						stopConfirmed.Store(true)
					}
				default:
					emit("ok", false)
				}
				return nil
			}
			tid := "th-r2p01stop-" + pipeline
			body := `{"thread_id":"` + tid + `","prompt":"check","mode":"trio","pipeline":"` + pipeline + `","seats":[{"role":"lead","route":"api:deepseek"}],"peer_seats":[{"role":"deputy_a","route":"api:gemini","model":"gemini-4-neon"}]}`
			app.serveStream(rec, httptest.NewRequest(http.MethodPost, "/api/v1/stream", bytes.NewBufferString(body)))
			if !stopConfirmed.Load() {
				t.Fatalf("expected asynchronous stop acceptance (pipeline=%s)", pipeline)
			}
			sseBody := rec.Body.String()
			if strings.Contains(sseBody, `"stage_id":"peer-reply"`) {
				t.Fatalf("P01 regression: stopped peer emitted peer-reply envelope (pipeline=%s)", pipeline)
			}
			if strings.Contains(sseBody, `"complete":true`) {
				t.Fatalf("P01 regression: stream reported complete=true after peer stop (pipeline=%s)", pipeline)
			}
			reloaded, err := newConfiguredWebApp("zh-CN", dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			th := reloaded.studio.getThread(tid)
			if th == nil || len(th.Turns) != 1 {
				t.Fatalf("expected persisted thread with 1 turn, got %+v", th)
			}
			foundDep := false
			for _, st := range th.Turns[0].Seats {
				if st.Role == "deputy_a" {
					foundDep = true
					if st.Status != "stopped" {
						t.Fatalf("P01 regression: reloaded deputy_a status=%q, want stopped", st.Status)
					}
				}
			}
			if !foundDep || th.Turns[0].Converged || (th.Lifecycle != nil && th.Lifecycle.SlicesClosed != 0) {
				t.Fatalf("P01 regression: foundDep=%v converged=%v lc=%+v", foundDep, th.Turns[0].Converged, th.Lifecycle)
			}
		})

		t.Run("CompletionWinsBeforePeerReplyStopReturnsFalse_"+pipeline, func(t *testing.T) {
			dir := testStateDir(t)
			app, err := newConfiguredWebApp("zh-CN", dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			app.listenAddr = "127.0.0.1:0"
			var stopCalled, stopResult atomic.Bool
			rec := &sseInterceptRecorder{ResponseRecorder: httptest.NewRecorder()}
			rec.onWrite = func(all string) {
				if !strings.Contains(all, `"stage_id":"peer-reply"`) {
					return
				}
				m := execIDRe.FindStringSubmatch(all)
				if len(m) != 2 {
					return
				}
				rec.mu.Lock()
				if rec.triggered {
					rec.mu.Unlock()
					return
				}
				rec.triggered = true
				rec.mu.Unlock()
				stopCalled.Store(true)
				if code, stopped := callStopSeat(app, m[1], "deputy_a"); code == http.StatusOK {
					stopResult.Store(stopped)
				}
			}
			app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
				switch {
				case spec.Role == "lead" && spec.PeerTool != nil:
					_, _ = spec.PeerTool(ctx, "deputy_a", "blind review task", false)
					emit("lead final draft", false)
				case strings.Contains(spec.Prompt, "第四阶") || strings.Contains(spec.Prompt, "Phase 4"):
					emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: ok"), false)
				default:
					emit("concrete peer output", false)
				}
				return nil
			}
			tid := "th-r2p01win-" + pipeline
			body := `{"thread_id":"` + tid + `","prompt":"check","mode":"trio","pipeline":"` + pipeline + `","seats":[{"role":"lead","route":"api:deepseek"}],"peer_seats":[{"role":"deputy_a","route":"api:gemini","model":"gemini-4-neon"}]}`
			app.serveStream(rec, httptest.NewRequest(http.MethodPost, "/api/v1/stream", bytes.NewBufferString(body)))
			if !stopCalled.Load() {
				t.Fatalf("expected peer-reply hook to invoke serveStopSeat (pipeline=%s)", pipeline)
			}
			if stopResult.Load() {
				t.Fatalf("P01 regression: stop after peer-reply returned stopped=true despite completion winning (pipeline=%s)", pipeline)
			}
			app.studio.runMu.RLock()
			leaked := len(app.studio.seatCancels)
			app.studio.runMu.RUnlock()
			if leaked != 0 {
				t.Fatalf("expected 0 leaked seatCancels, got %d", leaked)
			}
		})
	}
}

func TestR2P02PostLockRereadAndMandatoryCloseStepVersion(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid, runID := "th-r2p02-01", "run-r2p02-01"
	steps := []taskStepItem{
		{Index: 1, Title: "Step 1", Objective: "one", Status: "active"},
		{Index: 2, Title: "Step 2", Objective: "two", Status: "pending"},
		{Index: 3, Title: "Step 3", Objective: "three", Status: "pending"},
	}
	app.studio.initThreadSteps(tid, "", "big task", steps)
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "turn-1", RunID: runID, Prompt: "step 1", Mode: "trio",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "sim:offline", Label: "Lead", Model: "offline", Provider: "simulated", Status: "done", Output: "lead s1"},
			{Role: "deputy_a", Route: "sim:offline", Label: "Dep A", Model: "offline", Provider: "simulated", Status: "done", Output: "dep a s1"},
		},
	})

	// 1. Omitted expected_slices_closed must return HTTP 400.
	if recMissing := postJSON(app.serveCloseStep, "/api/v1/lifecycle/close-step", `{"thread_id":"`+tid+`"}`); recMissing.Code != http.StatusBadRequest {
		t.Fatalf("P02 regression: omitted expected_slices_closed returned %d, want 400", recMissing.Code)
	}

	// 2. Pre-lock draft collection before manual close-step (exact Codex R2 interleaving).
	preTh := app.studio.getThread(tid)
	_, staleDrafts := collectThreadMultiSeatDrafts(preTh, runID)
	if len(staleDrafts) != 2 {
		t.Fatalf("expected 2 pre-lock drafts, got %d", len(staleDrafts))
	}

	// Manual close-step succeeds with expected_slices_closed=0 -> SlicesClosed=1.
	if recClose := postJSON(app.serveCloseStep, "/api/v1/lifecycle/close-step", `{"thread_id":"`+tid+`","expected_slices_closed":0}`); recClose.Code != http.StatusOK {
		t.Fatalf("expected 200 on close-step v0, got %d (%s)", recClose.Code, recClose.Body.String())
	}
	// Repeating same expected_slices_closed=0 must return HTTP 409.
	if recDup := postJSON(app.serveCloseStep, "/api/v1/lifecycle/close-step", `{"thread_id":"`+tid+`","expected_slices_closed":0}`); recDup.Code != http.StatusConflict {
		t.Fatalf("P02 regression: repeated expected_slices_closed=0 returned %d, want 409", recDup.Code)
	}

	// 3. Passing stale pre-lock drafts into runCrossExamAndVerdict after acquiring locks must exit cleanly without advancing SlicesClosed.
	byRoute := map[string]studioModel{}
	for _, m := range app.studio.models() {
		byRoute[m.Route] = m
	}
	app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
		t.Fatalf("P02 regression: stale pre-lock cross-exam invoked model %s", spec.Role)
		return nil
	}
	cxRec := httptest.NewRecorder()
	sse := &sseWriter{w: cxRec, flush: cxRec}
	convOK, convErr := app.runCrossExamAndVerdict(context.Background(), sse, tid, runID, "zh-CN", "", staleDrafts, byRoute, "cx-stale")
	if convErr != nil || convOK {
		t.Fatalf("P02 regression: stale pre-lock runCrossExamAndVerdict returned ok=%v err=%v", convOK, convErr)
	}

	reloaded, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	finalTh := reloaded.studio.getThread(tid)
	if finalTh.Lifecycle.SlicesClosed != 1 || finalTh.Lifecycle.ActiveStep != 2 {
		t.Fatalf("P02 regression: expected SlicesClosed=1 ActiveStep=2 after stale cross-exam, got %+v", finalTh.Lifecycle)
	}
}

func TestR2P04NonNilEmptyMapIsolationOnSaveFailure(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-r2p04-01"
	app.studio.upsertTurn(tid, "quad", threadTurn{
		ID: "turn-1", RunID: "run-1", Prompt: "blade check", Mode: "quad",
		Seats: []threadSeatTurn{{Role: "blade", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "ok"}},
	})
	lc1, err := app.studio.tryRecordTurnLifecycle(tid, "blade check", "blind", []threadSeatTurn{
		{Role: "blade", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "ok", Tokens: 10000},
	})
	if err != nil || lc1.ClaudeLastActive["blade"] <= 0 {
		t.Fatalf("expected blade Claude timestamp recorded, got lc=%+v err=%v", lc1, err)
	}
	// Clear blade -> leaves non-nil empty ClaudeLastActive map.
	if _, _, err := app.studio.tryClearSeatContext(tid, "blade"); err != nil {
		t.Fatal(err)
	}
	snapBefore := app.studio.getThread(tid)
	if len(snapBefore.Lifecycle.ClaudeLastActive) != 0 || snapBefore.Lifecycle.ClaudeLastActiveUnix != 0 {
		t.Fatalf("expected clean snapshot after blade clear, got %+v", snapBefore.Lifecycle)
	}

	// Break stateDir so persistence fails.
	backupDir := dir + ".bak"
	if err := os.Rename(dir, backupDir); err != nil {
		t.Fatal(err)
	}
	restored := false
	defer func() {
		if !restored {
			_ = os.Rename(backupDir, dir)
		}
	}()

	if _, lcErr := app.studio.tryRecordTurnLifecycle(tid, "fail turn", "blind", []threadSeatTurn{
		{Role: "blade", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "ok", Tokens: 15000},
	}); lcErr == nil {
		t.Fatal("expected tryRecordTurnLifecycle to fail when stateDir unavailable")
	}

	// Assert BOTH prior snapshot AND current in-memory thread remain completely clean.
	if len(snapBefore.Lifecycle.ClaudeLastActive) != 0 || snapBefore.Lifecycle.ClaudeLastActive["blade"] != 0 {
		t.Fatalf("P04 regression: prior getThread snapshot mutated through shared empty map: %+v", snapBefore.Lifecycle.ClaudeLastActive)
	}
	inMem := app.studio.getThread(tid)
	if len(inMem.Lifecycle.ClaudeLastActive) != 0 || inMem.Lifecycle.ClaudeLastActiveUnix != 0 {
		t.Fatalf("P04 regression: in-memory thread mutated on save failure: %+v", inMem.Lifecycle)
	}

	if err := os.Rename(backupDir, dir); err != nil {
		t.Fatal(err)
	}
	restored = true
	reloaded, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	diskTh := reloaded.studio.getThread(tid)
	if len(diskTh.Lifecycle.ClaudeLastActive) != 0 || diskTh.Lifecycle.ClaudeLastActiveUnix != 0 {
		t.Fatalf("expected reloaded disk state clean, got %+v", diskTh.Lifecycle)
	}
}

func TestR2P07LegacyCutMigrationAndPostEvictionResetTurnIdx(t *testing.T) {
	t.Run("LegacyClearedTurnIdxMigratedBeforeAppendingNewMarker", func(t *testing.T) {
		dir := testStateDir(t)
		tid := "th-r2p07-legacy"
		legacy := []*studioThread{{
			ID:             tid,
			Title:          "Legacy Thread",
			Mode:           "trio",
			ClearedTurnIdx: map[string]int{"deputy_a": 1, "deputy_b": 1},
			Turns: []threadTurn{
				{ID: "t1", RunID: "r1", Prompt: "turn 1", Mode: "trio", Seats: []threadSeatTurn{{Role: "deputy_a", Status: "done", Output: "a1"}}},
				{ID: "t2", RunID: "r2", Prompt: "turn 2", Mode: "trio", Seats: []threadSeatTurn{{Role: "deputy_a", Status: "done", Output: "a2"}}},
			},
		}}
		raw, err := json.Marshal(legacy)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "threads.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}

		app, err := newConfiguredWebApp("zh-CN", dir, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if _, idx, err := app.studio.tryClearSeatContext(tid, "deputy_a"); err != nil || idx != 2 {
			t.Fatalf("legacy clear failed: idx=%d err=%v", idx, err)
		}
		zero := 0
		if _, _, idx, err := app.studio.tryCloseSliceGovernanceGuarded(tid, "sealed", "", false, &zero); err != nil || idx != 2 {
			t.Fatalf("legacy close-step failed: idx=%d err=%v", idx, err)
		}

		reloaded, err := newConfiguredWebApp("zh-CN", dir, "", false)
		if err != nil {
			t.Fatal(err)
		}
		th := reloaded.studio.getThread(tid)
		for _, role := range []string{"deputy_a", "deputy_b"} {
			got := th.ResetMarkers[role]
			if len(got) != 2 || got[0] != 1 || got[1] != 2 {
				t.Fatalf("P07 legacy migration regression: role=%s ResetMarkers=%v, want [1 2]", role, got)
			}
		}
	})

	t.Run("PostEvictionResetTurnIdxMatchesPersistedMarkersAndLifecycle", func(t *testing.T) {
		makeNearCapApp := func(t *testing.T, tid string) (string, *webApp) {
			t.Helper()
			dir := testStateDir(t)
			// Two ~5.999 MiB turns (~11.998 MiB total) so adding clear/close metadata triggers 12 MiB turn-0 eviction.
			big := strings.Repeat("x", (6<<20)-1024)
			seed := []*studioThread{{
				ID: tid, Title: "Near Cap", Mode: "trio",
				Turns: []threadTurn{
					{ID: "t1", RunID: "r1", Prompt: "big turn 1", Mode: "trio", Seats: []threadSeatTurn{
						{Role: "lead", Route: "sim:offline", Status: "done", Output: big},
						{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "ok"},
					}},
					{ID: "t2", RunID: "r2", Prompt: "big turn 2", Mode: "trio", Seats: []threadSeatTurn{
						{Role: "lead", Route: "sim:offline", Status: "done", Output: big},
						{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "ok"},
					}},
				},
			}}
			raw, err := json.Marshal(seed)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "threads.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			app, err := newConfiguredWebApp("zh-CN", dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			if th := app.studio.getThread(tid); th == nil || len(th.Turns) != 2 {
				t.Fatalf("setup expected 2 turns before eviction, got %+v", th)
			}
			return dir, app
		}

		// Case 1: clear-seat triggers eviction of turn 0 -> response reset_turn_idx MUST be 1.
		dir1, app1 := makeNearCapApp(t, "th-r2p07-evict-clear")
		app1.studio.mu.Lock()
		app1.studio.threads[0].Turns[1].Prompt = strings.Repeat("p", 4096)
		app1.studio.mu.Unlock()
		recClear := postJSON(app1.serveThreadClearSeat, "/api/v1/threads/clear-seat", `{"thread_id":"th-r2p07-evict-clear","role":"deputy_a"}`)
		if recClear.Code != http.StatusOK {
			t.Fatalf("clear-seat failed: %d %s", recClear.Code, recClear.Body.String())
		}
		var clearResp struct {
			ResetTurnIdx int `json:"reset_turn_idx"`
		}
		if err := json.Unmarshal(recClear.Body.Bytes(), &clearResp); err != nil {
			t.Fatal(err)
		}
		rel1, err := newConfiguredWebApp("zh-CN", dir1, "", false)
		if err != nil {
			t.Fatal(err)
		}
		th1 := rel1.studio.getThread("th-r2p07-evict-clear")
		if len(th1.Turns) != 1 || clearResp.ResetTurnIdx != 1 || len(th1.ResetMarkers["deputy_a"]) != 1 || th1.ResetMarkers["deputy_a"][0] != 1 {
			t.Fatalf("P07 clear eviction mismatch: turns=%d resp=%d markers=%v", len(th1.Turns), clearResp.ResetTurnIdx, th1.ResetMarkers["deputy_a"])
		}

		// Case 2: close-step triggers eviction of turn 0 -> response reset_turn_idx AND LastResetTurnIdx MUST be 1.
		dir2, app2 := makeNearCapApp(t, "th-r2p07-evict-close")
		app2.studio.mu.Lock()
		app2.studio.threads[0].Turns[1].Prompt = strings.Repeat("p", 4096)
		app2.studio.mu.Unlock()
		recClose := postJSON(app2.serveCloseStep, "/api/v1/lifecycle/close-step", `{"thread_id":"th-r2p07-evict-close","expected_slices_closed":0}`)
		if recClose.Code != http.StatusOK {
			t.Fatalf("close-step failed: %d %s", recClose.Code, recClose.Body.String())
		}
		var closeResp struct {
			ResetTurnIdx int             `json:"reset_turn_idx"`
			Lifecycle    threadLifecycle `json:"lifecycle"`
		}
		if err := json.Unmarshal(recClose.Body.Bytes(), &closeResp); err != nil {
			t.Fatal(err)
		}
		rel2, err := newConfiguredWebApp("zh-CN", dir2, "", false)
		if err != nil {
			t.Fatal(err)
		}
		th2 := rel2.studio.getThread("th-r2p07-evict-close")
		if len(th2.Turns) != 1 || closeResp.ResetTurnIdx != 1 || closeResp.Lifecycle.LastResetTurnIdx != 1 || th2.Lifecycle.LastResetTurnIdx != 1 {
			t.Fatalf("P07 close-step eviction mismatch: turns=%d respIdx=%d respLC=%d diskLC=%d",
				len(th2.Turns), closeResp.ResetTurnIdx, closeResp.Lifecycle.LastResetTurnIdx, th2.Lifecycle.LastResetTurnIdx)
		}
		if len(th2.ResetMarkers["deputy_a"]) != 1 || th2.ResetMarkers["deputy_a"][0] != 1 {
			t.Fatalf("P07 close-step markers mismatch: %v", th2.ResetMarkers["deputy_a"])
		}
	})
}

func TestR2MeteringExplicitZeroCachedDoesNotFallbackToTotal3x(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-r2meter-01"
	app.studio.upsertTurn(tid, "trio", threadTurn{ID: "t1", RunID: "r1", Prompt: "m", Mode: "trio"})
	app.studio.recordTurnLifecycle(tid, "t1", "blind", []threadSeatTurn{
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "ok", Tokens: 22000, CachedTokens: 20000, HasCachedTokens: true},
	})
	// Total tokens tripled (22000 -> 66000), but provider explicitly reported CachedTokens=0.
	lcZero := app.studio.recordTurnLifecycle(tid, "t2", "blind", []threadSeatTurn{
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "ok", Tokens: 66000, CachedTokens: 0, HasCachedTokens: true},
	})
	if lcZero.DeputyBCached != 0 || lcZero.DeputyBClearDue3x {
		t.Fatalf("metering regression: explicit 0 cached fell back to total 3x advisory: %+v", lcZero)
	}

	// Non-cached route (HasCachedTokens=false) stays neutral under M02 (no private 3x formula in public repo) while recording total tokens.
	app.studio.recordTurnLifecycle(tid, "t3", "blind", []threadSeatTurn{
		{Role: "deputy_a", Route: "cli:grok", Status: "done", Output: "ok", Tokens: 22000, HasCachedTokens: false},
	})
	lcTotal := app.studio.recordTurnLifecycle(tid, "t4", "blind", []threadSeatTurn{
		{Role: "deputy_a", Route: "cli:grok", Status: "done", Output: "ok", Tokens: 66000, HasCachedTokens: false},
	})
	if lcTotal.DeputyAClearDue3x || lcTotal.DeputyATokens != 66000 {
		t.Fatalf("expected neutral usage tracking (66000) without private 3x advisory, got %+v", lcTotal)
	}
}
