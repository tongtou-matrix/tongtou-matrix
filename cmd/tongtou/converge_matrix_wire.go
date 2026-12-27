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
	ballot := voteBallotSHA16(st.votes)
	overlay, err := roundIssueOverlay(round, st)
	if err != nil {
		return err
	}
	if st.issues == nil {
		base, changes, err := initialIssues(st, overlay)
		if err != nil {
			return err
		}
		m := &IssueMatrix{RunID: runID, WholeFileSHA: manuscript, SynthesisSHA: manuscript, BallotSHA16: ballot}
		if err := m.FreezeRound1(st.reviewBase, base); err != nil {
			return err
		}
		if len(changes) > 0 {
			if err := m.ApplyRound(2, st.reviewBase, changes); err != nil {
				return err
			}
		}
		if err := saveIssueMatrix(dir, runID, m); err != nil {
			return err
		}
		st.issues = m
		return nil
	}
	if err := st.issues.ApplyRound(st.issues.LastRound+1, st.reviewBase, overlay); err != nil {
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
