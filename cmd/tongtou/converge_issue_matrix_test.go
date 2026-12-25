package main

import (
	"strings"
	"testing"
)

func TestIssueMatrixLocksRound1AndRejectsDrip(t *testing.T) {
	var matrix IssueMatrix
	if err := matrix.FreezeRound1("abc111", []IssueEntry{
		{ID: "Q1", Category: issueQuestion},
		{ID: "C1", Category: issueCodeReview},
	}); err != nil {
		t.Fatal(err)
	}
	if !matrix.Frozen || matrix.QuestionCount != 1 || matrix.CodeReviewCount != 1 || matrix.InitialBaseline != "abc111" {
		t.Fatalf("freeze %+v", matrix)
	}
	if err := matrix.FreezeRound1("abc111", nil); err == nil {
		t.Fatal("second freeze accepted")
	}
	err := matrix.ApplyRound(2, "abc111", []IssueEntry{{ID: "Q2", Category: issueQuestion, Status: issueOpen}})
	if err == nil || !strings.Contains(err.Error(), "new_regression") {
		t.Fatalf("drip: %v", err)
	}
	if matrix.QuestionCount != 1 || matrix.LastRound != 1 {
		t.Fatalf("failed batch mutated counts q=%d round=%d", matrix.QuestionCount, matrix.LastRound)
	}
	if err := matrix.ApplyRound(2, "abc111", []IssueEntry{{ID: " Q1", Status: issueOpen}}); err == nil {
		t.Fatal("padded id accepted")
	}
	if err := matrix.ApplyRound(2, "abc111", []IssueEntry{{ID: "Q1", Status: issueClosed, Evidence: "done"}}); err != nil {
		t.Fatal(err)
	}
	err = matrix.ApplyRound(3, "abc111", []IssueEntry{{ID: "Q1", Status: issueOpen}})
	if err == nil {
		t.Fatal("reopen without evidence was accepted")
	}
	if err := matrix.ApplyRound(3, "def222", []IssueEntry{{ID: "Q1", Status: issueOpen, ReopenReason: reopenBaseline, Evidence: "new base"}}); err != nil {
		t.Fatal(err)
	}
	if matrix.CurrentBaseline != "def222" {
		t.Fatalf("baseline %s", matrix.CurrentBaseline)
	}
	if err := matrix.ApplyRound(4, "abc111", []IssueEntry{{ID: "Q1", Status: issueOpen, ReopenReason: reopenWrittenMiss, Evidence: "miss"}}); err == nil {
		t.Fatal("baseline rollback without baseline_changed was accepted")
	}
	if err := matrix.ApplyRound(4, "abc111", []IssueEntry{{ID: "Q1", Status: issueClosed, ReopenReason: reopenBaseline, Evidence: "rollback"}}); err != nil {
		t.Fatal(err)
	}
	if err := matrix.ApplyRound(5, "abc111", []IssueEntry{{ID: "N1", Category: issueCodeReview, Status: issueOpen, ReopenReason: reopenNewRegression, Evidence: "regression"}}); err != nil {
		t.Fatal(err)
	}
	if matrix.CodeReviewCount != 2 || matrix.OpenBlockers() != 2 {
		t.Fatalf("code=%d open=%d", matrix.CodeReviewCount, matrix.OpenBlockers())
	}
	var empty IssueMatrix
	if err := empty.FreezeRound1("base", nil); err != nil || !empty.Frozen || empty.OpenBlockers() != 0 {
		t.Fatalf("empty freeze: %+v %v", empty, err)
	}
	if _, err := loadIssueMatrix("", "missing"); err == nil {
		t.Fatal("missing matrix closed")
	}
	if !strings.Contains(fullFactorReviewClause("zh-CN"), "冻结对象") || !strings.Contains(fullFactorReviewClause("en"), "rollback") {
		t.Fatal("full-factor clause missing")
	}
}
