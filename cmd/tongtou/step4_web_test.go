package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func autonomousHTTPReq(app *webApp, method, target, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = "127.0.0.1:17788"
	req.Header.Set("Origin", "http://127.0.0.1:17788")
	if token != "" {
		req.Header.Set("X-Tongtou-Token", token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, req)
	return w
}

func TestAutonomousAPIAuthAndWorktreeIsolation(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), dirA, false)
	if err != nil {
		t.Fatal(err)
	}

	app.listenAddr, app.listenOrigin = "127.0.0.1:17788", "http://127.0.0.1:17788"

	// 1. Auth required on GET and POST
	unauthGet := autonomousHTTPReq(app, http.MethodGet, "/api/autonomous?worktree="+url.QueryEscape(dirA), "", "")
	if unauthGet.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated GET, got %d", unauthGet.Code)
	}
	unauthPost := autonomousHTTPReq(app, http.MethodPost, "/api/autonomous", "bad-token", `{"worktree":"`+dirA+`","enabled":true,"confirmed":true}`)
	if unauthPost.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on invalid token POST, got %d", unauthPost.Code)
	}

	// 2. Default state is watching (enabled=false) with guardrail metadata
	getA := autonomousHTTPReq(app, http.MethodGet, "/api/autonomous?worktree="+url.QueryEscape(dirA), app.token, "")
	if getA.Code != http.StatusOK {
		t.Fatalf("GET /api/autonomous failed: %d %s", getA.Code, getA.Body.String())
	}
	var respA autonomousStatusResponse
	if err := json.Unmarshal(getA.Body.Bytes(), &respA); err != nil {
		t.Fatal(err)
	}
	if respA.Enabled || respA.WatchdogState != "watching" {
		t.Fatalf("expected default watching state, got %+v", respA)
	}
	var flags struct {
		ScreenTextAutoApprove *bool `json:"screen_text_auto_approve"`
	}
	if err := json.Unmarshal(getA.Body.Bytes(), &flags); err != nil || flags.ScreenTextAutoApprove == nil || *flags.ScreenTextAutoApprove {
		t.Fatalf("expected explicit screen_text_auto_approve=false, got %s", getA.Body.String())
	}
	if respA.Guardrails.ClaudeKey != "disabled (manual only)" ||
		respA.Guardrails.CodexKey != "disabled (manual only)" || respA.Guardrails.MaxRestarts != 2 {
		t.Fatalf("unexpected guardrails: %+v", respA.Guardrails)
	}
	if len(respA.Guardrails.DenySummary) < 6 {
		t.Fatalf("expected deny summary entries, got %+v", respA.Guardrails.DenySummary)
	}

	// 3. Enabling without confirmed=true MUST return HTTP 400 confirmation_required
	unconfirmedBody, _ := json.Marshal(autonomousUpdateRequest{Worktree: dirA, Enabled: true, Confirmed: false})
	badEnable := autonomousHTTPReq(app, http.MethodPost, "/api/autonomous", app.token, string(unconfirmedBody))
	if badEnable.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without confirmed=true, got %d %s", badEnable.Code, badEnable.Body.String())
	}
	var errPayload map[string]string
	if err := json.Unmarshal(badEnable.Body.Bytes(), &errPayload); err != nil || errPayload["error"] != "confirmation_required" {
		t.Fatalf("expected confirmation_required error JSON, got %s", badEnable.Body.String())
	}

	// 4. Enabling with confirmed=true persists for dirA only
	enableBody, _ := json.Marshal(autonomousUpdateRequest{Worktree: dirA, Enabled: true, Confirmed: true})
	okEnable := autonomousHTTPReq(app, http.MethodPost, "/api/autonomous", app.token, string(enableBody))
	if okEnable.Code != http.StatusOK {
		t.Fatalf("expected 200 on confirmed enable, got %d %s", okEnable.Code, okEnable.Body.String())
	}
	var enabledResp autonomousStatusResponse
	if err := json.Unmarshal(okEnable.Body.Bytes(), &enabledResp); err != nil {
		t.Fatal(err)
	}
	if !enabledResp.Enabled || enabledResp.WatchdogState != "autonomous" || enabledResp.UpdatedAt == "" {
		t.Fatalf("expected enabled autonomous state, got %+v", enabledResp)
	}

	// 5. Per-worktree isolation: dirB remains watching (enabled=false)
	getB := autonomousHTTPReq(app, http.MethodGet, "/api/autonomous?worktree="+url.QueryEscape(dirB), app.token, "")
	if getB.Code != http.StatusOK {
		t.Fatalf("GET dirB failed: %d %s", getB.Code, getB.Body.String())
	}
	var respB autonomousStatusResponse
	if err := json.Unmarshal(getB.Body.Bytes(), &respB); err != nil {
		t.Fatal(err)
	}
	if respB.Enabled || respB.WatchdogState != "watching" {
		t.Fatalf("dirB must remain isolated and watching, got %+v", respB)
	}

	// 6. Immediate revoke on enabled=false
	disableBody, _ := json.Marshal(autonomousUpdateRequest{Worktree: dirA, Enabled: false, Confirmed: false})
	okDisable := autonomousHTTPReq(app, http.MethodPost, "/api/autonomous", app.token, string(disableBody))
	if okDisable.Code != http.StatusOK {
		t.Fatalf("expected 200 on disable, got %d %s", okDisable.Code, okDisable.Body.String())
	}
	var disabledResp autonomousStatusResponse
	if err := json.Unmarshal(okDisable.Body.Bytes(), &disabledResp); err != nil {
		t.Fatal(err)
	}
	if disabledResp.Enabled || disabledResp.WatchdogState != "watching" {
		t.Fatalf("expected revoked watching state, got %+v", disabledResp)
	}
	verifyA := autonomousHTTPReq(app, http.MethodGet, "/api/autonomous?worktree="+url.QueryEscape(dirA), app.token, "")
	if err := json.Unmarshal(verifyA.Body.Bytes(), &respA); err != nil || respA.Enabled || respA.WatchdogState != "watching" {
		t.Fatalf("expected persisted false after revoke, got %+v err=%v", respA, err)
	}

	// 7. Embedded autonomous.js is served
	jsRes := autonomousHTTPReq(app, http.MethodGet, "/autonomous.js", "", "")
	if jsRes.Code != http.StatusOK || !bytes.Contains(jsRes.Body.Bytes(), []byte("autonomous-toggle-btn")) {
		t.Fatalf("expected embedded /autonomous.js, got code=%d", jsRes.Code)
	}
}

func TestFormatConvergenceVerdictLabel(t *testing.T) {
	if got := formatConvergenceVerdictLabel("zh-CN", true, true, true); got != "主写采纳 + 两席复核" {
		t.Fatalf("unexpected zh full verdict: %q", got)
	}
	if got := formatConvergenceVerdictLabel("en", true, true, true); got != "Lead Adopted + 2-Seat Review" {
		t.Fatalf("unexpected en full verdict: %q", got)
	}
	incompleteCases := []struct {
		lead, depA, depB bool
	}{
		{false, true, true},
		{true, false, true},
		{true, true, false},
		{false, false, false},
	}
	for _, tc := range incompleteCases {
		if got := formatConvergenceVerdictLabel("zh-CN", tc.lead, tc.depA, tc.depB); got != "复核未齐" {
			t.Fatalf("expected 复核未齐 for %+v, got %q", tc, got)
		}
		if got := formatConvergenceVerdictLabel("en", tc.lead, tc.depA, tc.depB); got != "Incomplete Review" {
			t.Fatalf("expected Incomplete Review for %+v, got %q", tc, got)
		}
	}

	// Verify vote-slice helper rejects missing deputy
	partialVotes := []seatVoteRecord{
		{Role: "lead", Verdict: "ACCEPT", Blockers: 0},
		{Role: "deputy_a", Verdict: "ACCEPT", Blockers: 0},
	}
	if got := convergenceVerdictLabelFromVotes("zh-CN", true, partialVotes); got != "复核未齐" {
		t.Fatalf("expected 复核未齐 when deputy_b missing, got %q", got)
	}
	fullVotes := append(partialVotes, seatVoteRecord{Role: "deputy_b", Verdict: "ACCEPT", Blockers: 0})
	if got := convergenceVerdictLabelFromVotes("zh-CN", true, fullVotes); got != "主写采纳 + 两席复核" {
		t.Fatalf("expected 主写采纳 + 两席复核 when both deputies accept, got %q", got)
	}
}

func TestQuickConsultUnvotedLabelAndLeadSystemPrompt(t *testing.T) {
	// 1. roleSystemPrompt contains Two-Ledger + D1/D2/D3 discipline
	zhPrompt := roleSystemPrompt("lead", "trio", "zh-CN")
	for _, want := range []string{"整条线程重开用 `/new`", "单席软清屏用 `/clear`", "5h/周额度", "D1", "D2", "D3", "未表决"} {
		if !strings.Contains(zhPrompt, want) {
			t.Fatalf("zh lead prompt missing %q: %s", want, zhPrompt)
		}
	}
	enPrompt := roleSystemPrompt("lead", "trio", "en")
	for _, want := range []string{"`/new` to restart the entire thread", "`/clear` to reset one seat", "5h/weekly quota", "D1", "D2", "D3", "Unvoted"} {
		if !strings.Contains(enPrompt, want) {
			t.Fatalf("en lead prompt missing %q: %s", want, enPrompt)
		}
	}

	// 2. D2 quick consult (without --converge) labels result as 未表决 / Unvoted
	for _, tc := range []struct {
		locale string
		want   string
	}{
		{"zh-CN", "未表决"},
		{"en", "Unvoted"},
	} {
		app, err := newConfiguredWebApp(tc.locale, testStateDir(t), t.TempDir(), false)
		if err != nil {
			t.Fatal(err)
		}
		app.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
			emit("Quick check looks good.", false)
			return nil
		}
		rec := httptest.NewRecorder()
		sse := &sseWriter{w: rec, flush: rec}
		sess := &peerBridgeSession{
			app:         app,
			callerRole:  "lead",
			callerRoute: "sim:offline",
			callerLabel: "Lead",
			callerCtx:   context.Background(),
			sse:         sse,
			threadID:    "th-test",
			runID:       "run-test",
			locale:      tc.locale,
			workDir:     app.worktree,
			peerSeats:   []streamSeatReq{{Role: "deputy_a", Route: "sim:offline", Model: "sim"}},
			byRoute:     map[string]studioModel{"sim:offline": {Route: "sim:offline", Label: "Sim", Provider: "sim"}},
			priorByRole: map[string][]chatMessage{},
		}
		out, err := sess.invokeNativeTool(context.Background(), "deputy_a", "Quick sanity check", false)
		if err != nil {
			t.Fatalf("invokeNativeTool (%s) failed: %v", tc.locale, err)
		}
		if !strings.Contains(out, tc.want) {
			t.Fatalf("expected D2 quick consult output (%s) to contain %q, got:\n%s", tc.locale, tc.want, out)
		}
		if sseOut := rec.Body.String(); !strings.Contains(sseOut, `"vote_status"`) || !strings.Contains(sseOut, tc.want) {
			t.Fatalf("expected D2 SSE seat_done payload (%s) to include vote_status=%q, got:\n%s", tc.locale, tc.want, sseOut)
		}
	}
}

func TestStep4ClosureS406AndS403WebWiring(t *testing.T) {
	readAsset := func(rel string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(raw)
	}
	autoJS := readAsset("web/autonomous.js")
	if !strings.Contains(autoJS, "tongtou.tab_worktree") || strings.Contains(autoJS, "tongtou.tab.worktree") {
		t.Fatalf("web/autonomous.js must use tongtou.tab_worktree (underscore)")
	}
	if !strings.Contains(autoJS, "reqSeq") || !strings.Contains(autoJS, "tongtou:worktree-changed") {
		t.Fatalf("web/autonomous.js missing reqSeq or worktree-changed listener")
	}
	appJS := readAsset("web/app.js")
	if !strings.Contains(appJS, "tongtou:worktree-changed") {
		t.Fatalf("web/app.js must dispatch tongtou:worktree-changed on workspace change")
	}
	srJS := readAsset("web/stream_runner.js")
	if !strings.Contains(srJS, "verdict_label") || !strings.Contains(srJS, "ev.vote_status") {
		t.Fatalf("web/stream_runner.js must wire verdict_label and ev.vote_status")
	}
	pcJS := readAsset("web/pane_metrics.js")
	if !strings.Contains(pcJS, "opts.verdictLabel") {
		t.Fatalf("web/pane_metrics.js must render server verdictLabel in renderVoteStrip")
	}
}
