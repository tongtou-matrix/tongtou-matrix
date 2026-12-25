package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestR4fRosterFollowsPlanPanes(t *testing.T) {
	plan := trioPlan{Session: "task-window-01", Continue: true, Panes: []trioPanePlan{
		{Role: "lead"}, {Role: "deputy_a"}, {Role: "deputy_b"},
	}}
	targets := map[string]string{
		"lead": "task-window-01", "deputy_a": "task-window-01-a", "deputy_b": "task-window-01-b",
	}
	if err := crossWindowForPlan(plan, targets)(); err != nil {
		t.Fatal(err)
	}
	targets["deputy_b"] = targets["deputy_a"]
	if err := crossWindowForPlan(plan, targets)(); err == nil {
		t.Fatal("duplicate session accepted")
	}
	delete(targets, "deputy_b")
	if err := crossWindowForPlan(plan, targets)(); err == nil {
		t.Fatal("missing pane target accepted")
	}
	plan.Continue = false
	historical := map[string]string{
		"lead": "task-window-01", "deputy_a": "task-window-01-deputy-a",
		"deputy_b": "task-window-01-deputy-b", "blade": "task-window-01-a",
	}
	if err := crossWindowForPlan(plan, historical)(); err == nil {
		t.Fatal("historical alias accepted without continue")
	}
	plan.Continue = true
	if err := crossWindowForPlan(plan, historical)(); err != nil {
		t.Fatal(err)
	}
}

func TestR4gRosterRejectsForgedNameAndAllowsSharedPaneSession(t *testing.T) {
	plan := trioPlan{Session: "task-window-01", Panes: []trioPanePlan{
		{Role: "lead"}, {Role: "deputy_a", CLI: "Codex"}, {Role: "deputy_b"},
	}}
	forged := map[string]string{
		"lead": "task-window-01", "deputy_a": "evil-session", "deputy_b": "task-window-01-deputy-b",
	}
	if err := crossWindowForPlan(plan, forged)(); err == nil {
		t.Fatal("forged session accepted")
	}
	prev := paneSessionName
	paneSessionName = func(string, string) (string, error) { return plan.Session, nil }
	t.Cleanup(func() { paneSessionName = prev })
	shared := map[string]string{"lead": "%1", "deputy_a": "%2", "deputy_b": "%3"}
	if err := crossWindowForPlan(plan, shared)(); err != nil {
		t.Fatal(err)
	}
}

func TestR4fKimiReadyAndEffortBoundary(t *testing.T) {
	if !screenShowsModelAndEffort("Kimi ready", "kimi") {
		t.Fatal("kimi without a configured model was rejected")
	}
	if !screenShowsModelAndEffort("Gemini 4 Neon (High)", "agy") {
		t.Fatal("folded model and effort missed")
	}
	if effortWordMatches("xhigh", "high") || !effortWordMatches("effort high", "high") {
		t.Fatal("effort word boundary")
	}
	wt := t.TempDir()
	probe := seatLiveProbe{
		Status: seatStatusReadyIdle, MatchedProcess: "agy --model other-model --effort high",
		PaneCommand: "agy", WatermarkWT: wt, ScreenText: "Gemini 4 Neon (High)",
	}
	if state, err := classifySeatBoot(probe, "agy", wt); state != "failed" || err == nil {
		t.Fatalf("contradicting process args: state=%s err=%v", state, err)
	}
}

func TestR4fConnectFailedBlocksResend(t *testing.T) {
	dir := testStateDir(t)
	plan := trioPlan{Session: "task-window-01", TmuxPath: "/bin/echo"}
	if err := writeTrioConnectPhase(dir, plan.Session, "connect_failed"); err != nil {
		t.Fatal(err)
	}
	err := deliverTrioLead(plan, dir, plan.Session, "please do the task", "inst-r4f")
	if err == nil || !strings.Contains(err.Error(), "ERR_NO_AUTO_RESEND") {
		t.Fatal(err)
	}
}

func TestR4fVerdictChecksBeforeDelta(t *testing.T) {
	app, err := newConfiguredWebApp("en", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	_, err = emitScreenedVerdict(&sseWriter{w: rec, flush: rec}, app.studio, "lead", "exec-1", `{"authorization":"keep-me"}`)
	body := rec.Body.String()
	if err == nil || strings.Contains(body, "event: delta") || strings.Contains(body, "keep-me") || !strings.Contains(body, "event: error") {
		t.Fatalf("delta leaked: err=%v body=%s", err, body)
	}
}

func TestR4fStaleClosedBallotCanRefresh(t *testing.T) {
	app, err := newConfiguredWebApp("en", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	text := "signed once\n"
	caliber, _, err := sealCaliberASynthesis("run-r4f", text)
	if err != nil || caliber == "" || caliber == wholeFileSHA16(text) {
		t.Fatal(caliber, err)
	}
	turn := threadTurn{
		RunID: "run-r4f", Prompt: "task", Pipeline: "converge", Converged: true,
		Synthesis: text, SynthesisSHA16: wholeFileSHA16(text), WholeFileSHA16: wholeFileSHA16(text),
		WholeFileSHA256: wholeFileDigest(text), CaliberASHA16: caliber,
		Seats: []threadSeatTurn{
			{Role: "lead", Status: "done", Output: "a"},
			{Role: "deputy_a", Status: "done", Output: "b"},
		},
		Votes: []seatVoteRecord{
			{Role: "lead", Provider: "google", Verdict: "ACCEPT", SHA25616: caliber, AuthorAdopt: true},
			{Role: "deputy_a", Provider: "xai", Verdict: "ACCEPT", SHA25616: caliber},
		},
	}
	app.studio.mu.Lock()
	app.studio.threads = []*studioThread{{
		ID: "th", Turns: []threadTurn{turn},
		Lifecycle: &threadLifecycle{LastClosedRunID: "run-r4f", SlicesClosed: 1},
	}}
	app.studio.mu.Unlock()
	drafts, task := app.refreshConvergenceDrafts("th", "run-r4f", turn.Seats, nil)
	if len(drafts) != 2 || task == "" {
		t.Fatalf("stale closed ballot blocked refresh: %d %q", len(drafts), task)
	}
	turn.Votes[0].SHA25616 = wholeFileSHA16(text)
	turn.Votes[1].SHA25616 = wholeFileSHA16(text)
	app.studio.mu.Lock()
	app.studio.threads[0].Turns[0] = turn
	app.studio.mu.Unlock()
	if again, _ := app.refreshConvergenceDrafts("th", "run-r4f", turn.Seats, nil); again != nil {
		t.Fatal("current closed ballot was reopened")
	}
}

func TestR4fCustomRouteKeepsWriterAndIssueOverride(t *testing.T) {
	if got := compactWriterIDs("lead", "google", "custom:relay"); len(got) == 0 {
		t.Fatal("custom route wiped the writer set")
	}
	if _, ok, err := parseIssueLine("ISSUE"); err == nil || ok {
		t.Fatal("bare issue line accepted")
	}
	if _, ok, err := parseIssueLine("ISSUE\tQ1"); err == nil || ok {
		t.Fatal("tabbed issue line accepted")
	}
	dir := testStateDir(t)
	review := wholeFileDigest("task snapshot")
	st := convergeRoundState{
		synthesis: "ISSUE Q1 question closed done now", reviewBase: review,
		critiques: []threadSeatTurn{{Role: "deputy_a", Output: "ISSUE Q1 question open"}},
		votes:     []seatVoteRecord{{Role: "deputy_a", Verdict: "CONTEST", Blockers: 1, Note: "ISSUE Q1 question open still blocked"}},
	}
	if err := trackConvergenceMatrix(dir, "run-r4f-issue", 0, &st); err != nil || st.issues == nil || st.issues.OpenBlockers() != 1 {
		t.Fatalf("vote open should override the close: err=%v open=%d", err, openOrNeg(st))
	}
	clean := convergeRoundState{
		synthesis: "ISSUE C1 code_review closed fixed it", reviewBase: review,
		critiques: []threadSeatTurn{{Role: "deputy_a", Output: "ISSUE C1 code_review open"}},
		votes:     []seatVoteRecord{{Role: "deputy_a", Provider: "xai", Verdict: "ACCEPT", Blockers: 0}},
	}
	if err := trackConvergenceMatrix(dir, "run-r4f-close", 0, &clean); err != nil || clean.issues == nil || clean.issues.OpenBlockers() != 0 {
		t.Fatalf("initial close should clear the critique: err=%v open=%d", err, openOrNeg(clean))
	}
}

func openOrNeg(st convergeRoundState) int {
	if st.issues == nil {
		return -1
	}
	return st.issues.OpenBlockers()
}

func TestR4fAuthorVendorIsNotCrossVendor(t *testing.T) {
	dir := testStateDir(t)
	plan := trioPlan{Session: "task-window-01", Panes: []trioPanePlan{
		{Role: "lead", CLI: "agy", Provider: "google"},
		{Role: "deputy_a", CLI: "agy", Provider: "google"},
		{Role: "deputy_b", CLI: "codex", Provider: "openai"},
	}}
	if err := saveTrioManifestWithState(dir, plan, map[string]string{"lead": "task-window-01", "deputy_a": "task-window-01-a", "deputy_b": "task-window-01-b"}); err != nil {
		t.Fatal(err)
	}
	recs := []busRecord{
		{Seq: 1, TaskID: "t1", Provider: "google", Envelope: protocol.Envelope{Kind: "vote", FromSeat: "deputy_a"}},
		{Seq: 2, TaskID: "t1", Provider: "openai", Envelope: protocol.Envelope{Kind: "vote", FromSeat: "deputy_b"}},
	}
	err := rejectAuthorVendorVotes(dir, plan.Session, "lead", []string{"deputy_a", "deputy_b"}, recs, "t1")
	if err == nil || !strings.Contains(err.Error(), "ERR_QUORUM_UNMET") {
		t.Fatal(err)
	}
	err = rejectAuthorVendorVotes(dir, plan.Session, "lead", []string{"deputy_b"}, recs, "t1")
	if err != nil {
		t.Fatal(err)
	}
}
