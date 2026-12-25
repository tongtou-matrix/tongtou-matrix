package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestM02_NeutralUsageHighWatermarkNo3xUnknownReadingAndBusyNoClear(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	handler := app.handler()
	tid := "th-m02-neutral-01"
	app.studio.upsertTurn(tid, "quad", threadTurn{
		ID: "turn-init", RunID: "run-init", Prompt: "init",
		Seats: []threadSeatTurn{{Role: "lead", Route: "cli:agy", Status: "done", Output: "ready"}},
	})
	app.studio.setCLISession(tid, "deputy_a", "cli:grok", "read_only", "grok-live-sess")
	app.studio.setCLISession(tid, "deputy_b", "cli:codex", "read_only", "codex-live-sess")

	// 1. Unknown reading must stay "unknown" without fabricating token counts or setting clear_due_3x.
	lcUnk := app.studio.recordTurnLifecycle(tid, "probe", "blind", []threadSeatTurn{
		{Role: "deputy_a", Route: "cli:grok", Status: "done", Output: "ok", Tokens: 0, UsageSource: "unknown"},
	})
	if lcUnk.DeputyATokens != 0 || lcUnk.DeputyAUsageSource != "unknown" || lcUnk.DeputyAClearDue3x {
		t.Fatalf("expected unknown reading to keep 0 tokens and source=unknown: %+v", lcUnk)
	}

	qReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/quotas?thread_id="+tid, nil)
	signTestRequest(app, qReq)
	qRec := httptest.NewRecorder()
	handler.ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("quotas endpoint failed: %d %s", qRec.Code, qRec.Body.String())
	}
	bodyStr := qRec.Body.String()
	if !strings.Contains(bodyStr, `"usage_source":"unknown"`) || !strings.Contains(bodyStr, "会话用量未知") {
		t.Fatalf("expected unknown usage badge for cli:grok before observation, got %s", bodyStr)
	}
	for _, compatField := range []string{`"deputy_a_clear_due_3x":false`, `"deputy_b_clear_due_3x":false`, `"blade_clear_due_3x":false`} {
		if !strings.Contains(bodyStr, compatField) {
			t.Fatalf("expected backward-compatible neutral %s in lifecycle JSON: %s", compatField, bodyStr)
		}
	}

	// 2. High token watermark (350,000 tokens on deputy_a, 260,000 cached on blade) MUST NOT trigger 3x flag or auto-clear!
	lcHigh := app.studio.recordTurnLifecycle(tid, "heavy audit", "blind", []threadSeatTurn{
		{Role: "deputy_a", Route: "cli:grok", Status: "done", Output: "deep audit", Tokens: 350000},
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "estimated audit"},
		{Role: "blade", Route: "cli:agy-claude", Model: "claude-sonnet-5-5", Status: "done", Output: "blade ok", Tokens: 265000, CachedTokens: 260000},
	})
	if lcHigh.DeputyAClearDue3x || lcHigh.DeputyBClearDue3x || lcHigh.BladeClearDue3x {
		t.Fatalf("high token watermarks must NEVER set *_clear_due_3x: %+v", lcHigh)
	}
	if lcHigh.DeputyAUsageSource != "measured" || lcHigh.DeputyBUsageSource != "estimated" || lcHigh.BladeUsageSource != "measured" {
		t.Fatalf("unexpected usage sources: a=%q b=%q blade=%q", lcHigh.DeputyAUsageSource, lcHigh.DeputyBUsageSource, lcHigh.BladeUsageSource)
	}
	if app.studio.getCLISession(tid, "deputy_a", "cli:grok", "read_only") != "grok-live-sess" {
		t.Fatal("high token watermark must never auto-clear active CLI session")
	}

	// 3. Busy seat must NEVER be cleared by /threads/clear-seat or /lifecycle/close-step!
	if !app.studio.tryAcquireSeatRun(tid, "deputy_a", "inflight-run-1") {
		t.Fatal("failed to acquire busy lock on deputy_a")
	}
	clearBody, _ := json.Marshal(map[string]string{"thread_id": tid, "role": "deputy_a"})
	cReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/threads/clear-seat", bytes.NewReader(clearBody))
	signTestRequest(app, cReq)
	cReq.Header.Set("Content-Type", "application/json")
	cRec := httptest.NewRecorder()
	handler.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict clearing busy seat, got %d: %s", cRec.Code, cRec.Body.String())
	}

	closeBody, _ := json.Marshal(map[string]any{"thread_id": tid, "expected_slices_closed": 0})
	clReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/lifecycle/close-step", bytes.NewReader(closeBody))
	signTestRequest(app, clReq)
	clReq.Header.Set("Content-Type", "application/json")
	clRec := httptest.NewRecorder()
	handler.ServeHTTP(clRec, clReq)
	app.studio.releaseSeatRun(tid, "deputy_a", "inflight-run-1")
	if clRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict closing slice while seat is busy, got %d: %s", clRec.Code, clRec.Body.String())
	}
	if app.studio.getCLISession(tid, "deputy_a", "cli:grok", "read_only") != "grok-live-sess" || app.studio.getThread(tid).Lifecycle.DeputyATokens != 350000 {
		t.Fatal("busy seat session or token telemetry mutated during rejected clear/close")
	}
}

func TestM02_HandoffBriefPreservedUpTo64KiBWithExplicitTruncatedMarker(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-m02-handoff-64k"
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "t1", RunID: "r1", Prompt: "design",
		Seats: []threadSeatTurn{{Role: "lead", Route: "cli:agy", Status: "done", Output: "lead", Tokens: 700000}},
	})
	app.studio.recordTurnLifecycle(tid, "design", "converge", []threadSeatTurn{
		{Role: "lead", Route: "cli:agy", Status: "done", Output: "lead", Tokens: 700000},
	})

	// 1. 20 KiB synthesis (> old 2200/1600 limits, <= 64 KiB) must be preserved 100% verbatim in both LatestHandoffBrief and CompactedBrief.
	full20K := "HEADER-20K\n" + strings.Repeat("modular-contract-line-verified\n", 660) + "TAIL-EXACT-20K"
	lc1 := app.studio.closeSliceGovernance(tid, full20K, "1234567890abcdef", true)
	if lc1.LatestHandoffBrief != full20K {
		t.Fatalf("expected full 20 KiB LatestHandoffBrief preserved verbatim (len=%d vs %d)", len(lc1.LatestHandoffBrief), len(full20K))
	}
	if !strings.Contains(lc1.CompactedBrief, "TAIL-EXACT-20K") || strings.Contains(lc1.LatestHandoffBrief, "[TRUNCATED") {
		t.Fatalf("expected full 20 KiB preserved in CompactedBrief without truncation, got len=%d", len(lc1.CompactedBrief))
	}

	// 2. 70 KiB synthesis (> 64 KiB) attaches explicit [TRUNCATED bytes=... sha256_16=...].
	over70K := strings.Repeat("A", 70000)
	lc2 := app.studio.closeSliceGovernance(tid, over70K, "fedcba0987654321", true)
	if len(lc2.LatestHandoffBrief) > maxHandoffBriefBytes {
		t.Fatalf("LatestHandoffBrief exceeded 64 KiB cap: %d", len(lc2.LatestHandoffBrief))
	}
	wantMarker := "[TRUNCATED bytes=70000 sha256_16=fedcba0987654321]"
	if !strings.HasSuffix(lc2.LatestHandoffBrief, wantMarker) || !strings.Contains(lc2.CompactedBrief, wantMarker) {
		t.Fatalf("expected explicit %q marker on >64 KiB handoff brief", wantMarker)
	}
}

func TestV2_DualClaudeRoutingHistory16KiBAndChannelTransparency(t *testing.T) {
	mockAGYLogin(t)
	origRunner, origLook, origProbe := bladeStreamRunner, bladeLookPath, bladeClaudeSubProbe
	t.Cleanup(func() {
		bladeStreamRunner = origRunner
		bladeLookPath = origLook
		bladeClaudeSubProbe = origProbe
	})

	// 1. Blade via AGY built-in Claude MUST record Route: "cli:agy-claude" (NOT "cli:agy").
	var gotSpec seatExecSpec
	bladeLookPath = func(name string) (string, error) {
		if name == "agy" {
			return "/usr/local/bin/agy", nil
		}
		return "", errors.New("not found")
	}
	bladeClaudeSubProbe = func(context.Context, string) string { return "unverified" }
	bladeStreamRunner = func(_ context.Context, cliBin string, spec seatExecSpec, emit deltaFunc) error {
		if cliBin != "agy" {
			t.Fatalf("expected agy executable for cli:agy-claude, got %q", cliBin)
		}
		gotSpec = spec
		emit("VERDICT: ACCEPT\nBLOCKERS: 0\n", false)
		return nil
	}
	if code, _, diag := captureRun(t, "blade", "--via", "auto", "--prompt", "Audit auth boundary", "--json"); code == 0 || !strings.Contains(diag, "ERR_EVIDENCE_GAP") {
		t.Fatalf("auto via must fail closed: code=%d diag=%q", code, diag)
	}
	code, out, diag := captureRun(t, "blade", "--via", "agy", "--prompt", "Audit auth boundary", "--json")
	if code != 0 {
		t.Fatalf("blade explicit agy failed: code=%d diag=%q", code, diag)
	}
	if gotSpec.Route != "cli:agy-claude" {
		t.Fatalf("expected blade seatExecSpec.Route == \"cli:agy-claude\", got %q", gotSpec.Route)
	}
	if !strings.Contains(out, `"route":"cli:agy-claude"`) {
		t.Fatalf("expected JSON receipt route cli:agy-claude, got %s", out)
	}

	// 2. Auto mode with bare `claude` binary + unapproved ANTHROPIC_BASE_URL relay or unverified auth:
	//    - Prefers cli:agy-claude when agy is ready
	//    - Marks unverified/unapproved_relay and refuses live auto fallback when agy is absent
	t.Setenv("ANTHROPIC_BASE_URL", "https://relay.unapproved.example/v1")
	bladeClaudeSubProbe = probeClaudeStatus
	bladeLookPath = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
	if _, _, _, _, _, _, err := resolveBladeRoute("audit", "auto", "sonnet", ""); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("auto must not choose a channel: %v", err)
	}
	cliName, _, _, _, subRelay, installed, err := resolveBladeRoute("audit", "agy", "sonnet", "")
	if err != nil || !installed || cliName != "agy" || subRelay == "unapproved_relay" {
		t.Fatalf("explicit agy must stay on agy: cli=%q sub=%q err=%v", cliName, subRelay, err)
	}

	// Specified claude with an unapproved relay stops. It must not slide to agy.
	bladeLookPath = func(name string) (string, error) {
		if name == "claude" {
			return "/usr/local/bin/claude", nil
		}
		return "", errors.New("agy missing")
	}
	if code, _, diag = captureRun(t, "blade", "--via", "claude", "--prompt", "Audit"); code == 0 || !strings.Contains(diag, "unapproved relay") {
		t.Fatalf("explicit claude must block an unapproved relay: code=%d diag=%q", code, diag)
	}
	if code, _, diag = captureRun(t, "blade", "--via", "agy", "--prompt", "Audit"); code == 0 || strings.Contains(diag, "unapproved relay") {
		t.Fatalf("missing agy must not fall through to claude: code=%d diag=%q", code, diag)
	}

	// A credential file does not verify claude, and empty --via stays closed.
	t.Setenv("ANTHROPIC_BASE_URL", "")
	emptyHome := t.TempDir()
	t.Setenv("HOME", emptyHome)
	if code, _, diag = captureRun(t, "blade", "--via", "", "--dry-run", "--json"); code == 0 || !strings.Contains(diag, "ERR_EVIDENCE_GAP") {
		t.Fatalf("empty via must fail closed: code=%d diag=%q", code, diag)
	}
	if err := os.MkdirAll(filepath.Join(emptyHome, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyHome, ".claude", ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"oat-verified","expiresAt":4102444800000}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := probeStandaloneClaudeSubscription(); got != "unverified" {
		t.Fatalf("credential file must not verify claude, got %q", got)
	}

	// 3. stream_exec.go: cli:agy-claude defaults Effort to "medium" and preserves 16384-byte history turns.
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	hist10K := strings.Repeat("H", 10000)
	hist20K := strings.Repeat("X", 20000)
	promptOut := buildCLIFullPrompt(seatExecSpec{
		Prompt: "check",
		History: []chatMessage{
			{Role: "user", Content: hist10K},
			{Role: "assistant", Content: hist20K},
		},
	})
	if !strings.Contains(promptOut, hist10K) {
		t.Fatal("expected 10 KiB history turn preserved verbatim without 900-byte chopping")
	}
	if !strings.Contains(promptOut, strings.Repeat("X", 16384)+" [TRUNCATED]") {
		t.Fatal("expected >16384-byte history turn to carry explicit [TRUNCATED] marker")
	}

	// Verify studio_models distinguishes Anthropic · AGY vs Anthropic · CLI
	var agyClaudeVendor, claudeCLIVendor string
	for _, m := range app.studio.models() {
		if m.Route == "cli:agy-claude" {
			agyClaudeVendor = m.Vendor
		} else if m.Route == "cli:claude" {
			claudeCLIVendor = m.Vendor
		}
	}
	if agyClaudeVendor != "Anthropic · AGY" || claudeCLIVendor != "Anthropic · CLI" {
		t.Fatalf("expected Anthropic · AGY vs Anthropic · CLI distinction, got %q vs %q", agyClaudeVendor, claudeCLIVendor)
	}
}
