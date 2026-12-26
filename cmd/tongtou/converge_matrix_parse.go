package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func voteBallotSHA16(votes []seatVoteRecord) string {
	type row struct {
		Ticket      seal.ConsensusTicket `json:"ticket,omitzero"`
		Role        string               `json:"role"`
		Provider    string               `json:"provider"`
		Verdict     string               `json:"verdict"`
		Blockers    int                  `json:"blockers"`
		SHA25616    string               `json:"sha"`
		AuthorAdopt bool                 `json:"author_adopt"`
		Note        string               `json:"note"`
	}
	rows := make([]row, len(votes))
	for i, vote := range votes {
		rows[i] = row{vote.Ticket, vote.Role, vote.Provider, vote.Verdict, vote.Blockers, vote.SHA25616, vote.AuthorAdopt, vote.Note}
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

// A baseline proof has no issue identity. Never consume a named finding here.
func splitBaselineProof(entries []IssueEntry) ([]IssueEntry, string) {
	var proof string
	var rest []IssueEntry
	for _, e := range entries {
		if e.ID == "" && e.Category == "" && e.Status == "" && e.ReopenReason == reopenBaseline && proof == "" && strings.TrimSpace(e.Evidence) != "" {
			proof = e.Evidence
			continue
		}
		rest = append(rest, e)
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

// A vote objection remains open until its own evidence is supplied.
// The generated ID is only a reference, never authorization to close.
func roundIssueOverlay(round int, st *convergeRoundState) ([]IssueEntry, error) {
	out, err := parseIssueTexts([]string{st.synthesis})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]IssueEntry)
	for _, e := range out {
		seen[e.ID] = e
	}
	for _, v := range st.votes {
		entries, err := parseIssueTexts([]string{v.Note})
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(v.Verdict, "ACCEPT") || v.Blockers != 0 {
			if len(entries) == 0 {
				note := strings.TrimSpace(v.Note)
				if note == "" {
					note = "missing sign-off from " + v.Role
				}
				entries = []IssueEntry{{ID: fmt.Sprintf("VOTE-%s-R%d", v.Role, round), Category: issueCodeReview, Status: issueOpen, Evidence: note, VoteRole: v.Role}}
			} else if entries[0].Status != issueOpen {
				return nil, evidenceGapErr("conflicting contested vote for " + entries[0].ID)
			}
		}
		for _, e := range entries {
			if prev, ok := seen[e.ID]; ok {
				if prev != e {
					return nil, evidenceGapErr("conflicting issue " + e.ID + " in synthesis or vote from " + v.Role)
				}
				continue
			}
			seen[e.ID] = e
			out = append(out, e)
		}
	}
	return out, nil
}

// First ballot discoveries belong to the initial set. Only changes to
// already identified items are applied as a subsequent transition.
func initialIssues(st *convergeRoundState, overlay []IssueEntry) ([]IssueEntry, []IssueEntry, error) {
	var texts []string
	for _, group := range [][]threadSeatTurn{st.drafts, st.critiques} {
		for _, seat := range group {
			texts = append(texts, seat.Output)
		}
	}
	base, err := parseIssueTexts(texts)
	if err != nil {
		return nil, nil, err
	}
	known := make(map[string]bool)
	for _, e := range base {
		known[e.ID] = true
	}
	var changes []IssueEntry
	for _, e := range overlay {
		if known[e.ID] {
			changes = append(changes, e)
		} else {
			base = append(base, e)
		}
	}
	return base, changes, nil
}
func saveFrozenMatrix(dir, runID, whole, ballot, review string) error {
	m := &IssueMatrix{RunID: runID, WholeFileSHA: whole, SynthesisSHA: whole, BallotSHA16: ballot}
	if err := m.FreezeRound1(review, nil); err != nil {
		return err
	}
	return saveIssueMatrix(dir, runID, m)
}
