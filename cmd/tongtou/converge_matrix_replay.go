package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var errMatrixAbsent = errors.New("issue matrix absent")

type issueMatrixDisk struct {
	Round1SHA       string                `json:"round1_sha,omitempty"`
	Frozen          bool                  `json:"frozen"`
	Round1          []IssueEntry          `json:"round1"`
	InitialBaseline string                `json:"initial_baseline"`
	CurrentBaseline string                `json:"current_baseline"`
	QuestionCount   int                   `json:"question_count"`
	CodeReviewCount int                   `json:"code_review_count"`
	LastRound       int                   `json:"last_round"`
	History         []IssueChange         `json:"history"`
	Current         map[string]IssueEntry `json:"current"`
	RunID           string                `json:"run_id"`
	WholeFileSHA    string                `json:"whole_file_sha"`
	SynthesisSHA    string                `json:"synthesis_sha"`
	BallotSHA16     string                `json:"ballot_sha16"`
	RoundDigests    []string              `json:"round_digests"`
}

func matrixDiskFrom(m *IssueMatrix) issueMatrixDisk {
	current, hist := m.ExportState()
	if current == nil {
		current = map[string]IssueEntry{}
	}
	return issueMatrixDisk{
		Round1SHA: discoveryDigest(m.Round1Issues), Frozen: m.Frozen, Round1: append([]IssueEntry(nil), m.Round1Issues...),
		InitialBaseline: m.InitialBaseline, CurrentBaseline: m.CurrentBaseline,
		QuestionCount: m.QuestionCount, CodeReviewCount: m.CodeReviewCount,
		LastRound: m.LastRound, History: hist, Current: current,
		RunID: m.RunID, WholeFileSHA: m.WholeFileSHA, SynthesisSHA: m.SynthesisSHA, BallotSHA16: m.BallotSHA16,
		RoundDigests: append([]string(nil), m.RoundDigests...),
	}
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
		if os.IsNotExist(err) {
			return nil, errMatrixAbsent
		}
		return nil, evidenceGapErr("issue matrix missing")
	}
	var disk issueMatrixDisk
	if err := json.Unmarshal(raw, &disk); err != nil || !disk.Frozen {
		return nil, evidenceGapErr("issue matrix unreadable")
	}
	if disk.Current == nil {
		return nil, evidenceGapErr("issue matrix current missing")
	}
	return replayIssueMatrix(disk)
}

// Older matrices had no first-round evidence. Keep their empty digest valid.
func discoveryDigest(items []IssueEntry) string {
	for _, item := range items {
		if item.Evidence != "" {
			b, _ := json.Marshal(items)
			return digestHex(b)
		}
	}
	return ""
}

func replayIssueMatrix(disk issueMatrixDisk) (*IssueMatrix, error) {
	if disk.Round1SHA != discoveryDigest(disk.Round1) {
		return nil, evidenceGapErr("issue matrix initial discovery mismatch")
	}
	if strings.TrimSpace(disk.InitialBaseline) == "" || disk.SynthesisSHA == "" || disk.WholeFileSHA == "" || disk.SynthesisSHA != disk.WholeFileSHA {
		return nil, evidenceGapErr("issue matrix manuscript binding mismatch")
	}
	if disk.LastRound < 1 || len(disk.RoundDigests) != disk.LastRound || disk.RoundDigests[0] != disk.InitialBaseline {
		return nil, evidenceGapErr("issue matrix baseline chain broken")
	}
	questions, reviews := recountIssueCategories(disk.Round1, disk.History)
	if questions != disk.QuestionCount || reviews != disk.CodeReviewCount {
		return nil, evidenceGapErr("issue matrix category count mismatch")
	}
	m := &IssueMatrix{}
	if err := m.FreezeRound1(disk.InitialBaseline, disk.Round1); err != nil {
		return nil, err
	}
	byRound := map[int][]IssueChange{}
	for _, change := range disk.History {
		byRound[change.Round] = append(byRound[change.Round], change)
	}
	consumed := 0
	for round := 2; round <= disk.LastRound; round++ {
		changes := byRound[round]
		consumed += len(changes)
		next, err := strictRoundBaseline(disk, round, changes, m.CurrentBaseline)
		if err != nil {
			return nil, err
		}
		if err := historyMatchesPrior(m, changes); err != nil {
			return nil, err
		}
		if err := m.ApplyRound(round, next, entriesFromChanges(changes)); err != nil {
			return nil, err
		}
	}
	if consumed != len(disk.History) || m.LastRound != disk.LastRound || m.InitialBaseline != disk.InitialBaseline || m.CurrentBaseline != disk.CurrentBaseline || !sameEntries(m.current, disk.Current) {
		return nil, evidenceGapErr("issue matrix replay mismatch")
	}
	m.RunID = disk.RunID
	m.WholeFileSHA = disk.WholeFileSHA
	m.SynthesisSHA = disk.SynthesisSHA
	m.BallotSHA16 = disk.BallotSHA16
	return m, nil
}

func strictRoundBaseline(disk issueMatrixDisk, round int, changes []IssueChange, current string) (string, error) {
	if round < 1 || len(disk.RoundDigests) < round || disk.RoundDigests[round-1] == "" {
		return "", evidenceGapErr("issue matrix round baseline missing")
	}
	next := disk.RoundDigests[round-1]
	if len(changes) == 0 {
		if next != current {
			return "", evidenceGapErr("issue matrix baseline chain broken")
		}
		return current, nil
	}
	for _, change := range changes {
		if change.Round != round || change.PrevBaseline == "" || change.NextBaseline == "" || change.PrevBaseline != current || change.NextBaseline != next {
			return "", evidenceGapErr("issue matrix baseline chain broken")
		}
	}
	return next, nil
}

func historyMatchesPrior(m *IssueMatrix, changes []IssueChange) error {
	for _, change := range changes {
		if change.ID == "" && change.Reason == reopenBaseline {
			if strings.TrimSpace(change.Evidence) == "" {
				return evidenceGapErr("baseline changed without baseline_changed evidence")
			}
			continue
		}
		current, known := m.current[change.ID]
		if change.From == "" {
			if known {
				return evidenceGapErr("issue matrix history status mismatch")
			}
			continue
		}
		if !known || current.Status != change.From {
			return evidenceGapErr("issue matrix history status mismatch")
		}
	}
	return nil
}

func recountIssueCategories(round1 []IssueEntry, history []IssueChange) (int, int) {
	seen := map[string]string{}
	for _, entry := range round1 {
		seen[entry.ID] = entry.Category
	}
	for _, change := range history {
		if change.ID == "" {
			continue
		}
		if _, ok := seen[change.ID]; ok {
			continue
		}
		seen[change.ID] = change.Category
	}
	questions, reviews := 0, 0
	for _, category := range seen {
		switch category {
		case issueQuestion:
			questions++
		case issueCodeReview:
			reviews++
		}
	}
	return questions, reviews
}

func entriesFromChanges(changes []IssueChange) []IssueEntry {
	out := make([]IssueEntry, 0, len(changes))
	for _, change := range changes {
		if change.ID == "" && change.Reason == reopenBaseline {
			out = append(out, IssueEntry{ReopenReason: change.Reason, Evidence: change.Evidence})
			continue
		}
		status := change.To
		if status == "" {
			status = issueOpen
		}
		out = append(out, IssueEntry{
			ID: change.ID, VoteRole: change.VoteRole, Category: change.Category, Status: status,
			ReopenReason: change.Reason, Evidence: change.Evidence,
		})
	}
	return out
}

func sameEntries(got, want map[string]IssueEntry) bool {
	if want == nil || got == nil || len(got) != len(want) {
		return false
	}
	for id, entry := range want {
		if got[id] != entry {
			return false
		}
	}
	return true
}

func matrixBlocksClose(dir, runID, wholeFileSHA, ballot16, expectedReviewBase string) error {
	m, err := loadIssueMatrix(dir, runID)
	if err != nil {
		return err
	}
	if expectedReviewBase == "" || m.InitialBaseline != expectedReviewBase || m.CurrentBaseline != expectedReviewBase {
		return evidenceGapErr("review object changed since freeze")
	}
	if m.current == nil || m.OpenBlockers() != 0 {
		return evidenceGapErr("issue matrix still has open blockers")
	}
	if m.RunID != runID || m.WholeFileSHA != wholeFileSHA || m.SynthesisSHA != wholeFileSHA || m.BallotSHA16 != ballot16 {
		return evidenceGapErr("issue matrix binding mismatch")
	}
	return nil
}
