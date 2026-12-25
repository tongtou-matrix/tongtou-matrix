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
	BallotSHA16     string                `json:"ballot_sha16"`
	RoundDigests    []string              `json:"round_digests"`
}

func matrixDiskFrom(m *IssueMatrix) issueMatrixDisk {
	current, hist := m.ExportState()
	if current == nil {
		current = map[string]IssueEntry{}
	}
	return issueMatrixDisk{
		Frozen: m.Frozen, Round1: append([]IssueEntry(nil), m.Round1Issues...),
		InitialBaseline: m.InitialBaseline, CurrentBaseline: m.CurrentBaseline,
		QuestionCount: m.QuestionCount, CodeReviewCount: m.CodeReviewCount,
		LastRound: m.LastRound, History: hist, Current: current,
		RunID: m.RunID, WholeFileSHA: m.WholeFileSHA, BallotSHA16: m.BallotSHA16,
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

func replayIssueMatrix(disk issueMatrixDisk) (*IssueMatrix, error) {
	m := &IssueMatrix{}
	base0 := disk.InitialBaseline
	if len(disk.RoundDigests) > 0 && disk.RoundDigests[0] != "" {
		base0 = disk.RoundDigests[0]
	}
	if err := m.FreezeRound1(base0, disk.Round1); err != nil {
		return nil, err
	}
	byRound := map[int][]IssueChange{}
	for _, change := range disk.History {
		byRound[change.Round] = append(byRound[change.Round], change)
	}
	for round := 2; round <= disk.LastRound; round++ {
		base := baselineForRound(disk, round, byRound[round], m.CurrentBaseline)
		if err := m.ApplyRound(round, base, entriesFromChanges(byRound[round])); err != nil {
			return nil, err
		}
	}
	if m.LastRound != disk.LastRound || m.InitialBaseline != disk.InitialBaseline || m.CurrentBaseline != disk.CurrentBaseline || !sameEntries(m.current, disk.Current) {
		return nil, evidenceGapErr("issue matrix replay mismatch")
	}
	m.RunID = disk.RunID
	m.WholeFileSHA = disk.WholeFileSHA
	m.BallotSHA16 = disk.BallotSHA16
	return m, nil
}

func baselineForRound(disk issueMatrixDisk, round int, changes []IssueChange, fallback string) string {
	if len(disk.RoundDigests) >= round && disk.RoundDigests[round-1] != "" {
		return disk.RoundDigests[round-1]
	}
	if len(changes) > 0 && changes[0].NextBaseline != "" {
		return changes[0].NextBaseline
	}
	return fallback
}

func entriesFromChanges(changes []IssueChange) []IssueEntry {
	out := make([]IssueEntry, 0, len(changes))
	for _, change := range changes {
		status := change.To
		if status == "" {
			status = issueOpen
		}
		out = append(out, IssueEntry{
			ID: change.ID, Category: change.Category, Status: status,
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

func matrixBlocksClose(dir, runID, wholeFileSHA, ballot16 string) error {
	m, err := loadIssueMatrix(dir, runID)
	if err != nil {
		return err
	}
	if m.current == nil || m.OpenBlockers() != 0 {
		return evidenceGapErr("issue matrix still has open blockers")
	}
	if m.RunID != runID || m.WholeFileSHA != wholeFileSHA || m.BallotSHA16 != ballot16 {
		return evidenceGapErr("issue matrix binding mismatch")
	}
	return nil
}
