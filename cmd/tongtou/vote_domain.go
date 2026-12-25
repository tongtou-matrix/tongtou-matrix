package main

import (
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func withDeclaredVoteDigest(prompt, body string) string {
	if len(anchoredVoteDigest.FindStringSubmatch(body)) >= 2 {
		return body
	}
	m := anchoredVoteDigest.FindStringSubmatch(prompt)
	if len(m) < 2 || len(m[1]) != 16 {
		return body
	}
	return body + "\nsha256_16: " + strings.ToLower(m[1])
}

func wholeFileDigest(text string) string { return digestHex([]byte(text)) }

func wholeFileSHA16(text string) string {
	full := wholeFileDigest(text)
	if len(full) < 16 {
		return ""
	}
	return full[:16]
}

func previewOnlyMaterial(parts ...string) bool {
	for _, part := range parts {
		if strings.Contains(part, "[TRUNCATED") || strings.Contains(part, "[diff truncated") {
			return true
		}
	}
	return false
}

func gateVoteMaterial(stateDir, synthesis string) (string, bool) {
	if redact.HasCrashForbiddenP3Marker([]string{synthesis}) || redact.HasCoreP3Marker([]byte(synthesis)) {
		return "EVIDENCE_GAP: P3 secret material", false
	}
	if len(synthesis) > maxLosslessTransportBytes {
		return "EVIDENCE_GAP: synthesis exceeds transport cap", false
	}
	if previewOnlyMaterial(synthesis) || len(synthesis) > maxLosslessPreviewBytes {
		if len(synthesis) > maxLosslessPreviewBytes {
			_, spill, err := stageOversizeText(stateDir, synthesis, maxLosslessPreviewBytes)
			if err != nil {
				return "EVIDENCE_GAP: " + err.Error(), false
			}
			if _, err := readSpilledBytes(stateDir, spill.RelPath, spill.OriginalSHA256); err != nil {
				return "EVIDENCE_GAP: spill readback failed", false
			}
			return "EVIDENCE_GAP: full synthesis spilled " + spill.OriginalSHA256, false
		}
		return "EVIDENCE_GAP: truncated preview cannot ACCEPT", false
	}
	full := wholeFileDigest(synthesis)
	if err := seal.VerifyDomainDigest(seal.DomainWholeFileVote, seal.DomainWholeFileVote, full, nil, []byte(synthesis), full); err != nil {
		return "EVIDENCE_GAP: vote digest rejected", false
	}
	return "", true
}

func bindDeclaredVote(rec seatVoteRecord, raw, expected string) seatVoteRecord {
	lines := anchoredVoteDigest.FindAllStringSubmatch(raw, -1)
	hex := ""
	if len(lines) == 1 {
		hex = lines[0][1]
	}
	if len(lines) != 1 || !strings.EqualFold(hex, expected) {
		rec.Verdict = "CONTEST"
		if rec.Blockers < 1 {
			rec.Blockers = 1
		}
		rec.SHA25616 = ""
		gap := "EVIDENCE_GAP: reply omitted or mismatched the whole-file digest"
		if note := strings.TrimSpace(rec.Note); note == "" {
			rec.Note = gap
		} else if !strings.Contains(note, gap) {
			rec.Note = gap + "; " + note
		}
		if len(lines) == 1 {
			rec.SHA25616 = strings.ToLower(hex)
		}
		return rec
	}
	rec.SHA25616 = strings.ToLower(hex)
	return rec
}

func isVotePlaceholder(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "simulated", "offline":
		return true
	default:
		return false
	}
}

func voterIdentity(v seatVoteRecord) (string, error) {
	if p := strings.TrimSpace(v.Provider); p != "" && !isVotePlaceholder(p) {
		id, err := seal.CanonicalIdentity(p)
		if err != nil {
			return "", evidenceGapErr("unknown voter identity")
		}
		return id, nil
	}
	for _, raw := range []string{v.Label, v.Role} {
		if strings.TrimSpace(raw) == "" || isVotePlaceholder(raw) {
			continue
		}
		if id, err := seal.CanonicalIdentity(raw); err == nil {
			return id, nil
		}
	}
	return "", evidenceGapErr("unknown voter identity")
}

func canonicalWriterSet(writers []string) (map[string]bool, error) {
	set := map[string]bool{}
	for _, raw := range writers {
		raw = strings.TrimSpace(raw)
		if raw == "" || isVotePlaceholder(raw) {
			continue
		}
		id, err := seal.CanonicalIdentity(raw)
		if err != nil {
			return nil, err
		}
		set[id] = true
	}
	return set, nil
}

func countIndependentAccepts(votes []seatVoteRecord, writers []string) (int, error) {
	set, err := canonicalWriterSet(writers)
	if err != nil {
		return 0, err
	}
	if len(set) == 0 && len(votes) > 0 {
		if id, idErr := seal.CanonicalIdentity(votes[0].Role); idErr == nil {
			set[id] = true
		}
	}
	seen := map[string]bool{}
	n := 0
	for _, v := range votes {
		if v.Verdict != "ACCEPT" || v.Blockers != 0 || v.SHA25616 == "" {
			continue
		}
		excluded, err := voteMatchesWriter(v, set)
		if err != nil {
			return 0, err
		}
		if excluded {
			continue
		}
		id, err := voterIdentity(v)
		if err != nil {
			return 0, err
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		n++
	}
	return n, nil
}

func voteMatchesWriter(v seatVoteRecord, writers map[string]bool) (bool, error) {
	id, err := voterIdentity(v)
	if err != nil {
		return false, err
	}
	if writers[id] {
		return true, nil
	}
	if role, roleErr := seal.CanonicalIdentity(v.Role); roleErr == nil && writers[role] {
		return true, nil
	}
	for _, raw := range []string{v.Provider} {
		raw = strings.TrimSpace(raw)
		if raw == "" || isVotePlaceholder(raw) {
			continue
		}
		canon, cerr := seal.CanonicalIdentity(raw)
		if cerr != nil {
			return false, evidenceGapErr("unknown voter identity")
		}
		if writers[canon] {
			return true, nil
		}
	}
	return false, nil
}

func voteIdentitiesAllow(votes []seatVoteRecord, writers []string) bool {
	if len(votes) < 2 {
		return false
	}
	if len(writers) == 0 {
		writers = []string{votes[0].Role, votes[0].Provider}
	}
	n, err := countIndependentAccepts(votes, writers)
	return err == nil && n >= len(votes)-1
}

func writerIdentitySet(turn threadTurn) []string {
	role, provider, route := "", "", ""
	if turn.Quorum != nil && strings.TrimSpace(turn.Quorum.ChairRole) != "" {
		role = turn.Quorum.ChairRole
		for _, group := range [][]threadSeatTurn{turn.ConvergeSeats, turn.Seats} {
			for _, st := range group {
				if st.Role == role {
					return compactWriterIDs(role, st.Provider, st.Route)
				}
			}
		}
		return compactWriterIDs(role, "", "")
	}
	seats := turn.ConvergeSeats
	if len(seats) == 0 {
		seats = turn.Seats
	}
	if len(seats) > 0 {
		provider, route, role = seats[0].Provider, seats[0].Route, seats[0].Role
		return compactWriterIDs(role, provider, route)
	}
	if len(turn.Votes) > 0 {
		return compactWriterIDs(turn.Votes[0].Role, turn.Votes[0].Provider, "")
	}
	return nil
}

func compactWriterIDs(role, provider, route string) []string {
	var out []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || isVotePlaceholder(raw) {
			return
		}
		id, err := seal.CanonicalIdentity(raw)
		if err != nil {
			return
		}
		for _, existing := range out {
			if existing == id {
				return
			}
		}
		out = append(out, id)
	}
	add(role)
	add(provider)
	add(route)
	return out
}

func staleWholeFileBallot(turn *threadTurn) bool {
	if turn == nil {
		return false
	}
	current := turn.WholeFileSHA16
	if current == "" {
		current = turn.SynthesisSHA16
	}
	if current == "" {
		return false
	}
	for _, v := range turn.Votes {
		if strings.EqualFold(v.Verdict, "ACCEPT") && v.SHA25616 != "" && !strings.EqualFold(v.SHA25616, current) {
			return true
		}
	}
	return false
}
