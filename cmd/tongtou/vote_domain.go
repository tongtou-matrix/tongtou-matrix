package main

import (
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func withDeclaredVoteDigest(prompt, body string) string {
	if declaredVoteDigest.MatchString(body) {
		return body
	}
	m := declaredVoteDigest.FindStringSubmatch(prompt)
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
	m := declaredVoteDigest.FindStringSubmatch(raw)
	if len(m) < 2 || !strings.EqualFold(m[1], expected) {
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
		if len(m) >= 2 {
			rec.SHA25616 = strings.ToLower(m[1])
		}
		return rec
	}
	rec.SHA25616 = strings.ToLower(m[1])
	return rec
}

func voterIdentity(v seatVoteRecord) (string, error) {
	for _, raw := range []string{v.Provider, v.Label, v.Role} {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if id, err := seal.CanonicalIdentity(raw); err == nil {
			return id, nil
		}
	}
	return "", evidenceGapErr("unknown voter identity")
}

func countIndependentAccepts(votes []seatVoteRecord, writer string) (int, error) {
	writerID, err := seal.CanonicalIdentity(writer)
	if err != nil {
		return 0, err
	}
	seen := map[string]bool{}
	n := 0
	for _, v := range votes {
		if v.Verdict != "ACCEPT" || v.Blockers != 0 || v.SHA25616 == "" {
			continue
		}
		id, err := voterIdentity(v)
		if err != nil {
			return 0, err
		}
		if err := seal.RejectWriterVote(writerID, id); err != nil {
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		n++
	}
	return n, nil
}

func voteIdentitiesAllow(votes []seatVoteRecord) bool {
	if len(votes) < 2 {
		return false
	}
	n, err := countIndependentAccepts(votes, votes[0].Role)
	return err == nil && n >= len(votes)-1
}
