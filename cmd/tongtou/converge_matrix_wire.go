package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

func trackConvergenceMatrix(dir, runID string, round int, st *convergeRoundState) error {
	manuscript := wholeFileDigest(st.synthesis)
	if strings.TrimSpace(st.synthesis) == "" || manuscript == "" || strings.TrimSpace(st.reviewBase) == "" {
		return evidenceGapErr("baseline commit missing")
	}
	initial := st.issues == nil
	entries, err := collectIssueEntries(initial, st.drafts, st.critiques, st.synthesis, st.votes)
	if err != nil {
		return err
	}
	ballot := voteBallotSHA16(st.votes)
	if initial {
		m := &IssueMatrix{RunID: runID, WholeFileSHA: manuscript, SynthesisSHA: manuscript, BallotSHA16: ballot}
		if err := m.FreezeRound1(st.reviewBase, entries); err != nil {
			return err
		}
		st.issues = m
		return saveIssueMatrix(dir, runID, m)
	}
	if err := st.issues.ApplyRound(round+1, st.reviewBase, entries); err != nil {
		return err
	}
	st.issues.RunID = runID
	st.issues.WholeFileSHA = manuscript
	st.issues.SynthesisSHA = manuscript
	st.issues.BallotSHA16 = ballot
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
	raw, err := json.Marshal(matrixDiskFrom(m))
	if err != nil {
		return err
	}
	return writeAtomicFile(filepath.Join(folder, runID+".json"), append(raw, '\n'))
}
