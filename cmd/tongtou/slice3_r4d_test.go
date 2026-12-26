package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSlice3R4dParseReviseReload(t *testing.T) {
	dir := testStateDir(t)
	review := wholeFileDigest("task snapshot")
	first := "round one manuscript"
	st := convergeRoundState{
		synthesis: first, reviewBase: review,
		drafts:    []threadSeatTurn{{Role: "lead", Output: "prose\nISSUE Q1 question open"}},
		critiques: []threadSeatTurn{{Role: "deputy_a", Output: "ISSUE C1 code_review open\nnot an issue"}},
		votes:     []seatVoteRecord{{Role: "lead", Verdict: "CONTEST", Blockers: 1, Note: "needs work", SHA25616: "0123456789abcdef"}},
	}
	if err := trackConvergenceMatrix(dir, "run-r4d", 0, &st); err != nil {
		t.Fatal(err)
	}
	if st.issues == nil || st.issues.OpenBlockers() != 3 || st.issues.CurrentBaseline != review || st.issues.SynthesisSHA != wholeFileDigest(first) {
		t.Fatalf("freeze baseline=%s synthesis=%s open=%d", st.issues.CurrentBaseline, st.issues.SynthesisSHA, st.issues.OpenBlockers())
	}
	if err := matrixBlocksClose(dir, "run-r4d", wholeFileDigest(first), voteBallotSHA16(st.votes), review); err == nil {
		t.Fatal("open issues were treated as zero blockers")
	}
	revised := "revised manuscript\nISSUE Q1 question closed closure evidence\nISSUE VOTE-lead-R0 code_review closed requirement checked"
	st.synthesis = revised
	st.votes = []seatVoteRecord{{Role: "lead", Verdict: "ACCEPT", Blockers: 0, Note: "ISSUE C1 code_review closed second closure", SHA25616: wholeFileSHA16(revised)}}
	if err := trackConvergenceMatrix(dir, "run-r4d", 1, &st); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadIssueMatrix(dir, "run-r4d")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.OpenBlockers() != 0 || loaded.CurrentBaseline != review || loaded.SynthesisSHA != wholeFileDigest(revised) || loaded.QuestionCount != 1 || loaded.CodeReviewCount != 2 {
		t.Fatalf("reload base=%s synthesis=%s q=%d c=%d open=%d", loaded.CurrentBaseline, loaded.SynthesisSHA, loaded.QuestionCount, loaded.CodeReviewCount, loaded.OpenBlockers())
	}
	if err := matrixBlocksClose(dir, "run-r4d", wholeFileDigest(revised), voteBallotSHA16(st.votes), review); err != nil {
		t.Fatal(err)
	}
	const grammar = "ISSUE <id> <question|code_review> <open|closed> [reason=<reason>] <evidence>"
	if !strings.Contains(singlePassReviewRuleZH, grammar) || !strings.Contains(singlePassReviewRuleEN, grammar) {
		t.Fatal("production review prompt is missing the issue grammar")
	}
}

func TestSlice3R4dRejectsConflictIllegalAndUnevidencedClose(t *testing.T) {
	_, err := parseIssueTexts([]string{"ISSUE Q1 question open\nISSUE Q1 question closed hidden"})
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("same-id conflict: %v", err)
	}
	if _, ok, err := parseIssueLine("ISSUE Q1 bug open"); err == nil || ok {
		t.Fatal("illegal issue line was dropped")
	}
	if _, ok, err := parseIssueLine("ISSUE only two"); err == nil || ok {
		t.Fatal("incomplete issue line was dropped")
	}
	if _, ok, err := parseIssueLine("ordinary prose"); err != nil || ok {
		t.Fatal("non-issue prose was rejected")
	}
	entry, ok, err := parseIssueLine("ISSUE Q1 question closed done now")
	if err != nil || !ok || entry.ReopenReason != "" || entry.Evidence != "done now" {
		t.Fatalf("close evidence parsed as a reason: %+v %v", entry, err)
	}
	reasoned, ok, err := parseIssueLine("ISSUE Q1 question open reason=baseline_changed rolled back")
	if err != nil || !ok || reasoned.ReopenReason != reopenBaseline || reasoned.Evidence != "rolled back" {
		t.Fatalf("explicit reason: %+v %v", reasoned, err)
	}
	bare, ok, err := parseIssueLine("ISSUE Q1 question closed")
	if err != nil || !ok || bare.Evidence != "" {
		t.Fatal(err)
	}
	var matrix IssueMatrix
	if err := matrix.FreezeRound1("base", []IssueEntry{{ID: "Q1", Category: issueQuestion}}); err != nil {
		t.Fatal(err)
	}
	if err := matrix.ApplyRound(2, "base", []IssueEntry{bare}); err == nil {
		t.Fatal("close without evidence accepted")
	}
	if err := matrix.ApplyRound(2, "base", []IssueEntry{entry}); err != nil {
		t.Fatal(err)
	}
}

func TestSlice3R4dMissingMatrixCountsBaselinesAndEmptySwitch(t *testing.T) {
	dir := testStateDir(t)
	if !errors.Is(matrixBlocksClose(dir, "missing", strings.Repeat("ab", 32), "0123456789abcdef", "base"), errMatrixAbsent) {
		t.Fatal("missing matrix was ignored")
	}
	historical := prTurn("not yet converged")
	historical.Converged = false
	if isTurnConverged(historical, dir) {
		t.Fatal("unconverged historical fixture required a matrix")
	}
	historical.Converged = true
	if isTurnConverged(historical, dir) {
		t.Fatal("converged replay skipped a missing matrix")
	}
	if err := saveFrozenMatrix(dir, historical.RunID, historical.WholeFileSHA256, voteBallotSHA16(historical.Votes), reviewBaseFor(historical)); err != nil {
		t.Fatal(err)
	}
	if !isTurnConverged(historical, dir) {
		t.Fatal("matching matrix did not verify")
	}

	whole := strings.Repeat("cd", 32)
	m := &IssueMatrix{RunID: "run-tamper", WholeFileSHA: whole, SynthesisSHA: whole, BallotSHA16: "0123456789abcdef"}
	if err := m.FreezeRound1("review-base", []IssueEntry{{ID: "Q1", Category: issueQuestion}}); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyRound(2, "review-base", []IssueEntry{{ID: "Q1", Status: issueClosed, Evidence: "done"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveIssueMatrix(dir, "run-tamper", m); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "matrix", "run-tamper.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	counted := strings.Replace(string(raw), `"question_count":1`, `"question_count":9`, 1)
	if err := os.WriteFile(path, []byte(counted), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadIssueMatrix(dir, "run-tamper"); err == nil {
		t.Fatal("tampered category count reloaded")
	}
	based := strings.Replace(string(raw), `"PrevBaseline":"review-base"`, `"PrevBaseline":"other-base"`, 1)
	if err := os.WriteFile(path, []byte(based), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadIssueMatrix(dir, "run-tamper"); err == nil {
		t.Fatal("tampered history baseline reloaded")
	}

	var empty IssueMatrix
	if err := empty.FreezeRound1("base", nil); err != nil {
		t.Fatal(err)
	}
	if err := empty.ApplyRound(2, "other", nil); err == nil {
		t.Fatal("empty table switched baseline without evidence")
	}
	if err := empty.ApplyRound(2, "other", []IssueEntry{{ReopenReason: reopenBaseline, Evidence: "input replaced"}}); err != nil {
		t.Fatal(err)
	}
	if empty.CurrentBaseline != "other" || empty.OpenBlockers() != 0 {
		t.Fatalf("empty proof base=%s open=%d", empty.CurrentBaseline, empty.OpenBlockers())
	}
	empty.RunID = "run-empty"
	empty.WholeFileSHA = whole
	empty.SynthesisSHA = whole
	empty.BallotSHA16 = "fedcba9876543210"
	if err := saveIssueMatrix(dir, "run-empty", &empty); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadIssueMatrix(dir, "run-empty")
	if err != nil || reloaded.CurrentBaseline != "other" || reloaded.SynthesisSHA != whole {
		t.Fatalf("empty proof reload: %v %+v", err, reloaded)
	}
}
