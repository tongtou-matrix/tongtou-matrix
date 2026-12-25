package main

import "github.com/tongtou-matrix/tongtou-matrix/internal/seal"

func (s *studioState) setSynthesis(threadID, runID, text string) error {
	clean := s.scrubText(text)
	sealed, _, err := sealCaliberASynthesis(runID, clean)
	if err != nil || sealed == "" {
		return evidenceGapErr("caliber seal failed")
	}
	sha16 := wholeFileSHA16(clean)
	if err := seal.VerifyDomainDigest(seal.DomainWholeFileVote, seal.DomainWholeFileVote, wholeFileDigest(clean), nil, []byte(clean), wholeFileDigest(clean)); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateTurnAndSaveLocked(threadID, runID, func(t *threadTurn) bool {
		t.Synthesis = clean
		t.SynthesisSHA16 = sha16
		t.Votes = nil
		t.Converged = false
		return true
	})
}
