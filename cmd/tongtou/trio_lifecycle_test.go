package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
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
		!strings.Contains(plan.Panes[0].Command, "gemini-4-neon-high --effort high") ||
		!strings.Contains(plan.Panes[1].Command, "grok-4.7 --effort medium") ||
		!strings.Contains(plan.Panes[2].Command, "gpt-6.3-astra") ||
		!strings.Contains(plan.Panes[2].Command, "--no-alt-screen") {
		t.Fatalf("unexpected pane commands: %+v", plan.Panes)
	}
	if code, qOut, _ := captureRun(t, "bus", "quota-line", "--seat", "codex", "--tmux"); code != 0 || !strings.Contains(qOut, "Codex") {
		t.Fatalf("quota-line codex failed: %d %q", code, qOut)
	}
	if code, qOut, _ := captureRun(t, "bus", "quota-line", "--seat", "grok", "--tmux"); code != 0 || !strings.Contains(qOut, "ctx") {
		t.Fatalf("quota-line grok failed: %d %q", code, qOut)
	}
	if code, _, _ := captureRun(t, "trio", "--dry-run", "--lead", "unknowncli"); code != 1 {
		t.Fatalf("expected invalid CLI seat to fail, got %d", code)
	}
	// Verify native Go multi-directional bus CLI (broadcast + point-to-point + wait + Caliber-A seal)
	sdir := testStateDir(t)
	if code, _, diag := captureRun(t, "bus", "send", "--state-dir", sdir, "--session", "tongtou-bus-01", "--from", "lead", "--to", "*", "--kind", "brief", "--summary", "Design modular auth sk-demo-SYNTHETIC999888777"); code != 0 {
		t.Fatalf("bus send broadcast failed: %d %s", code, diag)
	}
	if code, _, diag := captureRun(t, "bus", "send", "--state-dir", sdir, "--session", "tongtou-bus-01", "--from", "deputy_a", "--to", "deputy_b", "--kind", "handoff", "--summary", "Check token revocation race"); code != 0 {
		t.Fatalf("bus send p2p failed: %d %s", code, diag)
	}
	// deputy_b must see BOTH broadcast (*) and direct (-> deputy_b), with secret redacted!
	code, busOut, _ := captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", "tongtou-bus-01", "--for", "deputy_b", "--after", "0", "--timeout", "2s")
	if code != 0 || strings.Contains(busOut, "SYNTHETIC999888777") || !strings.Contains(busOut, "Check token revocation race") {
		t.Fatalf("bus wait unexpected output: %d %q", code, busOut)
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

	// 6. Point-to-point handoff persistence (FromSeat -> ToSeat) + cross-exam convergence across separate 1-seat turns
	hoBody, _ := json.Marshal(map[string]any{
		"thread_id": preminted,
		"from_role": "lead",
		"to_role":   "deputy_b",
		"to_route":  "sim:offline",
		"content":   "Please verify rollback safety of our modular boundary.",
		"locale":    "zh-CN",
	})
	hoReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/handoff", bytes.NewReader(hoBody))
	hoReq.Host = "127.0.0.1"
	hoReq.Header.Set("X-Tongtou-Token", app.token)
	hoReq.Header.Set("Content-Type", "application/json")
	hoRec := httptest.NewRecorder()
	handler.ServeHTTP(hoRec, hoReq)
	if hoRec.Code != 200 {
		t.Fatalf("handoff failed: %d %s", hoRec.Code, hoRec.Body.String())
	}
	thAfterHO := app.studio.getThread(preminted)
	if len(thAfterHO.Turns) != 3 || len(thAfterHO.Turns[2].Envelopes) < 2 {
		t.Fatalf("expected persisted handoff turn + protocol envelopes, got %+v", thAfterHO.Turns)
	}

	// Cross-examine across the 3 separate 1-seat turns (lead, deputy_a, deputy_b)
	cxBody, _ := json.Marshal(map[string]any{"thread_id": preminted, "locale": "zh-CN"})
	cxReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/crossexam", bytes.NewReader(cxBody))
	cxReq.Host = "127.0.0.1"
	cxReq.Header.Set("X-Tongtou-Token", app.token)
	cxReq.Header.Set("Content-Type", "application/json")
	cxRec := httptest.NewRecorder()
	handler.ServeHTTP(cxRec, cxReq)
	if cxRec.Code != 200 || !strings.Contains(cxRec.Body.String(), "event: votes") {
		t.Fatalf("cross-exam across async 1-seat turns failed: %d %s", cxRec.Code, cxRec.Body.String())
	}

	// Fail-closed vote gate check
	if allVotesZeroBlocker([]seatVoteRecord{{Role: "lead", Verdict: "ACCEPT", Blockers: 0}, {Role: "deputy_a", Verdict: "CONTEST", Blockers: 1}}, nil) {
		t.Fatal("CONTEST vote must not pass zero-blocker gate")
	}
	if allVotesZeroBlocker([]seatVoteRecord{{Role: "lead", Verdict: "ACCEPT", Blockers: 0}}, []string{"求同存异"}) {
		t.Fatal("semantic evasion phrase must not pass zero-blocker gate")
	}
}

func TestLineupChartersAndThreeStateSeatSwap(t *testing.T) {
	if got := capabilityAwarePermission("workspace", "api:deepseek", 1, 0, "deputy_b"); got != "read_only" {
		t.Fatalf("cloud API must never receive workspace write permission, got %q", got)
	}
	if got := capabilityAwarePermission("workspace", "cli:codex", 1, 0, "deputy_b"); got != "workspace" {
		t.Fatalf("single-seat CLI handoff should receive workspace write permission, got %q", got)
	}

	// Verify Lead coordinator brief injection across different Lead CLIs
	agyArgs, pre := trioLeadArgsWithBrief("agy", []string{"--model", "gemini-4-neon-high"}, "team-brief", false)
	if pre || len(agyArgs) != 4 || agyArgs[2] != "--prompt-interactive" {
		t.Fatalf("unexpected agy brief args: %v", agyArgs)
	}
	claudeArgs, pre := trioLeadArgsWithBrief("claude", []string{"--model", "sonnet"}, "team-brief", false)
	if pre || claudeArgs[len(claudeArgs)-1] != "team-brief" {
		t.Fatalf("unexpected claude brief args: %v", claudeArgs)
	}
	_, preQwen := trioLeadArgsWithBrief("qwen", []string{"-m", "qwen3-coder-plus"}, "team-brief", false)
	if !preQwen {
		t.Fatal("expected prePrintVerify=true for qwen CLI")
	}

	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	handler := app.handler()
	lReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/lineup", nil)
	lReq.Host = "127.0.0.1"
	lReq.Header.Set("X-Tongtou-Token", app.token)
	lRec := httptest.NewRecorder()
	handler.ServeHTTP(lRec, lReq)
	if lRec.Code != 200 || !strings.Contains(lRec.Body.String(), "flagship_default") || !strings.Contains(lRec.Body.String(), "grok-4.7") || !strings.Contains(lRec.Body.String(), "sha256_16") {
		t.Fatalf("lineup endpoint failed: %d %s", lRec.Code, lRec.Body.String())
	}

	// Seed an active thread with 1 turn
	thID := "th-swapgate001"
	app.studio.upsertTurn(thID, "trio", threadTurn{
		ID: "turn-1", RunID: "run-1", Prompt: "Audit auth token boundary", Mode: "trio",
		Seats: []threadSeatTurn{{Role: "lead", Route: "cli:agy", Label: "AGY", Output: "Initial auth design"}},
	})

	callSwap := func(payload map[string]any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/seat/swap", bytes.NewReader(b))
		req.Host = "127.0.0.1"
		req.Header.Set("X-Tongtou-Token", app.token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// State 1: Active run in progress -> 409 Conflict hard lock!
	app.studio.markThreadRun(thID, 1)
	lockedRec := callSwap(map[string]any{
		"thread_id": thID, "role": "deputy_a", "from_route": "cli:grok", "to_route": "api:deepseek",
	})
	app.studio.markThreadRun(thID, -1)
	if lockedRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict while thread is running, got %d: %s", lockedRec.Code, lockedRec.Body.String())
	}

	// State 2: Idle same-vendor tier shift -> seamless session continuity
	tierRec := callSwap(map[string]any{
		"thread_id": thID, "role": "lead", "from_route": "cli:agy", "from_model": "gemini-4-neon",
		"to_route": "cli:agy", "to_model": "gemini-4-carbon",
	})
	if tierRec.Code != 200 || !strings.Contains(tierRec.Body.String(), "same_vendor_tier") {
		t.Fatalf("expected same_vendor_tier swap, got %d: %s", tierRec.Code, tierRec.Body.String())
	}

	// State 3: Idle cross-vendor mid-thread replacement -> stages sha256_16 handoff brief + SEAT_SWAP envelope
	crossRec := callSwap(map[string]any{
		"thread_id": thID, "role": "deputy_a", "from_route": "cli:grok", "to_route": "api:deepseek",
	})
	if crossRec.Code != 200 || !strings.Contains(crossRec.Body.String(), "cross_vendor_handoff") {
		t.Fatalf("expected cross_vendor_handoff swap, got %d: %s", crossRec.Code, crossRec.Body.String())
	}
	staged := app.studio.consumeSwapBrief(thID, "deputy_a")
	if !strings.Contains(staged, "Seat Swap Context sha256_16=") {
		t.Fatalf("expected staged Caliber-A swap brief for incoming model, got %q", staged)
	}
}

func TestAntiCrossWindowControlledSend(t *testing.T) {
	sdir := testStateDir(t)
	t.Setenv("TONGTOU_BUS_SESSION", "tongtou-win-01")
	t.Setenv("TONGTOU_SEAT", "lead")

	// Gate 1: Refuses cross-window send when --session mismatches caller's $TONGTOU_BUS_SESSION!
	if err := runTrioControlledSend(sdir, "tongtou-win-99", "deputy_a", "hello", nil); err == nil || !strings.Contains(err.Error(), "ERR_CROSS_WINDOW_BLOCKED") {
		t.Fatalf("expected ERR_CROSS_WINDOW_BLOCKED, got %v", err)
	}

	// Seed manifest for tongtou-win-01
	plan := trioPlan{
		Session: "tongtou-win-01", Backend: "iterm2", Worktree: sdir, TmuxInstalled: true, TmuxPath: "/usr/bin/tmux",
		IndependenceGrade: "cross_vendor_independent",
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "deputy_b", CLI: "codex", Provider: "openai"},
		},
	}
	// Write manifest under sdir/trio/tongtou-win-01.json
	raw, _ := json.Marshal(trioSessionManifest{
		Session: plan.Session, Backend: plan.Backend, Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{
			{Role: "deputy_a", CLI: "grok", TmuxSession: "tongtou-win-01-a"},
			{Role: "deputy_b", CLI: "codex", TmuxSession: "tongtou-win-01-b"},
		},
	})
	_ = writeManifestForTest(t, sdir, "tongtou-win-01", raw)

	// Gate 3: Watermark mismatch must hard-abort
	badRunner := func(_ string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "display-message" {
			return "%1|4242|grok|tongtou-OTHER-WINDOW|deputy_a", nil
		}
		return "", nil
	}
	if err := runTrioControlledSend(sdir, "", "deputy_a", "audit auth", badRunner); err == nil || !strings.Contains(err.Error(), "ERR_TMUX_WATERMARK_MISMATCH") {
		t.Fatalf("expected ERR_TMUX_WATERMARK_MISMATCH, got %v", err)
	}
	setTestFGProcs(t, procEntry{PID: 4242, PPID: 1, Stat: "S+", Comm: "grok", Args: "grok"})
	var calls [][]string
	goodCaps := 0
	goodRunner := func(_ string, args ...string) (string, error) {
		calls = append(calls, args)
		if len(args) > 0 && args[0] == "display-message" {
			return "%1|4242|grok|tongtou-win-01|deputy_a", nil
		}
		if len(args) > 0 && args[0] == "capture-pane" {
			goodCaps++
			if goodCaps == 1 {
				return "Grok 4.7 (medium)\n> ", nil
			}
			return "Grok 4.7 (medium)\n> audit auth", nil
		}
		return "", nil
	}
	if err := runTrioControlledSend(sdir, "", "deputy_a", "audit auth", goodRunner); err != nil {
		t.Fatalf("expected clean controlled send, got %v", err)
	}
	if len(calls) != 6 || calls[2][1] != "-l" || calls[2][3] != "%1" || calls[3][0] != "display-message" || calls[5][2] != "%1" || calls[5][3] != "Enter" {
		t.Fatalf("expected probe + pinned literal send + pre-Enter re-probe + pinned Enter, got %v", calls)
	}
}

func writeManifestForTest(t *testing.T, sdir, sid string, raw []byte) error {
	t.Helper()
	dir := filepath.Join(sdir, "trio")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return os.WriteFile(filepath.Join(dir, sid+".json"), raw, 0o600)
}

func TestGitFileRevertConfinement(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	target := filepath.Join(repo, "hello.txt")
	_ = os.WriteFile(target, []byte("clean-v1\n"), 0o600)
	runGit("add", "hello.txt")
	runGit("commit", "-m", "init")

	// Modify file, then revert via HTTP endpoint
	_ = os.WriteFile(target, []byte("dirty-v2\n"), 0o600)
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), repo, false)
	if err != nil {
		t.Fatal(err)
	}
	h := app.handler()
	callRevert := func(relPath string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]string{"worktree": repo, "path": relPath})
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/workspace/revert", bytes.NewReader(b))
		req.Host = "127.0.0.1"
		req.Header.Set("X-Tongtou-Token", app.token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	// Traversal & option-injection paths must be rejected
	for _, bad := range []string{"../outside.txt", "/etc/passwd", "-f", ".git/config"} {
		if rec := callRevert(bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for unsafe path %q, got %d", bad, rec.Code)
		}
	}
	if rec := callRevert("hello.txt"); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 reverting hello.txt, got %d: %s", rec.Code, rec.Body.String())
	}
	got, _ := os.ReadFile(target)
	if string(got) != "clean-v1\n" {
		t.Fatalf("expected file restored to clean-v1, got %q", string(got))
	}
}

func TestTrioContinueResumeFlags(t *testing.T) {
	sdir := testStateDir(t)
	code, out, diag := captureRun(t, "trio", "-c", "--dry-run", "--json", "--state-dir", sdir)
	if code != 0 {
		t.Fatalf("trio -c dry-run failed: %d %q %q", code, out, diag)
	}
	var plan trioPlan
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(plan.Panes[0].Command, " -c") ||
		!strings.HasSuffix(plan.Panes[1].Command, " -c") ||
		!strings.HasSuffix(plan.Panes[2].Command, " resume --last") {
		t.Fatalf("expected continue/resume flags on all 3 seats, got %+v", plan.Panes)
	}
}

func TestRound8AtomicConvergenceVoteGrammarAndRevertTarget(t *testing.T) {
	for _, bad := range []string{
		"VERDICT: ACCEPT\nBLOCKERS: 00",
		"VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: ok\n**VERDICT: CONTEST**\n**BLOCKERS: 2**",
		"VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: ok\nVERDICT : CONTEST\nBLOCKERS : 2",
	} {
		if vr := parseVoteOutput("deputy_a", "Grok", "xai", "0123456789abcdef", bad); vr.Verdict == "ACCEPT" {
			t.Fatalf("expected strict rejection for %q, got %+v", bad, vr)
		}
	}
	sd := testStateDir(t)
	ws := t.TempDir()
	app, err := newConfiguredWebApp("zh-CN", sd, ws, false)
	if err != nil {
		t.Fatal(err)
	}
	// Vanished explicit worktree on /workspace/revert must return 400 instead of reverting default ws
	rb, _ := json.Marshal(map[string]string{"worktree": filepath.Join(ws, "missing"), "path": "hello.txt"})
	rReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/workspace/revert", bytes.NewReader(rb))
	rReq.Host = "127.0.0.1"
	rReq.Header.Set("X-Tongtou-Token", app.token)
	rRec := httptest.NewRecorder()
	app.handler().ServeHTTP(rRec, rReq)
	if rRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on vanished revert worktree, got %d", rRec.Code)
	}
	// Cancelled convergence (execConfirmed=false) must NOT set Converged=true or close slice
	app.studio.upsertTurnWithWorktree("th-r8conv", "trio", ws, threadTurn{ID: "t1", RunID: "r1", Prompt: "p", Seats: []threadSeatTurn{{Role: "lead", Status: "done", Output: "L"}}})
	app.studio.setSynthesis("th-r8conv", "r1", "Clean synthesis")
	sha := app.studio.getThread("th-r8conv").Turns[0].SynthesisSHA16
	seats := []threadSeatTurn{{Role: "lead", Status: "done", Output: "L"}, {Role: "deputy_a", Status: "done", Output: "A"}}
	votes := []seatVoteRecord{{Role: "lead", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha}, {Role: "deputy_a", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha}}
	if conv, lc, cerr := app.studio.commitConvergenceOutcome("th-r8conv", "r1", "Clean synthesis", sha, seats, votes, false); cerr != nil || conv || lc.SlicesClosed != 0 || app.studio.listThreads()[0].Converged {
		t.Fatalf("cancelled convergence must stay unconverged: conv=%v lc=%+v", conv, lc)
	}
}
