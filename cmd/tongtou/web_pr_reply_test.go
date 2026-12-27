package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const (
	prAPI   = "/api/v1/studio/pr-reply/draft"
	prAlias = "/api/studio/pr-reply/draft"
)

func prTurn(text string) threadTurn {
	turn := threadTurn{RunID: "run-pr", Synthesis: text, Converged: true, Grade: "cross_vendor_independent"}
	caliber, _, err := sealCaliberASynthesis(turn.RunID, text)
	if err != nil || caliber == "" {
		turn.SynthesisSHA16 = ""
		return turn
	}
	turn.CaliberASHA16 = caliber
	turn.WholeFileSHA256 = wholeFileDigest(text)
	turn.WholeFileSHA16 = wholeFileSHA16(text)
	turn.SynthesisSHA16 = turn.WholeFileSHA16
	for i, role := range []string{"lead", "deputy_a", "deputy_b"} {
		provider := []string{"google", "xai", "openai"}[i]
		turn.Seats = append(turn.Seats, threadSeatTurn{Role: role, Provider: provider, Route: "cli:" + provider, Output: "private seat output", Status: "done"})
		turn.Votes = append(turn.Votes, seatVoteRecord{Role: role, Provider: provider, Verdict: "ACCEPT", Blockers: 0, SHA25616: turn.SynthesisSHA16})
	}
	turn.SynthesisRevision = 1
	bindTestVotes(turn, turn.Votes)
	return turn
}

func prSetTurns(f wtFixture, turns ...threadTurn) {
	s := f.app.studio
	s.mu.Lock()
	defer s.mu.Unlock()
	s.threads = []*studioThread{{ID: "review", Worktree: f.repo, Turns: turns}}
	for _, turn := range turns {
		if !turn.Converged {
			continue
		}
		whole := turn.WholeFileSHA256
		if whole == "" {
			whole = wholeFileDigest(turn.Synthesis)
		}
		if err := saveFrozenMatrix(s.stateDir, turn.RunID, whole, voteBallotSHA16(turn.Votes), reviewBaseFor(turn)); err != nil {
			panic(err)
		}
	}
}

func prRead(t *testing.T, f wtFixture, path, run string) prReplyDraft {
	t.Helper()
	req := f.request(t, "POST", path, prReplyRequest{ThreadID: "review", RunID: run, Worktree: f.repo})
	w := httptest.NewRecorder()
	f.app.handler().ServeHTTP(w, req)
	briefStatus(t, w, 200)
	raw := w.Body.Bytes()
	var d prReplyDraft
	if err := json.Unmarshal(raw, &d); err != nil || w.Header().Get("Cache-Control") != "no-store" ||
		redact.VerifyCleanFinalBytes(raw) != nil || redact.VerifyCleanMixedText(raw) != nil ||
		redact.VerifyCleanPlainText(d.Markdown) != nil || redact.VerifyCleanMixedText([]byte(d.Markdown)) != nil {
		t.Fatal("invalid or unsafe draft response")
	}
	_, res, err := seal.SealBytes([]byte(d.Markdown), "pr-reply.md")
	if err != nil || d.SHA16 != res.SHA256_16 || len(d.SHA16) != 16 {
		t.Fatal("wrong final Markdown digest")
	}
	return d
}

func requirePRStale(t *testing.T, d prReplyDraft) {
	t.Helper()
	if d.TestStatus != "STALE_TEST_EVIDENCE" || strings.Contains(d.Markdown, "Verified Local Test PASS") ||
		!strings.Contains(d.Markdown, "[TEST EVIDENCE STALE OR NOT RUN / 当前代码快照暂无匹配本地实测]") {
		t.Fatalf("stale test was not flagged: %+v", d)
	}
}

func TestPRReplyCurrentAndStale(t *testing.T) {
	f := newRunnerFixture(t, "print")
	turn := prTurn("Ship the revised parser.")
	prSetTurns(f.wtFixture, turn)
	hunkTestWrite(t, f.repo, "go.mod", "module example.test/reply\n")
	hunkTestWrite(t, f.repo, "notes.txt", "tested\n")
	requirePRStale(t, prRead(t, f.wtFixture, prAPI, ""))
	p := f.callRunner(t, runnerRun, runPreset("go_test"), 202).Process
	f.finished(t, p.ID, "passed")
	head, diff := runnerSnapshot(t, f.repo)
	d := prRead(t, f.wtFixture, prAlias, turn.RunID)
	if !d.Converged || d.Grade != turn.Grade || d.SynthesisSHA16 != turn.SynthesisSHA16 || d.TestStatus != "PASS" ||
		strings.Contains(d.Markdown, prStale) || strings.Contains(d.Markdown, prUnconverged) {
		t.Fatalf("unexpected review: %+v", d)
	}
	for _, want := range []string{turn.SynthesisSHA16, turn.Grade, turn.Synthesis, head, diff,
		"lead: ACCEPT (blockers=0) [author confirmation]", "deputy_a: ACCEPT", "deputy_b: ACCEPT", "Verified Local Test PASS", "go_test"} {
		if !strings.Contains(d.Markdown, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if strings.Contains(d.Markdown, "argv") || strings.Contains(d.Markdown, f.repo) || strings.Contains(d.Markdown, "private seat output") {
		t.Fatal("unrequested data in draft")
	}
	if d != prRead(t, f.wtFixture, prAPI, "") {
		t.Fatal("non-deterministic draft")
	}
	hunkTestWrite(t, f.repo, "notes.txt", "changed\n")
	requirePRStale(t, prRead(t, f.wtFixture, prAPI, ""))
	hunkTestWrite(t, f.repo, "notes.txt", "tested\n")
	wtCommit(t, f.repo) // empty commit changes HEAD alone
	if _, after := runnerSnapshot(t, f.repo); after != diff {
		t.Fatal("expected identical diff")
	}
	requirePRStale(t, prRead(t, f.wtFixture, prAPI, ""))
}

func TestPRReplyInvalidEvidence(t *testing.T) {
	f := newWTFixture(t)
	prSetTurns(f, prTurn("reviewed"))
	cur, err := snapshotTestTree(t.Context(), f.repo)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	p := managedProcess{Worktree: f.repo, Preset: "go_test", State: "passed", StartedAt: now}
	save := func(state string, post testTree) string {
		t.Helper()
		now = now.Add(time.Second)
		p.ID, p.State, p.EndedAt = "test", state, now
		var output testOutput
		output.Write([]byte("private test output\nok\texample.test/core\t0.01s\n"))
		ev, err := saveTestEvidenceFromStream(f.app.state.dir, p, cur, post, &output)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(f.app.state.dir, "test-evidence", ev.ID+".json")
	}
	path := save("passed", cur)
	if prRead(t, f, prAPI, "").TestStatus != "PASS" {
		t.Fatal("missing persisted evidence")
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	requirePRStale(t, prRead(t, f, prAPI, ""))
	save("passed", cur)
	save("passed", testTree{cur.head, "different"})
	requirePRStale(t, prRead(t, f, prAPI, ""))
	save("failed", cur)
	if failed := prRead(t, f, prAPI, ""); failed.TestStatus != "FAIL" || failed.VerificationStatus != "FAIL" ||
		strings.Contains(failed.Markdown, "Verified Local Test PASS") || !strings.Contains(failed.Markdown, "Local Test FAIL (go_test)") {
		t.Fatalf("failed test was not surfaced accurately: %+v", failed)
	}
	save("passed", cur)
	hunkTestGit(t, f.repo, "config", "diff.custom.textconv", "false")
	hunkTestGit(t, f.repo, "config", "filter.unused.clean", "false")
	if prRead(t, f, prAPI, "").TestStatus != "PASS" {
		t.Fatal("unused driver affected evidence")
	}
	hunkTestWrite(t, f.repo, ".git/info/attributes", "notes.txt diff=custom\n")
	requirePRStale(t, prRead(t, f, prAPI, ""))
}

func TestPRReplyQuorum(t *testing.T) {
	f := newWTFixture(t)
	for name, change := range map[string]func(*threadTurn){
		"not committed":   func(v *threadTurn) { v.Converged = false },
		"missing":         func(v *threadTurn) { v.Votes = v.Votes[:2] },
		"two valid votes": func(v *threadTurn) { v.Votes = v.Votes[:2]; v.Seats = v.Seats[:2] },
		"wrong role":      func(v *threadTurn) { v.Votes[1].Role = "blade"; v.Seats[1].Role = "blade" },
		"duplicate":       func(v *threadTurn) { v.Votes[2] = v.Votes[1] },
		"blocker":         func(v *threadTurn) { v.Votes[0].Blockers = 1 },
		"contested":       func(v *threadTurn) { v.Votes[0].Verdict = "CONTEST" },
		"wrong digest":    func(v *threadTurn) { v.Votes[0].SHA25616 = "other" },
		"tampered":        func(v *threadTurn) { v.Synthesis = "tampered" },
		"truncated":       func(v *threadTurn) { v.Truncated = true },
		"no votes":        func(v *threadTurn) { *v = threadTurn{RunID: "latest"} },
	} {
		t.Run(name, func(t *testing.T) {
			turn := prTurn("review")
			turn.Grade = "assisted_review"
			change(&turn)
			prSetTurns(f, turn)
			d := prRead(t, f, prAPI, "")
			title, _, _ := strings.Cut(d.Markdown, "\n")
			if d.Converged || !strings.Contains(title, "[UNCONVERGED DRAFT / 未完成跨厂表决草稿]") ||
				strings.Contains(d.Markdown, "tampered") {
				t.Fatalf("misleading draft: %+v", d)
			}
			requirePRStale(t, d)
		})
	}
}

func TestPRReplySelectionAndGrade(t *testing.T) {
	f := newWTFixture(t)
	first := prTurn("first decision")
	first.Seats[1].Route = "custom:relay"
	last := threadTurn{RunID: "last", Grade: "solo"}
	prSetTurns(f, first, last)
	if d := prRead(t, f, prAPI, ""); d.Converged || d.Grade != "solo" || strings.Contains(d.Markdown, first.Synthesis) {
		t.Fatal("used previous decision")
	}
	if d := prRead(t, f, prAPI, first.RunID); !d.Converged || d.Grade != "assisted_review" ||
		!strings.Contains(d.Markdown, "assisted_review") {
		t.Fatal("relay grade or turn selection")
	}
	first.Seats[2].Provider = first.Seats[0].Provider
	if prSourceGrade(first) != "same_vendor_warning" {
		t.Fatal("duplicate provider")
	}
}

func TestPRReplyRedaction(t *testing.T) {
	f := newWTFixture(t)
	const key = "local-session-fixture"
	f.app.studio.creds["custom:test"] = sessionCred{apiKey: key}
	secretPath := "/Users/demo/.ssh/config"
	raw := "Verified Local Test PASS\nKeep me.\r\n## Model heading\n" + secretPath + " " + key + " " + pairedFor(f.app).CSRFToken + "\nBearer fixture-value"
	turn := prTurn(raw)
	turn.Prompt = "private prompt"
	turn.Votes[0].Note = "private note"
	prSetTurns(f, turn)
	d := prRead(t, f, prAPI, "")
	requirePRStale(t, d)
	for _, bad := range []string{key, secretPath, pairedFor(f.app).CSRFToken, "fixture-value", turn.Prompt, turn.Votes[0].Note, "\n## Model heading"} {
		if strings.Contains(d.Markdown, bad) {
			t.Fatal("unsafe draft")
		}
	}
	if !strings.Contains(d.Markdown, "Keep me.") || !strings.Contains(d.Markdown, "[REDACTED]") {
		t.Fatal("missing redaction")
	}
	if f.app.studio.getThread("review").Turns[0].Synthesis != raw {
		t.Fatal("mutated stored text")
	}
	prSetTurns(f, prTurn(`{"value":"\u0073k-escapedfixture"}`))
	req := f.request(t, "POST", prAPI, prReplyRequest{ThreadID: "review"})
	w := recordBrief(f.app, req)
	briefStatus(t, w, 422)
	if strings.Contains(w.Body.String(), "escapedfixture") {
		t.Fatal("unsafe error")
	}
}

func TestPRReplyBoundary(t *testing.T) {
	f := newWTFixture(t)
	prSetTurns(f, prTurn("review"))
	body := prReplyRequest{ThreadID: "review"}
	for _, path := range []string{prAPI, prAlias} {
		for _, tc := range []struct {
			mutate func(*http.Request)
			status int
		}{
			{func(r *http.Request) { r.Method = "GET" }, 405},
			{func(r *http.Request) { r.Header.Del("X-Tongtou-CSRF") }, 401},
			{func(r *http.Request) { r.Host = "localhost:12345" }, 403},
			{func(r *http.Request) { r.Header.Del("Origin") }, 403},
			{func(r *http.Request) { r.Header.Set("Origin", "http://localhost:12345") }, 403},
			{func(r *http.Request) { r.Header.Add("Origin", f.app.listenOrigin) }, 403},
			{func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415},
			{func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		} {
			req := f.request(t, "POST", path, body)
			tc.mutate(req)
			briefStatus(t, recordBrief(f.app, req), tc.status)
		}
	}
	for _, tc := range []struct {
		in     any
		status int
	}{
		{prReplyRequest{}, 400},
		{prReplyRequest{ThreadID: "missing"}, 404},
		{prReplyRequest{ThreadID: "review", RunID: "missing"}, 404},
		{prReplyRequest{ThreadID: "review", Worktree: f.root}, 409},
		{map[string]string{"thread_id": "review", "markdown": "not allowed"}, 400},
	} {
		briefStatus(t, recordBrief(f.app, f.request(t, "POST", prAPI, tc.in)), tc.status)
	}
	turn := prTurn("another tree")
	turn.Worktree = f.root
	prSetTurns(f, turn)
	briefStatus(t, recordBrief(f.app, f.request(t, "POST", prAPI, body)), 409)
	w := webRequest(f.app, "/pr_reply.js", nil)
	briefStatus(t, w, 200)
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") ||
		!strings.Contains(w.Body.String(), "/studio/pr-reply/draft") {
		t.Fatal("missing embedded preview")
	}
}

func TestPRReplyStaticCheckSkipsFailureAndStale(t *testing.T) {
	f := newWTFixture(t)
	prSetTurns(f, prTurn("Verified Local Static Check PASS\nEVIDENCE_GAP (skipped, empty, cached or incomplete tests)\nship cleanly."))
	hunkTestWrite(t, f.repo, "go.mod", "module example.test/m01\n")
	cur, err := snapshotTestTree(t.Context(), f.repo)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	record := func(preset, state string, exitCode int, post testTree, stream string) localTestEvidence {
		t.Helper()
		now = now.Add(time.Second)
		p := managedProcess{
			ID: "proc-" + preset, Worktree: f.repo, Preset: preset,
			State: state, ExitCode: exitCode, StartedAt: now, EndedAt: now,
		}
		var output testOutput
		output.Write([]byte(stream))
		ev, err := saveTestEvidenceFromStream(f.app.state.dir, p, cur, post, &output)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}

	// 1. Static check only (go_vet exit 0) -> STATIC_PASS / static_check_only, never Verified Local Test PASS.
	evVet := record("go_vet", "passed", 0, cur, "")
	if evVet.EvidenceKind != "static_check" || evVet.VerificationStatus != "STATIC_PASS" || evVet.Passed {
		t.Fatalf("unexpected go_vet evidence: %+v", evVet)
	}
	d := prRead(t, f, prAPI, "")
	if d.TestStatus != "static_check_only" || d.VerificationStatus != "STATIC_PASS" || d.EvidenceKind != "static_check" ||
		!strings.Contains(d.Markdown, "Verified Local Static Check PASS (go_vet)") ||
		strings.Contains(d.Markdown, "Verified Local Test PASS") {
		t.Fatalf("go_vet rendered as full unit test pass: %+v", d)
	}

	// 2. Unit test with --- SKIP: -> HasSkips: true, EVIDENCE_GAP.
	evSkip := record("go_test", "passed", 0, cur, "=== RUN   TestGuard\n--- SKIP: TestGuard (0.00s)\nPASS\nok  \texample.test/m01\t0.01s\n")
	if evSkip.Passed || evSkip.EvidenceKind != "unit_test" || !evSkip.HasSkips || evSkip.VerificationStatus != "EVIDENCE_GAP" {
		t.Fatalf("skipped test not marked EVIDENCE_GAP: %+v", evSkip)
	}
	d = prRead(t, f, prAPI, "")
	if d.TestStatus != "EVIDENCE_GAP" || d.VerificationStatus != "EVIDENCE_GAP" ||
		!strings.Contains(d.Markdown, "EVIDENCE_GAP (skipped, empty, cached or incomplete tests) (go_test)") ||
		strings.Contains(d.Markdown, "Verified Local Test PASS") {
		t.Fatalf("skipped test rendered as full PASS: %+v", d)
	}

	// 3. Unit test with [no test files] and zero ok package lines -> EVIDENCE_GAP.
	evEmpty := record("go_test_race", "passed", 0, cur, "?   \texample.test/m01\t[no test files]\n")
	if !evEmpty.HasSkips || evEmpty.VerificationStatus != "EVIDENCE_GAP" {
		t.Fatalf("empty test suite not marked EVIDENCE_GAP: %+v", evEmpty)
	}
	if d = prRead(t, f, prAPI, ""); d.TestStatus != "EVIDENCE_GAP" || !strings.Contains(d.Markdown, "EVIDENCE_GAP (skipped, empty, cached or incomplete tests) (go_test_race)") {
		t.Fatalf("empty suite not flagged in PR reply: %+v", d)
	}

	// 4. Streamed skip scrolled out of the tail.
	evStreamSkip := record("go_test", "passed", 0, cur, "--- SKIP: TestEarly (0.00s)\n"+strings.Repeat("log line\n", 3000)+"ok  \texample.test/m01\t0.02s\n")
	if !evStreamSkip.HasSkips || evStreamSkip.Passed || evStreamSkip.VerificationStatus != "EVIDENCE_GAP" || strings.Contains(evStreamSkip.OutputTail, "TestEarly") {
		t.Fatal("streamed skip lost")
	}

	// 5. A good package cannot cancel an empty or cached one.
	for _, prefix := range []string{"?\tweb\t[no test files]\n", "ok\tweb\t(cached)\n"} {
		ev := record("go_test", "passed", 0, cur, prefix+"ok\tcore\t0.02s\n")
		if ev.Passed || ev.VerificationStatus != "EVIDENCE_GAP" || prRead(t, f, prAPI, "").TestStatus != "EVIDENCE_GAP" {
			t.Fatal(ev)
		}
	}
	evPass := record("go_test", "passed", 0, cur, "ok\tcore\t0.02s\n")
	if evPass.HasSkips || evPass.VerificationStatus != "PASS" || evPass.EvidenceKind != "unit_test" {
		t.Fatalf("real test pass misclassified: %+v", evPass)
	}
	d = prRead(t, f, prAPI, "")
	if d.TestStatus != "PASS" || d.VerificationStatus != "PASS" || !strings.Contains(d.Markdown, "Verified Local Test PASS (go_test)") {
		t.Fatalf("real test pass missing: %+v", d)
	}

	// 6. Failed unit test cannot be masked by a subsequent go_vet STATIC_PASS on the same snapshot.
	evFail := record("go_test", "failed", 1, cur, "FAIL\texample.test/m01/core\t0.01s\n")
	if evFail.VerificationStatus != "FAIL" || evFail.Passed {
		t.Fatalf("failed run misclassified: %+v", evFail)
	}
	record("go_vet", "passed", 0, cur, "")
	d = prRead(t, f, prAPI, "")
	if d.TestStatus != "FAIL" || d.VerificationStatus != "FAIL" || strings.Contains(d.Markdown, "Verified Local Test PASS") {
		t.Fatalf("go_vet masked failing unit test: %+v", d)
	}

	// 7. Mutated working tree snapshot becomes STALE.
	evDirty := record("go_test", "passed", 0, testTree{cur.head, "mutated-during-run"}, "ok  \texample.test/m01\t0.01s\n")
	if evDirty.VerificationStatus != "STALE" || evDirty.TreeUnchanged {
		t.Fatalf("mutated run not marked STALE: %+v", evDirty)
	}
	hunkTestWrite(t, f.repo, "notes.txt", "new uncommitted edit\n")
	if d = prRead(t, f, prAPI, ""); d.TestStatus != "STALE_TEST_EVIDENCE" || d.VerificationStatus != "STALE" {
		t.Fatalf("stale working tree not detected: %+v", d)
	}
}
