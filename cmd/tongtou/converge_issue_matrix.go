package main

import (
	"fmt"
	"strings"
)

const (
	issueQuestion   = "question"
	issueCodeReview = "code_review"
	issueOpen       = "open"
	issueClosed     = "closed"

	reopenNewFact       = "new_fact"
	reopenBaseline      = "baseline_changed"
	reopenScope         = "scope_expanded"
	reopenWrittenMiss   = "written_miss"
	reopenNewRegression = "new_regression"
)

type IssueEntry struct {
	ID           string
	Category     string
	Status       string
	OpenedRound  int
	ReopenReason string
}

type IssueMatrix struct {
	Round1Issues    []IssueEntry
	BaselineCommit  string
	QuestionCount   int
	CodeReviewCount int
	frozen          map[string]IssueEntry
}

func (m *IssueMatrix) FreezeRound1(baseline string, entries []IssueEntry) error {
	if m == nil {
		return evidenceGapErr("issue matrix missing")
	}
	if strings.TrimSpace(baseline) == "" {
		return evidenceGapErr("baseline commit missing")
	}
	if len(m.frozen) != 0 {
		return evidenceGapErr("round-1 issue matrix already frozen")
	}
	m.BaselineCommit = baseline
	m.frozen = map[string]IssueEntry{}
	m.Round1Issues = nil
	for _, entry := range entries {
		if err := validateIssueEntry(entry, true); err != nil {
			return err
		}
		if _, ok := m.frozen[entry.ID]; ok {
			return evidenceGapErr("duplicate round-1 issue " + entry.ID)
		}
		entry.OpenedRound = 1
		entry.Status = issueOpen
		entry.ReopenReason = ""
		m.frozen[entry.ID] = entry
		m.Round1Issues = append(m.Round1Issues, entry)
		m.count(entry.Category)
	}
	return nil
}

func (m *IssueMatrix) ApplyRound(round int, baseline string, entries []IssueEntry) error {
	if m == nil || len(m.frozen) == 0 {
		return evidenceGapErr("round-1 issue matrix is not frozen")
	}
	if round < 2 {
		return evidenceGapErr("later rounds start at 2")
	}
	for _, entry := range entries {
		prev, known := m.frozen[entry.ID]
		if !known {
			if entry.ReopenReason != reopenNewRegression {
				return evidenceGapErr("new issue " + entry.ID + " requires new_regression")
			}
			if err := validateIssueEntry(entry, false); err != nil {
				return err
			}
			entry.OpenedRound = round
			entry.Status = issueOpen
			m.frozen[entry.ID] = entry
			m.count(entry.Category)
			continue
		}
		if prev.Status == issueClosed && entry.Status == issueOpen {
			if !legalReopen(entry.ReopenReason, m.BaselineCommit, baseline) {
				return evidenceGapErr("reopen of " + entry.ID + " lacks new_fact, baseline_changed, scope_expanded, or written_miss")
			}
		}
		if entry.Category != "" && entry.Category != prev.Category {
			return evidenceGapErr("issue category changed for " + entry.ID)
		}
		if entry.Status != "" {
			prev.Status = entry.Status
		}
		prev.ReopenReason = entry.ReopenReason
		m.frozen[entry.ID] = prev
	}
	if baseline != "" && baseline != m.BaselineCommit && !hasReason(entries, reopenBaseline) {
		return evidenceGapErr("baseline changed without baseline_changed")
	}
	return nil
}

func (m *IssueMatrix) count(category string) {
	switch category {
	case issueQuestion:
		m.QuestionCount++
	case issueCodeReview:
		m.CodeReviewCount++
	}
}

func validateIssueEntry(entry IssueEntry, round1 bool) error {
	if strings.TrimSpace(entry.ID) == "" {
		return evidenceGapErr("issue id missing")
	}
	if entry.Category != issueQuestion && entry.Category != issueCodeReview {
		return evidenceGapErr("issue category must be question or code_review")
	}
	if round1 && entry.ReopenReason != "" {
		return evidenceGapErr("round-1 issue cannot carry a reopen reason")
	}
	return nil
}

func legalReopen(reason, frozenBaseline, nextBaseline string) bool {
	switch reason {
	case reopenNewFact, reopenScope, reopenWrittenMiss:
		return true
	case reopenBaseline:
		return nextBaseline != "" && nextBaseline != frozenBaseline
	default:
		return false
	}
}

func hasReason(entries []IssueEntry, reason string) bool {
	for _, entry := range entries {
		if entry.ReopenReason == reason {
			return true
		}
	}
	return false
}

func fullFactorReviewClause(locale string) string {
	if locale == "zh-CN" {
		return "一次性核对冻结对象、时间、实测、依赖、门禁、回滚与同类排查。议题质询与代码复核分开计数。"
	}
	return "Check the frozen object, time, measurements, dependencies, gates, rollback, and sibling paths in one pass. Count issue questions and code review separately."
}

func matrixStatus(m *IssueMatrix, id string) string {
	if m == nil || m.frozen == nil {
		return ""
	}
	return m.frozen[id].Status
}

func formatIssueID(round int, id string) string {
	return fmt.Sprintf("r%d:%s", round, id)
}
