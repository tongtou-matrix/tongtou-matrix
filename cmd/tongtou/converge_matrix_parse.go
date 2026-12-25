package main

import (
	"encoding/json"
	"fmt"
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
	if line == "ISSUE" || strings.HasPrefix(line, "ISSUE\t") {
		return IssueEntry{}, false, evidenceGapErr("issue line malformed")
	}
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

func parseIssueTexts(texts []string) ([]IssueEntry, error) {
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

func noteHasStructuredIssue(note string) bool {
	for _, line := range strings.Split(note, "\n") {
		_, ok, err := parseIssueLine(strings.TrimSpace(line))
		if err != nil || ok {
			return true
		}
	}
	return false
}

func syntheticVoteLine(round int, vote seatVoteRecord) (string, bool) {
	if strings.EqualFold(vote.Verdict, "ACCEPT") && vote.Blockers == 0 {
		return "", false
	}
	if noteHasStructuredIssue(vote.Note) {
		return "", false
	}
	note := strings.TrimSpace(vote.Note)
	if note == "" {
		note = "contested"
	}
	note = strings.Join(strings.Fields(note), " ")
	return fmt.Sprintf("ISSUE VOTE-%s-R%d code_review open reason=%s %s", vote.Role, round, reopenNewRegression, note), true
}

func voteIssueTexts(round int, votes []seatVoteRecord) []string {
	out := make([]string, 0, len(votes))
	for _, vote := range votes {
		out = append(out, vote.Note)
		if line, ok := syntheticVoteLine(round, vote); ok {
			out = append(out, line)
		}
	}
	return out
}

func mergeVoteOverSynthesis(synthesis, votes []IssueEntry) []IssueEntry {
	order := make([]string, 0, len(synthesis)+len(votes))
	byID := map[string]IssueEntry{}
	for _, entry := range synthesis {
		if _, ok := byID[entry.ID]; !ok {
			order = append(order, entry.ID)
		}
		byID[entry.ID] = entry
	}
	for _, entry := range votes {
		if _, ok := byID[entry.ID]; !ok {
			order = append(order, entry.ID)
		}
		byID[entry.ID] = entry
	}
	out := make([]IssueEntry, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func closeAcceptedSynthetics(m *IssueMatrix, votes []seatVoteRecord) []IssueEntry {
	if m == nil || m.current == nil {
		return nil
	}
	accepted := map[string]bool{}
	for _, vote := range votes {
		if strings.EqualFold(vote.Verdict, "ACCEPT") && vote.Blockers == 0 {
			accepted[vote.Role] = true
		}
	}
	var out []IssueEntry
	for id, entry := range m.current {
		if entry.Status != issueOpen || !strings.HasPrefix(id, "VOTE-") {
			continue
		}
		rest := strings.TrimPrefix(id, "VOTE-")
		role := rest
		if i := strings.LastIndex(rest, "-R"); i > 0 {
			role = rest[:i]
		}
		if accepted[role] {
			out = append(out, IssueEntry{ID: id, Category: entry.Category, Status: issueClosed, Evidence: "accepted"})
		}
	}
	return out
}

func roundIssueOverlay(round int, st *convergeRoundState) ([]IssueEntry, error) {
	synthesisEntries, err := parseIssueTexts([]string{st.synthesis})
	if err != nil {
		return nil, err
	}
	voteEntries, err := parseIssueTexts(voteIssueTexts(round, st.votes))
	if err != nil {
		return nil, err
	}
	return mergeVoteOverSynthesis(synthesisEntries, voteEntries), nil
}

func saveFrozenMatrix(dir, runID, whole, ballot, review string) error {
	m := &IssueMatrix{RunID: runID, WholeFileSHA: whole, SynthesisSHA: whole, BallotSHA16: ballot}
	if err := m.FreezeRound1(review, nil); err != nil {
		return err
	}
	return saveIssueMatrix(dir, runID, m)
}
