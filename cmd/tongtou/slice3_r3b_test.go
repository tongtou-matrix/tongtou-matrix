package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiteralTruncatedMarkerDoesNotBlockCompleteSynthesis(t *testing.T) {
	text := "Discuss the literal [TRUNCATED marker inside a complete synthesis."
	if _, ok := gateVoteMaterial(testStateDir(t), text); !ok {
		t.Fatal("literal marker blocked a complete synthesis")
	}
}

func TestOversizeVoteGapKeepsRecoverableSpill(t *testing.T) {
	dir := testStateDir(t)
	text := strings.Repeat("Q", maxLosslessPreviewBytes+32)
	note, ok := gateVoteMaterial(dir, text)
	if !ok || note != "" {
		t.Fatalf("verified spill was not accepted: %q ok=%v", note, ok)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "lossless", "spill-*"))
	if len(matches) != 1 {
		t.Fatalf("spill files: %v", matches)
	}
}

func TestCloseRequiresEvidenceAndUnrelatedReasonStops(t *testing.T) {
	var matrix IssueMatrix
	if err := matrix.FreezeRound1("abc111", []IssueEntry{{ID: "Q1", Category: issueQuestion}}); err != nil {
		t.Fatal(err)
	}
	if err := matrix.ApplyRound(2, "abc111", []IssueEntry{{ID: "Q1", Status: issueClosed}}); err == nil {
		t.Fatal("close without evidence accepted")
	}
	if err := matrix.ApplyRound(2, "abc111", []IssueEntry{{ID: "Q1", Status: issueClosed, ReopenReason: reopenNewFact, Evidence: "done"}}); err == nil {
		t.Fatal("unrelated reopen reason accepted")
	}
	if err := matrix.ApplyRound(2, "def222", []IssueEntry{{ID: "Q1", Status: issueOpen, ReopenReason: reopenBaseline, Evidence: "note only"}}); err == nil {
		t.Fatal("same-status note licensed a baseline switch")
	}
}

func TestReplayRejectsTamperAndNilCurrent(t *testing.T) {
	dir := testStateDir(t)
	m := &IssueMatrix{RunID: "run-r3b", WholeFileSHA: strings.Repeat("ab", 32), SynthesisSHA: strings.Repeat("ab", 32), BallotSHA16: "0123456789abcdef"}
	if err := m.FreezeRound1(strings.Repeat("ab", 32), []IssueEntry{{ID: "Q1", Category: issueQuestion}}); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyRound(2, strings.Repeat("ab", 32), []IssueEntry{{ID: "Q1", Status: issueClosed, Evidence: "done"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveIssueMatrix(dir, "run-r3b", m); err != nil {
		t.Fatal(err)
	}
	if err := matrixBlocksClose(dir, "run-r3b", m.WholeFileSHA, m.BallotSHA16, m.InitialBaseline); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "matrix", "run-r3b.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(raw), `"Evidence":"done"`, `"Evidence":"forged"`, 1)
	if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadIssueMatrix(dir, "run-r3b"); err == nil {
		t.Fatal("tampered history reloaded")
	}
	nulled := strings.Replace(string(raw), `"current":`, `"current":null,"ignored":`, 1)
	if err := os.WriteFile(path, []byte(nulled), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadIssueMatrix(dir, "run-r3b"); err == nil {
		t.Fatal("nil current accepted")
	}
}

func TestDeliveryInstancesStayDistinct(t *testing.T) {
	dir := testStateDir(t)
	first := deliveryRecord{ThreadID: "th-r3b", ToRole: "deputy_a", InstanceID: "instone", OriginalSHA256: "aa", Staged: true}
	second := first
	second.InstanceID = "insttwo"
	second.ToRole = "deputy_b"
	if err := saveDeliveryRecord(dir, first); err != nil {
		t.Fatal(err)
	}
	if err := saveDeliveryRecord(dir, second); err != nil {
		t.Fatal(err)
	}
	got, err := loadDeliveryRecord(dir, "instone")
	if err != nil || got.ToRole != "deputy_a" || got.Delivered || !got.Staged {
		t.Fatalf("first %+v %v", got, err)
	}
	other, err := loadDeliveryRecord(dir, "insttwo")
	if err != nil || other.ToRole != "deputy_b" {
		t.Fatalf("second %+v %v", other, err)
	}
}
