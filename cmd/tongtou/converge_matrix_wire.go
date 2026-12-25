package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

func entriesFromVotes(votes []seatVoteRecord, matrix *IssueMatrix) []IssueEntry {
	known := map[string]IssueEntry{}
	if matrix != nil {
		known, _ = matrix.ExportState()
	}
	var out []IssueEntry
	for _, vote := range votes {
		id := "vote-" + strings.ToLower(vote.Role)
		prev, exists := known[id]
		switch vote.Verdict {
		case "CONTEST":
			if !exists {
				entry := IssueEntry{ID: id, Category: issueCodeReview, Status: issueOpen}
				if matrix != nil && matrix.Frozen {
					entry.ReopenReason = reopenNewRegression
					entry.Evidence = "contest"
				}
				out = append(out, entry)
				continue
			}
			if prev.Status == issueClosed {
				out = append(out, IssueEntry{ID: id, Status: issueOpen, ReopenReason: reopenNewFact, Evidence: "contest vote"})
			}
		case "ACCEPT":
			if exists && prev.Status == issueOpen {
				out = append(out, IssueEntry{ID: id, Status: issueClosed, Evidence: "accept vote"})
			}
		}
	}
	return out
}

func trackConvergenceMatrix(dir, runID string, round int, st *convergeRoundState) error {
	if st.issues == nil {
		m := &IssueMatrix{}
		if err := m.FreezeRound1(runID, entriesFromVotes(st.votes, nil)); err != nil {
			return err
		}
		st.issues = m
		return saveIssueMatrix(dir, runID, m)
	}
	if err := st.issues.ApplyRound(round+1, runID, entriesFromVotes(st.votes, st.issues)); err != nil {
		return err
	}
	return saveIssueMatrix(dir, runID, st.issues)
}

func saveIssueMatrix(dir, runID string, m *IssueMatrix) error {
	if m == nil || strings.Contains(runID, "..") || strings.ContainsAny(runID, `/\`) {
		return evidenceGapErr("issue matrix path rejected")
	}
	root, err := resolveStateDir(dir)
	if err != nil {
		return err
	}
	folder := filepath.Join(root, "matrix")
	if err := privateDirectory(folder); err != nil {
		return err
	}
	current, hist := m.ExportState()
	raw, err := json.Marshal(struct {
		Frozen          bool                  `json:"frozen"`
		Round1          []IssueEntry          `json:"round1"`
		InitialBaseline string                `json:"initial_baseline"`
		CurrentBaseline string                `json:"current_baseline"`
		QuestionCount   int                   `json:"question_count"`
		CodeReviewCount int                   `json:"code_review_count"`
		LastRound       int                   `json:"last_round"`
		History         []IssueChange         `json:"history"`
		Current         map[string]IssueEntry `json:"current"`
	}{m.Frozen, append([]IssueEntry(nil), m.Round1Issues...), m.InitialBaseline, m.CurrentBaseline, m.QuestionCount, m.CodeReviewCount, m.LastRound, hist, current})
	if err != nil {
		return err
	}
	return writeAtomicFile(filepath.Join(folder, runID+".json"), append(raw, '\n'))
}

func loadIssueMatrix(dir, runID string) (*IssueMatrix, error) {
	if strings.Contains(runID, "..") || strings.ContainsAny(runID, `/\`) {
		return nil, evidenceGapErr("issue matrix path rejected")
	}
	root, err := resolveStateDir(dir)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(root, "matrix", runID+".json"))
	if err != nil {
		return nil, evidenceGapErr("issue matrix missing")
	}
	var disk struct {
		Frozen          bool                  `json:"frozen"`
		Round1          []IssueEntry          `json:"round1"`
		InitialBaseline string                `json:"initial_baseline"`
		CurrentBaseline string                `json:"current_baseline"`
		QuestionCount   int                   `json:"question_count"`
		CodeReviewCount int                   `json:"code_review_count"`
		LastRound       int                   `json:"last_round"`
		History         []IssueChange         `json:"history"`
		Current         map[string]IssueEntry `json:"current"`
	}
	if err := json.Unmarshal(raw, &disk); err != nil || !disk.Frozen {
		return nil, evidenceGapErr("issue matrix unreadable")
	}
	return &IssueMatrix{
		Frozen: disk.Frozen, Round1Issues: disk.Round1, InitialBaseline: disk.InitialBaseline,
		CurrentBaseline: disk.CurrentBaseline, QuestionCount: disk.QuestionCount, CodeReviewCount: disk.CodeReviewCount,
		LastRound: disk.LastRound, History: disk.History, current: disk.Current,
	}, nil
}

func matrixBlocksClose(dir, runID string) error {
	m, err := loadIssueMatrix(dir, runID)
	if err != nil {
		return err
	}
	if m.OpenBlockers() != 0 {
		return evidenceGapErr("issue matrix still has open blockers")
	}
	fresh, err := loadIssueMatrix(dir, runID)
	if err != nil || fresh.LastRound != m.LastRound || fresh.CurrentBaseline != m.CurrentBaseline {
		return evidenceGapErr("issue matrix replay mismatch")
	}
	return nil
}
