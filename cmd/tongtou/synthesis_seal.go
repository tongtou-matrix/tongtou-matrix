package main

import (
	"strconv"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func (t threadTurn) synthesisTicket() seal.ConsensusTicket {
	if t.SynthesisRevision == 0 {
		return seal.ConsensusTicket{}
	}
	return seal.NewConsensusTicket(t.RunID, "v"+strconv.FormatUint(t.SynthesisRevision, 10), []byte(t.Synthesis))
}

func (s *studioState) setSynthesis(threadID, runID, text string) error {
	_, err := s.storeSynthesis(threadID, runID, text)
	return err
}

func (s *studioState) storeSynthesis(threadID, runID, text string) (seal.ConsensusTicket, error) {
	var ticket seal.ConsensusTicket
	if err := screenSynthesisBeforeTransform(text); err != nil {
		return ticket, err
	}
	original := []byte(text)
	clean := s.scrubText(text)
	classed, err := classifyDeliveryBytes(original, []byte(clean))
	if err != nil {
		return ticket, err
	}
	caliber, _, err := sealCaliberASynthesis(runID, clean)
	if err != nil || caliber == "" {
		return ticket, evidenceGapErr("caliber seal failed")
	}
	full := wholeFileDigest(clean)
	if err := seal.VerifyDomainDigest(seal.DomainWholeFileVote, seal.DomainWholeFileVote, full, nil, []byte(clean), full); err != nil {
		return ticket, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.updateTurnAndSaveLocked(threadID, runID, func(t *threadTurn) bool {
		t.SynthesisRevision++
		t.Synthesis = clean
		ticket = t.synthesisTicket()
		if ticket.Version == "" {
			return false
		}
		t.CaliberASHA16 = caliber
		t.WholeFileSHA256 = ticket.EOFSHA256
		t.WholeFileSHA16 = ticket.SHA25616
		t.SynthesisSHA16 = ticket.SHA25616
		t.SynthesisOriginalSHA256 = classed.OriginalSHA256
		t.SynthesisDerivativeSHA256 = ""
		if classed.IsSanitizedDerivative {
			t.SynthesisDerivativeSHA256 = classed.DerivativeSHA256
		}
		stampReviewGaps(&t.Gaps, "", "", clean, nil, nil)
		t.Truncated = t.Truncated || t.Gaps.blocksAccept()
		t.Votes = nil
		t.Converged = false
		return true
	})
	if err == nil && ticket.Version == "" {
		err = evidenceGapErr("synthesis revision missing")
	}
	return ticket, err
}
