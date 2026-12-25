package main

import (
	"encoding/json"
	"strings"
)

func voteBallotSHA16(votes []seatVoteRecord) string {
	type row struct {
		Role        string `json:"role"`
		Provider    string `json:"provider"`
		Verdict     string `json:"verdict"`
		Blockers    int    `json:"blockers"`
		SHA25616    string `json:"sha"`
		AuthorAdopt bool   `json:"author_adopt"`
		Note        string `json:"note"`
	}
	rows := make([]row, len(votes))
	for i, vote := range votes {
		rows[i] = row{vote.Role, vote.Provider, vote.Verdict, vote.Blockers, vote.SHA25616, vote.AuthorAdopt, vote.Note}
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return ""
	}
	return wholeFileSHA16(string(raw))
}

func parseIssueLine(line string) (IssueEntry, bool, error) {
	if !strings.HasPrefix(line, "ISSUE ") {
		return IssueEntry{}, false, nil
	}
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return IssueEntry{}, false, evidenceGapErr("issue line malformed")
	}
	entry := IssueEntry{ID: fields[1], Category: fields[2], Status: fields[3]}
	if entry.Category != issueQuestion && entry.Category != issueCodeReview {
		return IssueEntry{}, false, evidenceGapErr("issue line malformed")
	}
	if entry.Status != issueOpen && entry.Status != issueClosed {
		return IssueEntry{}, false, evidenceGapErr("issue line malformed")
	}
	rest := fields[4:]
	if len(rest) > 0 && strings.HasPrefix(rest[0], "reason=") {
		reason := strings.TrimPrefix(rest[0], "reason=")
		if reason == "" {
			return IssueEntry{}, false, evidenceGapErr("issue line malformed")
		}
		entry.ReopenReason = reason
		rest = rest[1:]
	}
	if len(rest) > 0 {
		entry.Evidence = strings.Join(rest, " ")
	}
	return entry, true, nil
}

func collectIssueEntries(initial bool, drafts, critiques []threadSeatTurn, synthesis string, votes []seatVoteRecord) ([]IssueEntry, error) {
	var texts []string
	if initial {
		for _, seat := range drafts {
			texts = append(texts, seat.Output)
		}
		for _, seat := range critiques {
			texts = append(texts, seat.Output)
		}
	} else {
		texts = append(texts, synthesis)
	}
	for _, vote := range votes {
		texts = append(texts, vote.Note)
	}
	var out []IssueEntry
	seen := map[string]struct{}{}
	for _, text := range texts {
		for _, line := range strings.Split(text, "\n") {
			entry, ok, err := parseIssueLine(strings.TrimSpace(line))
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			if _, dup := seen[entry.ID]; dup {
				return nil, evidenceGapErr("conflicting issue " + entry.ID)
			}
			seen[entry.ID] = struct{}{}
			out = append(out, entry)
		}
	}
	return out, nil
}

func dropEmptyBaselineProof(entries []IssueEntry) ([]IssueEntry, string) {
	proof := ""
	rest := make([]IssueEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.ReopenReason == reopenBaseline && strings.TrimSpace(entry.Evidence) != "" {
			if proof == "" {
				proof = entry.Evidence
			}
			continue
		}
		rest = append(rest, entry)
	}
	return rest, proof
}

func saveFrozenMatrix(dir, runID, whole, ballot, review string) error {
	m := &IssueMatrix{RunID: runID, WholeFileSHA: whole, SynthesisSHA: whole, BallotSHA16: ballot}
	if err := m.FreezeRound1(review, nil); err != nil {
		return err
	}
	return saveIssueMatrix(dir, runID, m)
}
