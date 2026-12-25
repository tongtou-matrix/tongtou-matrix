package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

func entriesFromCritiques(critiques []threadSeatTurn, synthesis string) []IssueEntry {
	var out []IssueEntry
	seen := map[string]bool{}
	add := func(text string) {
		for _, line := range strings.Split(text, "\n") {
			entry, ok := parseIssueLine(strings.TrimSpace(line))
			if !ok || seen[entry.ID] {
				continue
			}
			seen[entry.ID] = true
			out = append(out, entry)
		}
	}
	for _, critique := range critiques {
		add(critique.Output)
	}
	add(synthesis)
	return out
}

func parseIssueLine(line string) (IssueEntry, bool) {
	if !strings.HasPrefix(line, "ISSUE ") {
		return IssueEntry{}, false
	}
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return IssueEntry{}, false
	}
	entry := IssueEntry{ID: fields[1], Category: fields[2], Status: fields[3]}
	if entry.Category != issueQuestion && entry.Category != issueCodeReview {
		return IssueEntry{}, false
	}
	if entry.Status != issueOpen && entry.Status != issueClosed {
		return IssueEntry{}, false
	}
	if len(fields) >= 5 {
		entry.ReopenReason = fields[4]
	}
	if len(fields) >= 6 {
		entry.Evidence = strings.Join(fields[5:], " ")
	}
	return entry, true
}

func trackConvergenceMatrix(dir, runID string, round int, st *convergeRoundState) error {
	base := wholeFileDigest(st.synthesis)
	if strings.TrimSpace(st.synthesis) == "" || base == "" {
		return evidenceGapErr("baseline commit missing")
	}
	entries := entriesFromCritiques(st.critiques, st.synthesis)
	if st.issues == nil {
		m := &IssueMatrix{RunID: runID, WholeFileSHA: base, BallotSHA16: st.sha16}
		if err := m.FreezeRound1(base, entries); err != nil {
			return err
		}
		st.issues = m
		return saveIssueMatrix(dir, runID, m)
	}
	if err := st.issues.ApplyRound(round+1, base, entries); err != nil {
		return err
	}
	st.issues.RunID = runID
	st.issues.WholeFileSHA = base
	st.issues.BallotSHA16 = st.sha16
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
