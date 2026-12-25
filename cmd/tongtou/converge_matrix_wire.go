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
	if st.issues == nil {
		baseTexts := make([]string, 0, len(st.drafts)+len(st.critiques))
		for _, seat := range st.drafts {
			baseTexts = append(baseTexts, seat.Output)
		}
		for _, seat := range st.critiques {
			baseTexts = append(baseTexts, seat.Output)
		}
		base, err := parseIssueTexts(baseTexts)
		if err != nil {
			return err
		}
		m := &IssueMatrix{RunID: runID, WholeFileSHA: manuscript, SynthesisSHA: manuscript, BallotSHA16: ballot}
		if err := m.FreezeRound1(st.reviewBase, base); err != nil {
			return err
		}
		st.issues = m
		overlay, err := roundIssueOverlay(0, st)
		if err != nil {
			return err
		}
		if len(overlay) > 0 {
			if err := st.issues.ApplyRound(2, st.reviewBase, overlay); err != nil {
				return err
			}
		}
		return saveIssueMatrix(dir, runID, m)
	}
	overlay, err := roundIssueOverlay(round, st)
	if err != nil {
		return err
	}
	entries := append(closeAcceptedSynthetics(st.issues, st.votes), overlay...)
	if err := st.issues.ApplyRound(st.issues.LastRound+1, st.reviewBase, entries); err != nil {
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
