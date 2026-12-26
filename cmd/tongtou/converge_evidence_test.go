package main

import (
	"strings"
	"testing"
)

func TestSlice3R5InitialDiscoveryAndExplicitClosure(t *testing.T) {
	dir := testStateDir(t)
	st := convergeRoundState{
		reviewBase: wholeFileDigest("topic"),
		drafts:     []threadSeatTurn{{Output: "ISSUE D question open first evidence"}},
		critiques:  []threadSeatTurn{{Output: "ISSUE VOTE-lead-R0 code_review open original concern"}},
		synthesis:  "ISSUE D question closed documented decision",
		votes: []seatVoteRecord{
			{Role: "lead", Verdict: "CONTEST", Blockers: 1, Note: "ISSUE A code_review open initial vote finding"},
			{Role: "deputy_a", Verdict: "CONTEST", Blockers: 1, Note: "check rollback"},
		},
	}
	if err := trackConvergenceMatrix(dir, "review", 0, &st); err != nil {
		t.Fatal(err)
	}
	m, err := loadIssueMatrix(dir, "review")
	if err != nil {
		t.Fatal(err)
	}
	if m.OpenBlockers() != 3 || len(m.Round1Issues) != 4 || m.Round1Issues[0].Evidence != "first evidence" || m.current["A"].OpenedRound != 1 || m.current["A"].Evidence != "initial vote finding" {
		t.Fatalf("bad freeze %+v", m)
	}
	disk := matrixDiskFrom(m)
	disk.Round1[0].Evidence = "substituted after closure"
	if _, err := replayIssueMatrix(disk); err == nil {
		t.Fatal("lost original discovery binding")
	}
	st.votes = []seatVoteRecord{{Role: "lead", Verdict: "ACCEPT"}, {Role: "deputy_a", Verdict: "ACCEPT"}}
	st.synthesis = "approved"
	if err = trackConvergenceMatrix(dir, "review", 1, &st); err != nil {
		t.Fatal(err)
	}
	if st.issues.OpenBlockers() != 3 {
		t.Fatal("implicit vote closure")
	}
	st.synthesis = "ISSUE VOTE-lead-R0 code_review closed checked original\nISSUE A code_review closed confirmed fix\nISSUE VOTE-deputy_a-R0 code_review closed verified rollback"
	if err = trackConvergenceMatrix(dir, "review", 2, &st); err != nil {
		t.Fatal(err)
	}
	if err = matrixBlocksClose(dir, "review", wholeFileDigest(st.synthesis), voteBallotSHA16(st.votes), st.reviewBase); err != nil {
		t.Fatal(err)
	}
}

func TestSlice3R5BidirectionalConflict(t *testing.T) {
	for _, pair := range [][2]string{{"open", "closed"}, {"closed", "open"}} {
		st := convergeRoundState{reviewBase: "base", synthesis: "ISSUE A question " + pair[0] + " report",
			votes: []seatVoteRecord{{Role: "lead", Verdict: "ACCEPT", Note: "ISSUE A question " + pair[1] + " proof"}}}
		if err := trackConvergenceMatrix(testStateDir(t), "conflict", 0, &st); err == nil || !strings.Contains(err.Error(), "conflict") {
			t.Fatalf("conflict %+v: %v", pair, err)
		}
	}
}

func TestSlice3R5FrozenInputsAndSeparateProof(t *testing.T) {
	dir := testStateDir(t)
	turn := frozenMeshTurn("lead", "lead", "deputy_a")
	turn.InputSHA256 = wholeFileDigest("actual prompt with attachment data")
	turn.Files = []string{"a.md"}
	base := reviewBaseFor(turn)
	if err := saveFrozenMatrix(dir, turn.RunID, "manuscript", "ballot", base); err != nil {
		t.Fatal(err)
	}
	if err := matrixBlocksClose(dir, turn.RunID, "manuscript", "ballot", base); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*threadTurn){
		func(v *threadTurn) { q := *v.Quorum; q.Topic = "other"; v.Quorum = &q },
		func(v *threadTurn) { v.InputSHA256 = wholeFileDigest("new attachment content") },
		func(v *threadTurn) { v.Files = []string{"b.md"} },
		func(v *threadTurn) { v.Prompt = "changed" },
	} {
		v := turn
		change(&v)
		if matrixBlocksClose(dir, v.RunID, "manuscript", "ballot", reviewBaseFor(v)) == nil {
			t.Fatal("changed review accepted")
		}
	}
	m := &IssueMatrix{}
	if err := m.FreezeRound1(base, nil); err != nil {
		t.Fatal(err)
	}
	actual := IssueEntry{ID: "Q1", Category: issueQuestion, Status: issueOpen, ReopenReason: reopenBaseline, Evidence: "real issue"}
	if err := m.ApplyRound(2, "new", []IssueEntry{actual}); err == nil {
		t.Fatal("named issue consumed as proof")
	}
	proof := IssueEntry{ReopenReason: reopenBaseline, Evidence: "new files"}
	if err := m.ApplyRound(2, "new", []IssueEntry{proof, actual}); err == nil {
		t.Fatal("invalid issue silently dropped")
	}
	actual.ReopenReason = reopenNewRegression
	if err := m.ApplyRound(2, "new", []IssueEntry{proof, actual}); err != nil || m.OpenBlockers() != 1 {
		t.Fatalf("missing issue %v", err)
	}
}
