package main

import "github.com/tongtou-matrix/tongtou-matrix/internal/seal"

func (s *studioState) setSynthesis(threadID, runID, text string) error {
	clean := s.scrubText(text)
	caliber, _, err := sealCaliberASynthesis(runID, clean)
	if err != nil || caliber == "" {
		return evidenceGapErr("caliber seal failed")
	}
	full := wholeFileDigest(clean)
	sha16 := wholeFileSHA16(clean)
	if err := seal.VerifyDomainDigest(seal.DomainWholeFileVote, seal.DomainWholeFileVote, full, nil, []byte(clean), full); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateTurnAndSaveLocked(threadID, runID, func(t *threadTurn) bool {
		t.Synthesis = clean
		t.CaliberASHA16 = caliber
		t.WholeFileSHA256 = full
		t.WholeFileSHA16 = sha16
		t.SynthesisSHA16 = sha16
		t.Votes = nil
		t.Converged = false
		return true
	})
}
