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

func gateVoteMaterial(stateDir, synthesis string) (string, bool) {
	if redact.HasCrashForbiddenP3Marker([]string{synthesis}) || redact.HasCoreP3Marker([]byte(synthesis)) {
		return "EVIDENCE_GAP: P3 secret material", false
	}
	if len(synthesis) > maxLosslessTransportBytes {
		return "EVIDENCE_GAP: synthesis exceeds transport cap", false
	}
	if len(synthesis) > maxLosslessPreviewBytes {
		_, spill, err := stageOversizeText(stateDir, synthesis, maxLosslessPreviewBytes)
		if err != nil {
			return "EVIDENCE_GAP: " + err.Error(), false
		}
		got, rerr := readSpilledBytes(stateDir, spill.RelPath, spill.OriginalSHA256)
		if rerr != nil || len(got) != len(synthesis) || digestHex(got) != spill.OriginalSHA256 {
			return "EVIDENCE_GAP: spill readback failed", false
		}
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
	tok := strings.ToLower(strings.TrimSpace(raw))
	tok = strings.TrimPrefix(tok, "sim:")
	switch tok {
	case "simulated", "offline":
		return true
	default:
		return false
	}
}

func voterIdentity(v seatVoteRecord) (string, error) {
	p := strings.TrimSpace(v.Provider)
	if p == "" || isVotePlaceholder(p) {
		return "", evidenceGapErr("unknown voter identity")
	}
	id, err := seal.CanonicalIdentity(p)
	if err != nil || validSeatRoleSet[id] {
		return "", evidenceGapErr("unknown voter identity")
	}
	return id, nil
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
	if len(set) == 0 {
		return 0, evidenceGapErr("unknown writer identity")
	}
	seen := map[string]bool{}
	n := 0
	for _, v := range votes {
		if v.Verdict != "ACCEPT" || v.Blockers != 0 || v.SHA25616 == "" || v.AuthorAdopt || isVotePlaceholder(v.Provider) {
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
	if strings.TrimSpace(v.Role) != "" {
		role, roleErr := seal.CanonicalIdentity(v.Role)
		if roleErr != nil {
			return false, evidenceGapErr("unknown voter identity")
		}
		if writers[role] {
			return true, nil
		}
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
	if len(votes) < 2 || len(writers) == 0 {
		return false
	}
	for _, v := range votes {
		if _, err := voterIdentity(v); err != nil {
			return false
		}
	}
	if !checkVotesHeterogeneity(votes) {
		return false
	}
	n, err := countIndependentAccepts(votes, writers)
	return err == nil && n >= len(votes)-1
}

func seatWriterRoute(st threadSeatTurn) string {
	if strings.EqualFold(strings.TrimSpace(st.Route), "cli:agy") &&
		effectiveSeatProvider(studioModel{Route: st.Route, Provider: st.Provider}, st.Model) == "anthropic" {
		return ""
	}
	return st.Route
}

func writerIdentitySet(turn threadTurn) []string {
	role, provider, route := "", "", ""
	if turn.Quorum != nil && strings.TrimSpace(turn.Quorum.ChairRole) != "" {
		role = turn.Quorum.ChairRole
		for _, group := range [][]threadSeatTurn{turn.ConvergeSeats, turn.Seats} {
			for _, st := range group {
				if st.Role == role {
					prov := effectiveSeatProvider(studioModel{Route: st.Route, Provider: st.Provider}, st.Model)
					return compactWriterIDs(role, prov, seatWriterRoute(st))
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
		st := seats[0]
		provider, route, role = effectiveSeatProvider(studioModel{Route: st.Route, Provider: st.Provider}, st.Model), seatWriterRoute(st), st.Role
		return compactWriterIDs(role, provider, route)
	}
	return nil
}

func compactWriterIDs(role, provider, route string) []string {
	out, err := compactWriterIDsChecked(role, provider, route)
	if err != nil {
		return nil
	}
	return out
}

func compactWriterIDsChecked(role, provider, route string) ([]string, error) {
	var out []string
	add := func(raw string) error {
		raw = strings.TrimSpace(raw)
		if isVotePlaceholder(raw) {
			return evidenceGapErr("placeholder writer identity")
		}
		if raw == "" {
			return nil
		}
		id, err := seal.CanonicalIdentity(raw)
		if err != nil {
			return err
		}
		for _, existing := range out {
			if existing == id {
				return nil
			}
		}
		out = append(out, id)
		return nil
	}
	for _, raw := range []string{role, provider, route} {
		if raw == route && strings.HasPrefix(strings.ToLower(strings.TrimSpace(route)), "custom:") {
			continue
		}
		if err := add(raw); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func staleWholeFileBallot(turn *threadTurn) bool {
	if turn == nil || strings.TrimSpace(turn.Synthesis) == "" {
		return false
	}
	whole := wholeFileSHA16(turn.Synthesis)
	full := wholeFileDigest(turn.Synthesis)
	if whole == "" || full == "" {
		return false
	}
	if turn.WholeFileSHA16 != "" && !strings.EqualFold(turn.WholeFileSHA16, whole) {
		return true
	}
	if turn.WholeFileSHA256 != "" && !strings.EqualFold(turn.WholeFileSHA256, full) {
		return true
	}
	caliber := strings.ToLower(strings.TrimSpace(turn.CaliberASHA16))
	for _, v := range turn.Votes {
		if !strings.EqualFold(v.Verdict, "ACCEPT") || strings.TrimSpace(v.SHA25616) == "" {
			continue
		}
		sha := strings.ToLower(v.SHA25616)
		if sha != whole {
			return true
		}
		if caliber != "" && sha == caliber && caliber != whole {
			return true
		}
	}
	return false
}
