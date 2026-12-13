package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTrioDryRunAndHelp(t *testing.T) {
	if code, out, _ := captureRun(t, "help", "trio"); code != 0 || !strings.Contains(out, "tongtou trio") {
		t.Fatalf("help trio failed: %d %q", code, out)
	}
	code, out, diag := captureRun(t, "trio", "--dry-run", "--json", "--session", "tongtou-unit-01")
	if code != 0 {
		t.Fatalf("trio dry-run failed: %d %q %q", code, out, diag)
	}
	var plan trioPlan
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("unmarshal plan: %v", err)
	}
	if plan.Session != "tongtou-unit-01" || len(plan.Panes) != 3 || plan.IndependenceGrade != "cross_vendor_independent" {
		t.Fatalf("unexpected trio plan: %+v", plan)
	}
	if !strings.Contains(plan.Panes[0].Command, "AGY_CLI_AUTO_COMPACT_OVERRIDE=60%") ||
		!strings.Contains(plan.Panes[1].Command, "grok-4.6") ||
		!strings.Contains(plan.Panes[2].Command, "--no-alt-screen") {
		t.Fatalf("unexpected pane commands: %+v", plan.Panes)
	}
	if code, _, _ := captureRun(t, "trio", "--dry-run", "--lead", "unknowncli"); code != 1 {
		t.Fatalf("expected invalid CLI seat to fail, got %d", code)
	}
}

func TestSingleWriterPermissionDiscipline(t *testing.T) {
	// Parallel 3-pane workspace mode: ONLY lead writes; concurrent reviewers stay read_only!
	if got := seatEffectivePermission("workspace", 3, 0, "lead"); got != "workspace" {
		t.Fatalf("lead in 3-pane workspace should be workspace, got %q", got)
	}
	if got := seatEffectivePermission("workspace", 3, 1, "deputy_a"); got != "read_only" {
		t.Fatalf("deputy_a in parallel 3-pane workspace must stay read_only, got %q", got)
	}
	if got := seatEffectivePermission("workspace", 3, 2, "deputy_b"); got != "read_only" {
		t.Fatalf("deputy_b in parallel 3-pane workspace must stay read_only, got %q", got)
	}
	// Targeted single-seat dispatch (@deputy_b) grants workspace write to that designated seat
	if got := seatEffectivePermission("workspace", 1, 0, "deputy_b"); got != "workspace" {
		t.Fatalf("single targeted deputy_b in workspace mode should get workspace, got %q", got)
	}
	// Read-only mode always stays read_only
	if got := seatEffectivePermission("read_only", 1, 0, "lead"); got != "read_only" {
		t.Fatalf("read_only must never escalate, got %q", got)
	}
}

func TestLifecycleCompactionDeputyResetAndDecompose(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	handler := app.handler()

	// 1. Decompose a large task into steps via HTTP API
	decBody, _ := json.Marshal(map[string]any{
		"prompt": "重构多模块认证鉴权、审计落盘与跨平台打包流水线",
		"route":  "sim:offline",
		"locale": "zh-CN",
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/decompose", bytes.NewReader(decBody))
	req.Host = "127.0.0.1"
	req.Header.Set("X-Tongtou-Token", app.token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("decompose failed: %d %s", rec.Code, rec.Body.String())
	}
	var decResp struct {
		ThreadID  string          `json:"thread_id"`
		Steps     []taskStepItem  `json:"steps"`
		Lifecycle threadLifecycle `json:"lifecycle"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &decResp); err != nil || len(decResp.Steps) < 2 {
		t.Fatalf("invalid decompose response: %v %+v", err, decResp)
	}
	tid := decResp.ThreadID

	// 2. Seed warm CLI sessions for Lead + Deputy A + Deputy B (both ro and ws slots)
	app.studio.setCLISession(tid, "lead", "cli:agy", "workspace", "agy-lead-session-01")
	app.studio.setCLISession(tid, "deputy_a", "cli:grok", "read_only", "grok-rev-session-01")
	app.studio.setCLISession(tid, "deputy_b", "cli:codex", "read_only", "codex-rev-session-01")

	if got := app.studio.getCLISession(tid, "lead", "cli:agy", "read_only"); got != "" {
		t.Fatalf("read_only slot must not collide with workspace slot, got %q", got)
	}
	if got := app.studio.getCLISession(tid, "lead", "cli:agy", "workspace"); got != "agy-lead-session-01" {
		t.Fatalf("expected workspace session, got %q", got)
	}

	// 3. Simulate high Lead token usage (>= 60% of 200k = 120k tokens -> ~500k chars)
	hugeText := strings.Repeat("A", 500000)
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "turn-1", RunID: "run-1", Prompt: "Step 1 work",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "cli:agy", Status: "done", Output: "Step 1 clean conclusion"},
			{Role: "deputy_a", Route: "cli:grok", Status: "done", Output: "Arch review ok"},
			{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "Sec review ok"},
		},
	})
	lc := app.studio.recordTurnLifecycle(tid, hugeText, "converge", []threadSeatTurn{
		{Role: "lead", Route: "cli:agy", Status: "done", Output: "Step 1 clean conclusion"},
		{Role: "deputy_a", Route: "cli:grok", Status: "done", Output: "Arch review ok"},
		{Role: "deputy_b", Route: "cli:codex", Status: "done", Output: "Sec review ok"},
	})
	if lc.LeadPct < 60 {
		t.Fatalf("expected LeadPct >= 60, got %d", lc.LeadPct)
	}
	// Mid-flight ("converge"): sessions MUST NOT be cleared yet!
	if app.studio.getCLISession(tid, "deputy_b", "cli:codex", "read_only") == "" {
		t.Fatal("deputy_b session must remain warm mid-flight during converge")
	}

	// 4. Close Slice #1 -> Deputies MUST clear (/new), Step 1 -> done & Step 2 -> active, Lead (>=60%) MUST compact!
	closedLC := app.studio.closeSliceGovernance(tid, "Final Step 1 Synthesis Verdict", "aabbccddeeff0011", false)
	if app.studio.getCLISession(tid, "deputy_a", "cli:grok", "read_only") != "" ||
		app.studio.getCLISession(tid, "deputy_b", "cli:codex", "read_only") != "" {
		t.Fatal("deputies were not cleared (/new) upon slice close")
	}
	if closedLC.LeadCompactions != 1 || closedLC.LeadPct >= 20 || closedLC.LatestHandoffSHA16 != "aabbccddeeff0011" {
		t.Fatalf("expected Lead compaction + sealed handoff brief, got %+v", closedLC)
	}
	if closedLC.Steps[0].Status != "done" || closedLC.Steps[1].Status != "active" || closedLC.ActiveStep != 2 {
		t.Fatalf("expected decomposed step progression 1->done, 2->active, got %+v", closedLC.Steps)
	}

	// 5. Concurrent independent per-pane direct streams into the same pre-minted thread ID
	preminted := "th-asyncpanes0001"
	doneCh := make(chan int, 2)
	for _, role := range []string{"lead", "deputy_a"} {
		role := role
		go func() {
			body, _ := json.Marshal(map[string]any{
				"thread_id": preminted,
				"prompt":    "independent async query for " + role,
				"mode":      "trio",
				"pipeline":  "blind",
				"seats":     []map[string]string{{"role": role, "route": "sim:offline", "model": "offline"}},
			})
			r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/stream", bytes.NewReader(body))
			r.Host = "127.0.0.1"
			r.Header.Set("X-Tongtou-Token", app.token)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			doneCh <- w.Code
		}()
	}
	if c1, c2 := <-doneCh, <-doneCh; c1 != 200 || c2 != 200 {
		t.Fatalf("concurrent per-pane streams failed: %d %d", c1, c2)
	}
	th := app.studio.getThread(preminted)
	if th == nil || len(th.Turns) != 2 {
		t.Fatalf("expected 2 merged async turns in preminted thread, got %+v", th)
	}
}
