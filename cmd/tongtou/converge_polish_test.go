package main

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCachedTokenUsageParsingCodexAndClaude(t *testing.T) {
	wd := t.TempDir()
	emittedText, emittedThought := false, false
	var gotCodex seatUsage
	codexLine := `{"type":"turn.completed","usage":{"input_tokens":52000,"cached_input_tokens":36000,"output_tokens":420}}`
	parseCLIJSONLine("codex", wd, codexLine, &emittedText, &emittedThought, nil, func(u seatUsage) {
		gotCodex = u
	}, func(string, bool) {})
	if gotCodex.InputTokens != 52000 || gotCodex.CachedTokens != 36000 || gotCodex.OutputTokens != 420 {
		t.Fatalf("unexpected codex usage: %+v", gotCodex)
	}

	var gotClaude seatUsage
	claudeLines := []string{
		`{"type":"assistant","session_id":"claude-sess-12345","message":{"usage":{"input_tokens":1200,"cache_read_input_tokens":84000,"cache_creation_input_tokens":4000,"output_tokens":310}}}`,
		`{"type":"result","session_id":"claude-sess-12345","result":"Verified.","usage":{"input_tokens":1200,"cache_read_input_tokens":96000,"cache_creation_input_tokens":2000,"output_tokens":520}}`,
	}
	var claudeSID string
	emittedText, emittedThought = false, false
	for _, ln := range claudeLines {
		parseCLIJSONLine("claude", wd, ln, &emittedText, &emittedThought,
			func(sid string) { claudeSID = sid },
			func(u seatUsage) {
				if u.CachedTokens > gotClaude.CachedTokens {
					gotClaude = u
				}
			}, func(string, bool) {})
	}
	if claudeSID != "claude-sess-12345" {
		t.Fatalf("expected claude session id, got %q", claudeSID)
	}
	if gotClaude.CachedTokens != 96000 || gotClaude.CacheCreationTokens != 2000 || gotClaude.InputTokens != 99200 || gotClaude.OutputTokens != 520 {
		t.Fatalf("unexpected claude usage: %+v", gotClaude)
	}
}

func TestLifecycleCachedMultiplierAdvisoryNoAutoDropAndClaudeTTL(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-cachedlife01"
	app.studio.upsertTurn(tid, "quad", threadTurn{
		ID: "turn-1", RunID: "run-1", Prompt: "initial audit",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "cli:agy", Status: "done", Output: "lead draft"},
			{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "codex draft", Tokens: 24000, CachedTokens: 20000},
			{Role: "blade", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "claude blade", Tokens: 55000, CachedTokens: 50000},
		},
	})
	app.studio.setCLISession(tid, "deputy_b", "cli:codex", "read_only", "codex-warm-01")
	app.studio.setCLISession(tid, "blade", "cli:claude", "read_only", "claude-warm-01")

	// Turn 1 sets Codex low-water cached baseline=20000 and Claude cached=50000 (floored at 74000)
	lc1 := app.studio.recordTurnLifecycle(tid, "turn 1", "blind", []threadSeatTurn{
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "ok", Tokens: 24000, CachedTokens: 20000},
		{Role: "blade", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "ok", Tokens: 55000, CachedTokens: 50000},
	})
	if lc1.DeputyBCachedBase != 20000 || lc1.DeputyBMult != 1.0 || lc1.DeputyBClearDue3x {
		t.Fatalf("unexpected turn-1 codex lifecycle: %+v", lc1)
	}
	if lc1.ClaudeLastActiveUnix <= 0 || lc1.ClaudeCacheTTLSec != 300 || lc1.ClaudeCacheWarnSec != 200 {
		t.Fatalf("expected claude TTL telemetry, got %+v", lc1)
	}

	// Turn 2: Codex reaches 65000 (>=3x of 20000); Claude reaches 180000 (< 3x of 74000 floor = 222000)
	lc2 := app.studio.recordTurnLifecycle(tid, "turn 2", "blind", []threadSeatTurn{
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "ok2", Tokens: 70000, CachedTokens: 65000},
		{Role: "blade", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "ok2", Tokens: 185000, CachedTokens: 180000},
	})
	if !lc2.DeputyBClearDue3x || lc2.DeputyBMult < 3.0 {
		t.Fatalf("expected deputy_b 3x advisory flag, got %+v", lc2)
	}
	if lc2.BladeClearDue3x {
		t.Fatalf("claude blade at 180k must stay below 3x of 74k floor, got %+v", lc2)
	}
	// CRITICAL: sessions must NEVER be silently auto-deleted mid-conversation!
	if got := app.studio.getCLISession(tid, "deputy_b", "cli:codex", "read_only"); got != "codex-warm-01" {
		t.Fatalf("deputy_b session was unexpectedly dropped mid-conversation: %q", got)
	}

	// Turn 3: Claude reaches 230000 (>= 3x of 74000 floor) -> advisory flag turns true, session still kept
	lc3 := app.studio.recordTurnLifecycle(tid, "turn 3", "blind", []threadSeatTurn{
		{Role: "blade", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "ok3", Tokens: 235000, CachedTokens: 230000},
	})
	if !lc3.BladeClearDue3x || lc3.BladeMult < 3.0 {
		t.Fatalf("expected blade 3x advisory flag at 230k, got %+v", lc3)
	}
	if got := app.studio.getCLISession(tid, "blade", "cli:claude", "read_only"); got != "claude-warm-01" {
		t.Fatalf("blade session was unexpectedly dropped mid-conversation: %q", got)
	}

	// Explicit slice close resets deputy/blade sessions, clears advisory flags, records ClearedTurnIdx,
	// AND preserves sealed handoff delivery for next turn until manual /clear.
	closed := app.studio.closeSliceGovernance(tid, "Sealed Slice Verdict", "1122334455667788", false)
	if closed.DeputyBClearDue3x || closed.BladeClearDue3x || closed.DeputyBCachedBase != 0 || closed.BladeCachedBase != 0 {
		t.Fatalf("expected advisory flags & cached baselines reset on close-step, got %+v", closed)
	}
	if app.studio.getCLISession(tid, "deputy_b", "cli:codex", "read_only") != "" ||
		app.studio.getCLISession(tid, "blade", "cli:claude", "read_only") != "" {
		t.Fatal("expected deputy_b and blade sessions reset on close-step")
	}
	th := app.studio.getThread(tid)
	if th.ClearedTurnIdx["deputy_b"] != 1 || th.ClearedTurnIdx["blade"] != 1 {
		t.Fatalf("expected ClearedTurnIdx recorded on slice close, got %+v", th.ClearedTurnIdx)
	}
	if nextPrompt := prependLifecycleContext(th, "deputy_b", "step 2"); !strings.Contains(nextPrompt, "Sealed Slice Verdict") {
		t.Fatalf("expected sealed handoff brief delivered after slice close, got %q", nextPrompt)
	}
}

func TestTerminalQuotaLineCached3xIndicators(t *testing.T) {
	dir := t.TempDir()
	codexPath := filepath.Join(dir, "codex.jsonl")
	codexData := strings.Join([]string{
		`{"payload":{"info":{"model_context_window":258400,"last_token_usage":{"input_tokens":18000,"cached_input_tokens":15000}}}}`,
		`{"payload":{"info":{"model_context_window":258400,"last_token_usage":{"input_tokens":52000,"cached_input_tokens":48000}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(codexPath, []byte(codexData), 0o600); err != nil {
		t.Fatal(err)
	}
	pct, toks, low, latest := parseCodexSessionMetrics(codexPath)
	if pct <= 0 || toks != 52000 || low != 15000 || latest != 48000 {
		t.Fatalf("unexpected codex metrics: pct=%d toks=%d low=%d latest=%d", pct, toks, low, latest)
	}
	if line := formatCodexQuotaLine(pct, low, latest, nil, true); !strings.Contains(line, "3×建议/new") {
		t.Fatalf("expected 3×建议/new in tmux codex bar, got %q", line)
	}
	if line := formatCodexQuotaLine(pct, 20000, 40000, nil, false); strings.Contains(line, "3×建议/new") {
		t.Fatalf("did not expect 3×建议/new below 3x, got %q", line)
	}

	claudePath := filepath.Join(dir, "claude.jsonl")
	claudeUnder := `{"message":{"usage":{"input_tokens":1000,"cache_read_input_tokens":50000,"cache_creation_input_tokens":2000}}}` + "\n" +
		`{"message":{"usage":{"input_tokens":1000,"cache_read_input_tokens":180000,"cache_creation_input_tokens":1000}}}` + "\n"
	if err := os.WriteFile(claudePath, []byte(claudeUnder), 0o600); err != nil {
		t.Fatal(err)
	}
	cToks, cLow, cLatest := parseClaudeSessionMetrics(claudePath, int64(len(claudeUnder)))
	if cToks != 182000 || cLow != 50000 || cLatest != 180000 {
		t.Fatalf("unexpected claude metrics under floor: %d %d %d", cToks, cLow, cLatest)
	}
	if line := formatClaudeQuotaLine(cToks, cLow, cLatest, true); strings.Contains(line, "3×建议/clear") {
		t.Fatalf("did not expect 3×建议/clear below 74k*3 floor, got %q", line)
	}

	claudeOver := claudeUnder + `{"message":{"usage":{"input_tokens":1000,"cache_read_input_tokens":230000,"cache_creation_input_tokens":500}}}` + "\n"
	if err := os.WriteFile(claudePath, []byte(claudeOver), 0o600); err != nil {
		t.Fatal(err)
	}
	cToks, cLow, cLatest = parseClaudeSessionMetrics(claudePath, int64(len(claudeOver)))
	if line := formatClaudeQuotaLine(cToks, cLow, cLatest, true); !strings.Contains(line, "3×建议/clear") {
		t.Fatalf("expected 3×建议/clear at 230k cached, got %q", line)
	}
}

func TestBoundedMultiRoundConvergenceAndEarlyExit(t *testing.T) {
	setupApp := func(t *testing.T, tid, runID string) (*webApp, []threadSeatTurn, map[string]studioModel) {
		t.Helper()
		app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
		if err != nil {
			t.Fatal(err)
		}
		seats := []threadSeatTurn{
			{Role: "lead", Route: "sim:offline", Label: "Lead", Provider: "google", Status: "done", Output: "Lead draft"},
			{Role: "deputy_a", Route: "sim:offline", Label: "Deputy A", Provider: "xai", Status: "done", Output: "Deputy A draft"},
		}
		app.studio.upsertTurn(tid, "trio", threadTurn{ID: "turn-1", RunID: runID, Prompt: "Audit boundary", Seats: seats})
		byRoute := map[string]studioModel{"sim:offline": {Route: "sim:offline", Label: "Sim", Provider: "simulated"}}
		return app, seats, byRoute
	}

	// Case 1: Deputy A contests initial verdict & Round 1, then accepts on Round 2 -> early exits before Round 3!
	t.Run("ConvergesOnRound2WithHistoryAndEarlyExit", func(t *testing.T) {
		app, seats, byRoute := setupApp(t, "th-conv-r2", "run-conv-r2")
		var voteCalls, renegCalls atomic.Int32
		var sawPriorHistory atomic.Bool
		app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
			switch {
			case strings.Contains(spec.Prompt, "第二阶"):
				emit("Critique finding: add timeout guard.", false)
			case strings.Contains(spec.Prompt, "同轮续商归零修正"):
				n := renegCalls.Add(1)
				if n == 2 && strings.Contains(spec.Prompt, "此前轮次阻塞回溯") && strings.Contains(spec.Prompt, "missing timeout") {
					sawPriorHistory.Store(true)
				}
				emit("Revised Verdict round "+string(rune('0'+n))+" with timeout and rollback.", false)
			case strings.Contains(spec.Prompt, "第三阶"):
				emit("Initial Verdict draft.", false)
			case strings.Contains(spec.Prompt, "第四阶"):
				vc := voteCalls.Add(1)
				if vc == 1 {
					emit("VERDICT: CONTEST\nBLOCKERS: 1\nNOTE: missing timeout guard", false)
				} else if vc == 2 {
					emit("VERDICT: CONTEST\nBLOCKERS: 1\nNOTE: clarify rollback step", false)
				} else {
					emit("VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: all blockers resolved", false)
				}
			}
			return nil
		}
		rec := httptest.NewRecorder()
		sse := &sseWriter{w: rec, flush: rec}
		ok, err := app.runCrossExamAndVerdict(context.Background(), sse, "th-conv-r2", "run-conv-r2", "zh-CN", "", seats, byRoute)
		if err != nil || !ok {
			t.Fatalf("expected convergence on round 2, got ok=%v err=%v", ok, err)
		}
		if renegCalls.Load() != 2 {
			t.Fatalf("expected exact 2 renegotiation rounds (early exit before round 3), got %d", renegCalls.Load())
		}
		if !sawPriorHistory.Load() {
			t.Fatal("expected round 2 prompt to carry forward prior round 1 blocker history")
		}
		if th := app.studio.getThread("th-conv-r2"); th.Lifecycle == nil || th.Lifecycle.SlicesClosed != 1 {
			t.Fatalf("expected slice closed after unanimous convergence, got %+v", th.Lifecycle)
		}
	})

	// Case 2: Persistent contest stops cleanly at maxRenegotiateRounds=3 without converging
	t.Run("StopsBoundedAtMax3Rounds", func(t *testing.T) {
		app, seats, byRoute := setupApp(t, "th-conv-cap", "run-conv-cap")
		var renegCalls atomic.Int32
		app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
			switch {
			case strings.Contains(spec.Prompt, "第二阶"):
				emit("Critique.", false)
			case strings.Contains(spec.Prompt, "同轮续商归零修正"):
				renegCalls.Add(1)
				emit("Still revised draft.", false)
			case strings.Contains(spec.Prompt, "第三阶"):
				emit("Initial draft.", false)
			case strings.Contains(spec.Prompt, "第四阶"):
				emit("VERDICT: CONTEST\nBLOCKERS: 1\nNOTE: unresolved blocker", false)
			}
			return nil
		}
		rec := httptest.NewRecorder()
		sse := &sseWriter{w: rec, flush: rec}
		ok, err := app.runCrossExamAndVerdict(context.Background(), sse, "th-conv-cap", "run-conv-cap", "zh-CN", "", seats, byRoute)
		if err != nil || ok {
			t.Fatalf("expected unconverged after 3 rounds, got ok=%v err=%v", ok, err)
		}
		if renegCalls.Load() != maxRenegotiateRounds {
			t.Fatalf("expected exactly %d bounded rounds, got %d", maxRenegotiateRounds, renegCalls.Load())
		}
	})

	// Case 3: Context cancellation mid-renegotiation exits cleanly
	t.Run("EarlyExitOnContextCancel", func(t *testing.T) {
		app, seats, byRoute := setupApp(t, "th-conv-cancel", "run-conv-cancel")
		ctx, cancel := context.WithCancel(context.Background())
		var renegCalls atomic.Int32
		app.execSeatHook = func(c context.Context, spec seatExecSpec, emit deltaFunc) error {
			switch {
			case strings.Contains(spec.Prompt, "第二阶"):
				emit("Critique.", false)
			case strings.Contains(spec.Prompt, "同轮续商归零修正"):
				renegCalls.Add(1)
				cancel()
				return context.Canceled
			case strings.Contains(spec.Prompt, "第三阶"):
				emit("Initial draft.", false)
			case strings.Contains(spec.Prompt, "第四阶"):
				emit("VERDICT: CONTEST\nBLOCKERS: 1\nNOTE: blocker", false)
			}
			return nil
		}
		rec := httptest.NewRecorder()
		sse := &sseWriter{w: rec, flush: rec}
		ok, err := app.runCrossExamAndVerdict(ctx, sse, "th-conv-cancel", "run-conv-cancel", "zh-CN", "", seats, byRoute)
		if err != nil || ok || renegCalls.Load() != 1 {
			t.Fatalf("expected early stop on cancel after 1 round: ok=%v err=%v calls=%d", ok, err, renegCalls.Load())
		}
	})
}
