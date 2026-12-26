package main

import (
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
	VoteRole     string `json:"vote_role,omitempty"`
	ID           string
	Category     string
	Status       string
	OpenedRound  int
	ReopenReason string
	Evidence     string
}

type IssueChange struct {
	VoteRole     string `json:"vote_role,omitempty"`
	Round        int
	ID           string
	From         string
	To           string
	Reason       string
	Evidence     string
	PrevBaseline string
	NextBaseline string
	Category     string
}

type IssueMatrix struct {
	Frozen          bool
	Round1Issues    []IssueEntry
	InitialBaseline string
	CurrentBaseline string
	QuestionCount   int
	CodeReviewCount int
	LastRound       int
	History         []IssueChange
	RunID           string
	WholeFileSHA    string
	SynthesisSHA    string
	BallotSHA16     string
	RoundDigests    []string
	current         map[string]IssueEntry
}

func (m *IssueMatrix) FreezeRound1(baseline string, entries []IssueEntry) error {
	if m == nil {
		return evidenceGapErr("issue matrix missing")
	}
	if m.Frozen {
		return evidenceGapErr("round-1 issue matrix already frozen")
	}
	if strings.TrimSpace(baseline) == "" {
		return evidenceGapErr("baseline commit missing")
	}
	next, err := validateRoundBatch(nil, 1, entries, true)
	if err != nil {
		return err
	}
	m.Frozen = true
	m.InitialBaseline = baseline
	m.CurrentBaseline = baseline
	m.LastRound = 1
	m.current = map[string]IssueEntry{}
	m.Round1Issues = nil
	m.QuestionCount = 0
	m.CodeReviewCount = 0
	for _, entry := range next {
		entry.OpenedRound = 1
		entry.Status = issueOpen
		entry.ReopenReason = ""
		m.current[entry.ID] = entry
		m.Round1Issues = append(m.Round1Issues, entry)
		m.count(entry.Category)
	}
	m.RoundDigests = []string{baseline}
	return nil
}

func (m *IssueMatrix) ApplyRound(round int, baseline string, entries []IssueEntry) error {
	if m == nil || !m.Frozen {
		return evidenceGapErr("round-1 issue matrix is not frozen")
	}
	if round != m.LastRound+1 {
		return evidenceGapErr("round is not the next monotonic round")
	}
	if strings.TrimSpace(baseline) == "" {
		return evidenceGapErr("baseline commit missing")
	}
	working, proof := entries, ""
	if len(m.current) == 0 && baseline != m.CurrentBaseline {
		working, proof = splitBaselineProof(entries)
		if proof == "" {
			return evidenceGapErr("baseline changed without baseline_changed evidence")
		}
	}
	nextEntries, err := validateRoundBatch(m.current, round, working, false)
	if err != nil {
		return err
	}
	if baseline != m.CurrentBaseline && len(m.current) > 0 && !affectedBaselineChange(m.current, nextEntries) {
		return evidenceGapErr("baseline changed without baseline_changed evidence")
	}
	if baseline == m.CurrentBaseline {
		for _, entry := range nextEntries {
			if entry.ReopenReason == reopenBaseline {
				return evidenceGapErr("baseline_changed without a baseline change")
			}
		}
	}
	prevBase := m.CurrentBaseline
	snap := cloneEntries(m.current)
	hist := append([]IssueChange(nil), m.History...)
	for _, entry := range nextEntries {
		prev, known := snap[entry.ID]
		if !known {
			entry.OpenedRound = round
			entry.Status = issueOpen
			snap[entry.ID] = entry
			hist = append(hist, IssueChange{Round: round, ID: entry.ID, VoteRole: entry.VoteRole, To: issueOpen, Reason: entry.ReopenReason, Evidence: entry.Evidence, PrevBaseline: prevBase, NextBaseline: baseline, Category: entry.Category})
			continue
		}
		from := prev.Status
		if entry.Status != "" {
			prev.Status = entry.Status
		}
		prev.ReopenReason = entry.ReopenReason
		prev.Evidence = entry.Evidence
		snap[entry.ID] = prev
		hist = append(hist, IssueChange{Round: round, ID: entry.ID, From: from, To: prev.Status, Reason: entry.ReopenReason, Evidence: entry.Evidence, PrevBaseline: prevBase, NextBaseline: baseline, Category: prev.Category})
	}
	if proof != "" {
		hist = append(hist, IssueChange{Round: round, Reason: reopenBaseline, Evidence: proof, PrevBaseline: prevBase, NextBaseline: baseline})
	}
	q, c := 0, 0
	for _, entry := range m.Round1Issues {
		if entry.Category == issueQuestion {
			q++
		} else if entry.Category == issueCodeReview {
			c++
		}
	}
	for id, entry := range snap {
		if _, orig := indexRound1(m.Round1Issues, id); orig {
			continue
		}
		if entry.Category == issueQuestion {
			q++
		} else if entry.Category == issueCodeReview {
			c++
		}
	}
	m.current = snap
	m.History = hist
	m.LastRound = round
	m.QuestionCount = q
	m.CodeReviewCount = c
	if baseline != m.CurrentBaseline {
		m.CurrentBaseline = baseline
	}
	m.RoundDigests = append(m.RoundDigests, baseline)
	return nil
}

func (m *IssueMatrix) ExportState() (map[string]IssueEntry, []IssueChange) {
	if m == nil {
		return nil, nil
	}
	return cloneEntries(m.current), append([]IssueChange(nil), m.History...)
}

func (m *IssueMatrix) OpenBlockers() int {
	if m == nil || !m.Frozen {
		return -1
	}
	n := 0
	for _, entry := range m.current {
		if entry.Status == issueOpen {
			n++
		}
	}
	return n
}

func validateRoundBatch(prev map[string]IssueEntry, round int, entries []IssueEntry, round1 bool) ([]IssueEntry, error) {
	seen := map[string]bool{}
	out := make([]IssueEntry, 0, len(entries))
	for _, entry := range entries {
		id, err := canonicalIssueID(entry.ID)
		if err != nil {
			return nil, err
		}
		if seen[id] {
			return nil, evidenceGapErr("conflicting issue " + id)
		}
		seen[id] = true
		entry.ID = id
		if entry.Status != "" && entry.Status != issueOpen && entry.Status != issueClosed {
			return nil, evidenceGapErr("issue status must be open or closed")
		}
		prior, known := prev[id]
		if round1 {
			if entry.ReopenReason != "" || entry.Status == issueClosed {
				return nil, evidenceGapErr("round-1 discovery must be open without a reopen reason")
			}
			if entry.Category != issueQuestion && entry.Category != issueCodeReview {
				return nil, evidenceGapErr("issue category must be question or code_review")
			}
			out = append(out, entry)
			continue
		}
		if !known {
			if entry.Status == issueClosed || (entry.ReopenReason != reopenNewRegression && entry.VoteRole == "") || strings.TrimSpace(entry.Evidence) == "" {
				return nil, evidenceGapErr("new issue " + id + " requires new_regression evidence")
			}
			if entry.Category != issueQuestion && entry.Category != issueCodeReview {
				return nil, evidenceGapErr("issue category must be question or code_review")
			}
			out = append(out, entry)
			continue
		}
		if entry.Category != "" && entry.Category != prior.Category {
			return nil, evidenceGapErr("issue category changed for " + id)
		}
		entry.Category = prior.Category
		reopening := prior.Status == issueClosed && entry.Status == issueOpen
		closing := prior.Status == issueOpen && entry.Status == issueClosed
		if closing && strings.TrimSpace(entry.Evidence) == "" {
			return nil, evidenceGapErr("close of " + id + " lacks evidence")
		}
		if reopening {
			if !legalReopen(entry.ReopenReason) || strings.TrimSpace(entry.Evidence) == "" {
				return nil, evidenceGapErr("reopen of " + id + " lacks evidence")
			}
		} else if entry.ReopenReason != "" && entry.ReopenReason != reopenBaseline {
			return nil, evidenceGapErr("unrelated reopen reason on " + id)
		}
		if entry.ReopenReason != "" && strings.TrimSpace(entry.Evidence) == "" {
			return nil, evidenceGapErr("reopen reason requires evidence")
		}
		out = append(out, entry)
	}
	return out, nil
}

func canonicalIssueID(id string) (string, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(id) != id || strings.ContainsAny(id, " \t\r\n") {
		return "", evidenceGapErr("issue id is empty or padded")
	}
	return id, nil
}

func legalReopen(reason string) bool {
	switch reason {
	case reopenNewFact, reopenScope, reopenWrittenMiss, reopenBaseline:
		return true
	default:
		return false
	}
}

func affectedBaselineChange(prev map[string]IssueEntry, entries []IssueEntry) bool {
	for _, entry := range entries {
		if entry.ReopenReason != reopenBaseline || strings.TrimSpace(entry.Evidence) == "" {
			continue
		}
		prior, ok := prev[entry.ID]
		if !ok {
			continue
		}
		nextStatus := entry.Status
		if nextStatus == "" {
			nextStatus = prior.Status
		}
		if prior.Status != nextStatus {
			return true
		}
	}
	return false
}

func (m *IssueMatrix) count(category string) {
	switch category {
	case issueQuestion:
		m.QuestionCount++
	case issueCodeReview:
		m.CodeReviewCount++
	}
}

func cloneEntries(in map[string]IssueEntry) map[string]IssueEntry {
	out := make(map[string]IssueEntry, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func indexRound1(entries []IssueEntry, id string) (IssueEntry, bool) {
	for _, entry := range entries {
		if entry.ID == id {
			return entry, true
		}
	}
	return IssueEntry{}, false
}

func fullFactorReviewClause(locale string) string {
	if locale == "zh-CN" {
		return "一次性核对冻结对象、时间、实测、依赖、门禁、回滚与同类排查。议题质询与代码复核分开计数。"
	}
	return "Check the frozen object, time, measurements, dependencies, gates, rollback, and sibling paths in one pass. Count issue questions and code review separately."
}

func matrixStatus(m *IssueMatrix, id string) string {
	if m == nil || m.current == nil {
		return ""
	}
	return m.current[id].Status
}
