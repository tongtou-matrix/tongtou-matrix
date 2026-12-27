package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestP01StopConfirmedMidRenegotiationWithNilErrBlocksCommit(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid, runID := "th-p01stop01", "run-p01stop01"
	draftSeats := []threadSeatTurn{
		{Role: "lead", Route: "sim:offline", Label: "Lead", Model: "offline", Provider: "simulated", Status: "done", Output: "lead draft"},
		{Role: "deputy_a", Route: "sim:offline", Label: "Deputy A", Model: "offline", Provider: "simulated", Status: "done", Output: "dep draft"},
	}
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "turn-1", RunID: runID, Prompt: "p01 repro", Mode: "trio", Pipeline: "converge", Seats: draftSeats,
	})
	byRoute := map[string]studioModel{}
	for _, m := range app.studio.models() {
		byRoute[m.Route] = m
	}

	var voteCalls atomic.Int32
	var stoppedOK atomic.Bool
	app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
		switch {
		case strings.Contains(spec.Prompt, "第二阶") || strings.Contains(spec.Prompt, "Phase 2"):
			emit("cross exam ok", false)
			return nil
		case strings.Contains(spec.Prompt, "同轮续商归零修正") || strings.Contains(spec.Prompt, "Re-Negotiation"):
			emit("revised synthesis text", false)
			// Simulate user clicking Stop right as last delta arrives, while provider still returns err==nil.
			req := httptest.NewRequest(http.MethodPost, "/api/v1/stream/stop",
				bytes.NewBufferString(fmt.Sprintf(`{"run_id":%q,"role":"lead","exec_id":%q}`, runID, currentExecution(ctx).proc.ExecID)))
			rec := httptest.NewRecorder()
			app.serveStopSeat(rec, req)
			var resp struct {
				Accepted bool `json:"accepted"`
			}
			if rec.Code == http.StatusAccepted && json.Unmarshal(rec.Body.Bytes(), &resp) == nil && resp.Accepted {
				stoppedOK.Store(true)
			}
			return nil
		case strings.Contains(spec.Prompt, "第三阶") || strings.Contains(spec.Prompt, "Phase 3"):
			emit("initial verdict draft", false)
			return nil
		case strings.Contains(spec.Prompt, "第四阶") || strings.Contains(spec.Prompt, "Phase 4"):
			n := voteCalls.Add(1)
			if n == 1 {
				emit("VERDICT: CONTEST\nBLOCKERS: 1\nNOTE: need concrete fix", false)
			} else {
				emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: ok"), false)
			}
			return nil
		default:
			emit("ok", false)
			return nil
		}
	}

	rec := httptest.NewRecorder()
	sse := &sseWriter{w: rec, flush: rec}
	convOK, saveErr := app.runCrossExamAndVerdict(context.Background(), sse, tid, runID, "zh-CN", "", draftSeats, byRoute, runID)
	if saveErr != nil {
		t.Fatalf("unexpected saveErr: %v", saveErr)
	}
	if !stoppedOK.Load() {
		t.Fatal("expected asynchronous stop acceptance")
	}
	if convOK {
		t.Fatal("P01 regression: confirmed stop during renegotiation still converged")
	}
	if got := voteCalls.Load(); int(got) != len(draftSeats) {
		t.Fatalf("P01 regression: expected exactly 1 vote round before stop, got %d", got)
	}
	th := app.studio.getThread(tid)
	if th == nil || len(th.Turns) != 1 {
		t.Fatalf("expected thread with 1 turn, got %+v", th)
	}
	if th.Turns[0].Converged {
		t.Fatal("P01 regression: turn marked Converged=true after confirmed stop")
	}
	if strings.Contains(th.Turns[0].Synthesis, "revised synthesis text") {
		t.Fatalf("P01 regression: stopped renegotiation draft was persisted: %q", th.Turns[0].Synthesis)
	}
	if th.Lifecycle != nil && th.Lifecycle.SlicesClosed != 0 {
		t.Fatalf("P01 regression: SlicesClosed=%d after confirmed stop, want 0", th.Lifecycle.SlicesClosed)
	}
}

func TestP02CloseStepBusyConflictStaleVersionAndIndependentBladePreserved(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid, runID := "th-p02close01", "run-p02close01"
	seats := []threadSeatTurn{
		{Role: "lead", Route: "cli:agy", Label: "Lead", Model: "default", Provider: "google", Status: "done", Output: "lead out"},
		{Role: "deputy_a", Route: "cli:grok", Label: "Dep A", Model: "default", Provider: "xai", Status: "done", Output: "dep a out"},
	}
	app.studio.upsertTurn(tid, "quad", threadTurn{
		ID: "turn-1", RunID: runID, Prompt: "step 1", Mode: "quad", Pipeline: "converge", Seats: seats,
	})
	app.studio.setCLISession(tid, "deputy_a", "cli:grok", "read_only", "grok-sess-01")
	app.studio.setCLISession(tid, "blade", "cli:claude", "read_only", "blade-sess-busy")
	if !app.studio.tryAcquireSeatRun(tid, "blade", "blade-independent-run") {
		t.Fatal("failed to acquire independent blade seat")
	}

	synth := "Concrete step 1 verdict with zero ambiguity."
	if err := app.studio.setSynthesis(tid, runID, synth); err != nil {
		t.Fatal(err)
	}
	sha16, shaErr := sealedDigest(runID, synth)
	if shaErr != nil {
		t.Fatal(shaErr)
	}
	votes := []seatVoteRecord{
		{Role: "lead", Label: "Lead", Provider: "google", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha16},
		{Role: "deputy_a", Label: "Dep A", Provider: "xai", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha16},
	}
	bindTestVotes(app.studio.getThread(tid).Turns[0], votes)
	freezeEmptyMatrix(t, app.studio.stateDir, runID, wholeFileDigest(synth), voteBallotSHA16(votes), reviewBaseFor(app.studio.getThread(tid).Turns[0]))

	// 1. Auto-converge of lead+deputy_a must NOT delete busy blade's CLI session.
	convOK, lc, err := app.studio.commitConvergenceOutcome(tid, runID, synth, sha16, seats, votes, true)
	if err != nil || !convOK {
		t.Fatalf("expected convergence commit ok, got convOK=%v err=%v", convOK, err)
	}
	if lc.SlicesClosed != 1 || lc.LastClosedRunID != runID || lc.DeputyAClears != 1 || lc.BladeClears != 0 {
		t.Fatalf("unexpected lifecycle after auto-close: %+v", lc)
	}
	if got := app.studio.getCLISession(tid, "blade", "cli:claude", "read_only"); got != "blade-sess-busy" {
		t.Fatalf("P02 regression: independent busy blade session was deleted: %q", got)
	}
	if got := app.studio.getCLISession(tid, "deputy_a", "cli:grok", "read_only"); got != "" {
		t.Fatalf("expected participating deputy_a session cleared, got %q", got)
	}

	// 2. Duplicate commit of same runID must NOT advance SlicesClosed twice.
	convOK2, lc2, err := app.studio.commitConvergenceOutcome(tid, runID, synth, sha16, seats, votes, true)
	if err != nil || !convOK2 || lc2.SlicesClosed != 1 {
		t.Fatalf("P02 regression: duplicate run commit changed SlicesClosed: ok=%v lc=%+v err=%v", convOK2, lc2, err)
	}

	// 3. Manual close-step while blade is busy must return HTTP 409.
	reqBusy := httptest.NewRequest(http.MethodPost, "/api/v1/lifecycle/close-step",
		bytes.NewBufferString(`{"thread_id":"`+tid+`","expected_slices_closed":1}`))
	recBusy := httptest.NewRecorder()
	app.serveCloseStep(recBusy, reqBusy)
	if recBusy.Code != http.StatusConflict {
		t.Fatalf("expected 409 when seat busy on manual close-step, got %d (%s)", recBusy.Code, recBusy.Body.String())
	}

	// Release blade; now stale expected_slices_closed=0 must return HTTP 409.
	app.studio.releaseSeatRun(tid, "blade", "blade-independent-run")
	reqStale := httptest.NewRequest(http.MethodPost, "/api/v1/lifecycle/close-step",
		bytes.NewBufferString(`{"thread_id":"`+tid+`","expected_slices_closed":0}`))
	recStale := httptest.NewRecorder()
	app.serveCloseStep(recStale, reqStale)
	if recStale.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale expected_slices_closed, got %d (%s)", recStale.Code, recStale.Body.String())
	}

	// Matching expected_slices_closed=1 when idle succeeds and increments BladeClears consistently.
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/lifecycle/close-step",
		bytes.NewBufferString(`{"thread_id":"`+tid+`","expected_slices_closed":1}`))
	recOK := httptest.NewRecorder()
	app.serveCloseStep(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid idle close-step, got %d (%s)", recOK.Code, recOK.Body.String())
	}
	th := app.studio.getThread(tid)
	if th.Lifecycle.SlicesClosed != 2 || th.Lifecycle.BladeClears != 1 {
		t.Fatalf("expected SlicesClosed=2 and BladeClears=1 after idle close-step, got %+v", th.Lifecycle)
	}
	if got := app.studio.getCLISession(tid, "blade", "cli:claude", "read_only"); got != "" {
		t.Fatalf("expected idle blade session cleared on manual close-step, got %q", got)
	}
}

func TestP03CollectMultiSeatDraftsRespectsClearedTurnIdxAfterCloseStep(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-p03step01"
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "turn-1", RunID: "run-step1", Prompt: "step 1", Mode: "trio",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "sim:offline", Status: "done", Output: "old_lead"},
			{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "old_deputy"},
		},
	})
	if _, err := app.studio.tryCloseSliceGovernance(tid, "step 1 sealed", "", false); err != nil {
		t.Fatal(err)
	}
	// Step 2 writes ONLY a new lead draft; deputy_a has ClearedTurnIdx=1, ClearSeq=0.
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "turn-2", RunID: "run-step2", Prompt: "step 2", Mode: "trio",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "sim:offline", Status: "done", Output: "new_lead"},
		},
	})

	th := app.studio.getThread(tid)
	target, drafts := collectThreadMultiSeatDrafts(th, "run-step2")
	if len(drafts) != 0 {
		t.Fatalf("P03 regression: stale Step 1 deputy leaked into Step 2 multi-seat drafts: %+v", drafts)
	}
	validOnly := collectValidTurnSeats(th, target)
	if len(validOnly) != 1 || validOnly[0].Role != "lead" || validOnly[0].Output != "new_lead" {
		t.Fatalf("expected only new_lead in Step 2 valid seats, got %+v", validOnly)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/cross-exam",
		bytes.NewBufferString(`{"thread_id":"`+tid+`","run_id":"run-step2"}`))
	rec := httptest.NewRecorder()
	app.serveCrossExam(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when only lead drafted in Step 2, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestP04AtomicPersistenceOnClearSeatAndLifecycleFailure(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-p04atomic01"
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "turn-1", RunID: "run-1", Prompt: "save me", Mode: "trio",
		Seats: []threadSeatTurn{{Role: "deputy_a", Route: "cli:grok", Status: "done", Output: "hello"}},
	})
	app.studio.setCLISession(tid, "deputy_a", "cli:grok", "read_only", "grok-keep-01")

	// Move stateDir away temporarily so persistence fails atomically.
	backupDir := dir + ".bak"
	if err := os.Rename(dir, backupDir); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			_ = os.Rename(backupDir, dir)
		}
	}()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/threads/clear-seat",
		bytes.NewBufferString(`{"thread_id":"`+tid+`","role":"deputy_a"}`))
	rec := httptest.NewRecorder()
	app.serveThreadClearSeat(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("P04 regression: expected HTTP 500 when clear-seat fails to persist, got %d", rec.Code)
	}
	th := app.studio.getThread(tid)
	if th.ClearedTurnIdx["deputy_a"] != 0 || th.ClearSeq["deputy_a"] != 0 {
		t.Fatalf("P04 regression: in-memory clear state mutated on save failure: cut=%v seq=%v", th.ClearedTurnIdx, th.ClearSeq)
	}
	if got := app.studio.getCLISession(tid, "deputy_a", "cli:grok", "read_only"); got != "grok-keep-01" {
		t.Fatalf("P04 regression: CLI session wiped in memory despite save failure: %q", got)
	}

	// tryRecordTurnLifecycle must also fail cleanly without mutating in-memory Lifecycle.
	if _, lcErr := app.studio.tryRecordTurnLifecycle(tid, "p", "blind", []threadSeatTurn{
		{Role: "deputy_a", Route: "cli:grok", Status: "done", Output: "hello", Tokens: 50000, CachedTokens: 50000},
	}); lcErr == nil {
		t.Fatal("P04 regression: expected tryRecordTurnLifecycle error when storage dir missing")
	}
	thAfter := app.studio.getThread(tid)
	if thAfter.Lifecycle != nil && thAfter.Lifecycle.DeputyATokens != 0 {
		t.Fatalf("P04 regression: in-memory lifecycle mutated on save failure: %+v", thAfter.Lifecycle)
	}
}

func TestP07MultipleResetMarkersPersistAndShiftOnEvict(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-p07mark01"
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "t1", RunID: "r1", Prompt: "turn 1", Mode: "trio",
		Seats: []threadSeatTurn{{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "a1"}},
	})
	if _, idx1, err := app.studio.tryClearSeatContext(tid, "deputy_a"); err != nil || idx1 != 1 {
		t.Fatalf("clear #1 failed: idx=%d err=%v", idx1, err)
	}
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "t2", RunID: "r2", Prompt: "turn 2", Mode: "trio",
		Seats: []threadSeatTurn{{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "a2"}},
	})
	if _, idx2, err := app.studio.tryClearSeatContext(tid, "deputy_a"); err != nil || idx2 != 2 {
		t.Fatalf("clear #2 failed: idx=%d err=%v", idx2, err)
	}

	// Reload fresh studioState from disk and verify BOTH reset markers survive.
	reloaded, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	th := reloaded.studio.getThread(tid)
	got := th.ResetMarkers["deputy_a"]
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("P07 regression: expected ResetMarkers[deputy_a]=[1 2] after reload, got %v", got)
	}

	// Evict turn 0: [1, 2] -> [1]. Evict turn 1: [1, 2] -> [1] (marker 1 before evicted turn stays!).
	sh0 := shiftResetMarkersOnEvict(map[string][]int{"deputy_a": {1, 2}}, 0)
	if len(sh0["deputy_a"]) != 1 || sh0["deputy_a"][0] != 1 {
		t.Fatalf("unexpected shift on evict(0): %+v", sh0)
	}
	sh1 := shiftResetMarkersOnEvict(map[string][]int{"deputy_a": {1, 3}}, 1)
	if len(sh1["deputy_a"]) != 2 || sh1["deputy_a"][0] != 1 || sh1["deputy_a"][1] != 2 {
		t.Fatalf("unexpected shift on evict(1): %+v", sh1)
	}
}

func TestMeteringMalformedJSONOverflowZeroResetRaw3xAndPerSeatClaudeTTL(t *testing.T) {
	wd := t.TempDir()

	// 1. Malformed usage field must NOT drop valid assistant text; negative/overflow rejected.
	emittedText, emittedThought := false, false
	var gotText string
	usageCalls := 0
	badUsageLine := `{"type":"result","result":"Valid assistant answer","usage":{"input_tokens":100,"cache_read_input_tokens":"not-a-number"}}`
	parseCLIJSONLine("claude", wd, badUsageLine, &emittedText, &emittedThought, nil, func(seatUsage) {
		usageCalls++
	}, func(chunk string, reasoning bool) {
		if !reasoning {
			gotText += chunk
		}
	})
	if gotText != "Valid assistant answer" || usageCalls != 0 {
		t.Fatalf("malformed usage broke content or emitted invalid usage: text=%q usageCalls=%d", gotText, usageCalls)
	}
	if _, ok := parseClaudeUsageRaw([]byte(`{"input_tokens":100,"cache_read_input_tokens":-5}`)); ok {
		t.Fatal("expected negative claude cache tokens to be rejected")
	}
	if _, ok := parseClaudeUsageRaw([]byte(`{"input_tokens":3,"cache_read_input_tokens":9223372036854775807}`)); ok {
		t.Fatal("expected int64 overflow claude usage to be rejected")
	}

	// 2. Explicit zero cached tokens clears stale 3x warning in Codex & Claude quota lines.
	codexLog := filepath.Join(wd, "codex.jsonl")
	codexData := strings.Join([]string{
		`{"payload":{"info":{"model_context_window":200000,"last_token_usage":{"input_tokens":20000,"cached_input_tokens":10000}}}}`,
		`{"payload":{"info":{"model_context_window":200000,"last_token_usage":{"input_tokens":40000,"cached_input_tokens":35000}}}}`,
		`{"payload":{"info":{"model_context_window":200000,"last_token_usage":{"input_tokens":12000,"cached_input_tokens":0}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(codexLog, []byte(codexData), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, cLow, cLatest := parseCodexSessionMetrics(codexLog)
	if cLow != 10000 || cLatest != 0 {
		t.Fatalf("expected explicit 0 cached to update latest=0 (low=10000), got low=%d latest=%d", cLow, cLatest)
	}
	if line := formatCodexQuotaLine(6, cLow, cLatest, nil, false); strings.Contains(line, "3×") {
		t.Fatalf("expected 3x warning cleared when cachedLatest=0, got %q", line)
	}

	// 3. Raw unrounded 3x comparison: 20000 -> 59200 (2.96 -> displays 3.0) must NOT trigger 3x!
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-meter01"
	app.studio.upsertTurn(tid, "quad", threadTurn{ID: "t1", RunID: "r1", Prompt: "m", Mode: "quad"})
	app.studio.recordTurnLifecycle(tid, "t1", "blind", []threadSeatTurn{
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "ok", Tokens: 22000, CachedTokens: 20000, HasCachedTokens: true},
		{Role: "blade", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "ok", Tokens: 55000, CachedTokens: 50000, HasCachedTokens: true},
	})
	lc296 := app.studio.recordTurnLifecycle(tid, "t2", "blind", []threadSeatTurn{
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "ok", Tokens: 60000, CachedTokens: 59200, HasCachedTokens: true},
	})
	if lc296.DeputyBClearDue3x {
		t.Fatalf("raw 3x regression: 59200/20000 (2.96) falsely triggered DeputyBClearDue3x: %+v", lc296)
	}
	// Under M02 public neutrality, DeputyBClearDue3x stays false (no private 3x formula in public repo) while measured cached tokens are recorded accurately.
	lc300 := app.studio.recordTurnLifecycle(tid, "t3", "blind", []threadSeatTurn{
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "ok", Tokens: 61000, CachedTokens: 60000, HasCachedTokens: true},
	})
	if lc300.DeputyBClearDue3x || lc300.DeputyBCached != 60000 {
		t.Fatalf("expected neutral cached reading (60000) without private 3x trigger: %+v", lc300)
	}
	lcZero := app.studio.recordTurnLifecycle(tid, "t4", "blind", []threadSeatTurn{
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "ok", Tokens: 12000, CachedTokens: 0, HasCachedTokens: true},
	})
	if lcZero.DeputyBCached != 0 || lcZero.DeputyBClearDue3x {
		t.Fatalf("expected explicit 0 cached to reset DeputyBCached and clear 3x, got %+v", lcZero)
	}

	// 4. Per-seat ClaudeLastActive tracks only blade (not lead), and clears when blade is cleared.
	if lc296.ClaudeLastActive["blade"] <= 0 || lc296.ClaudeLastActive["lead"] != 0 {
		t.Fatalf("expected per-seat ClaudeLastActive only on blade, got %+v", lc296.ClaudeLastActive)
	}
	lcCleared, _, err := app.studio.tryClearSeatContext(tid, "blade")
	if err != nil {
		t.Fatal(err)
	}
	if lcCleared.ClaudeLastActive["blade"] != 0 || lcCleared.ClaudeLastActiveUnix != 0 {
		t.Fatalf("expected blade ClaudeLastActive cleared after /clear, got %+v", lcCleared)
	}
}
