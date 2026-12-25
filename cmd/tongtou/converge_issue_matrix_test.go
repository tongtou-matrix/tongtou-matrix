package main

import (
	"strings"
	"testing"
)

func TestIssueMatrixLocksRound1AndRejectsDrip(t *testing.T) {
	var matrix IssueMatrix
	err := matrix.FreezeRound1("abc111", []IssueEntry{
		{ID: "Q1", Category: issueQuestion},
		{ID: "C1", Category: issueCodeReview},
	})
	if err != nil {
		t.Fatal(err)
	}
	if matrix.QuestionCount != 1 || matrix.CodeReviewCount != 1 {
		t.Fatalf("counts q=%d c=%d", matrix.QuestionCount, matrix.CodeReviewCount)
	}
	err = matrix.ApplyRound(2, "abc111", []IssueEntry{{ID: "Q2", Category: issueQuestion, Status: issueOpen}})
	if err == nil || !strings.Contains(err.Error(), "new_regression") {
		t.Fatalf("drip: %v", err)
	}
	err = matrix.ApplyRound(2, "abc111", []IssueEntry{{ID: "Q1", Category: issueQuestion, Status: issueOpen, ReopenReason: reopenNewFact}})
	if err != nil {
		t.Fatal(err)
	}
	if err := matrix.ApplyRound(2, "abc111", []IssueEntry{{ID: "Q1", Status: issueClosed}}); err != nil {
		t.Fatal(err)
	}
	err = matrix.ApplyRound(3, "abc111", []IssueEntry{{ID: "Q1", Status: issueOpen}})
	if err == nil {
		t.Fatal("reopen without reason was accepted")
	}
	if err := matrix.ApplyRound(3, "def222", []IssueEntry{{ID: "Q1", Status: issueOpen, ReopenReason: reopenBaseline}}); err != nil {
		t.Fatal(err)
	}
	if err := matrix.ApplyRound(3, "abc111", []IssueEntry{{ID: "Q1", Status: issueOpen, ReopenReason: reopenWrittenMiss}}); err != nil {
		t.Fatal(err)
	}
	if err := matrix.ApplyRound(4, "abc111", []IssueEntry{{ID: "N1", Category: issueCodeReview, Status: issueOpen, ReopenReason: reopenNewRegression}}); err != nil {
		t.Fatal(err)
	}
	if matrix.CodeReviewCount != 2 {
		t.Fatalf("code count=%d", matrix.CodeReviewCount)
	}
	if !strings.Contains(fullFactorReviewClause("zh-CN"), "冻结对象") || !strings.Contains(fullFactorReviewClause("en"), "rollback") {
		t.Fatal("full-factor clause missing")
	}
}
