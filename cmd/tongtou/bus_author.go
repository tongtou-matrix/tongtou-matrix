package main

import (
	"errors"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

// rejectAuthorRequiredVoters stops on an unknown author or voter and
// refuses a required voter who is the author of this draft.
func rejectAuthorRequiredVoters(author string, voters []string) error {
	if len(voters) == 0 {
		return nil
	}
	auth, err := seal.CanonicalIdentity(strings.TrimSpace(author))
	if err != nil {
		return evidenceGapErr("EVIDENCE_GAP: unknown author identity")
	}
	for _, voter := range voters {
		id, idErr := seal.CanonicalIdentity(strings.TrimSpace(voter))
		if idErr != nil {
			return evidenceGapErr("EVIDENCE_GAP: unknown voter identity")
		}
		if id == auth {
			return errors.New("ERR_QUORUM_UNMET: author vote is not an independent accept")
		}
	}
	return nil
}

// rejectAuthorVendorVotes refuses a required voter whose canonical provider
// matches the manifest-resolved author. Same-vendor accepts are not independent.
func rejectAuthorVendorVotes(stateDir, session, author string, voters []string, recs []busRecord, taskID string) error {
	authorProv := inferSeatProvider(stateDir, session, strings.TrimSpace(author), "")
	if strings.TrimSpace(authorProv) == "" {
		return nil
	}
	authID, err := seal.CanonicalIdentity(authorProv)
	if err != nil {
		return evidenceGapErr("EVIDENCE_GAP: unknown author identity")
	}
	latest := map[string]busRecord{}
	for _, rec := range recs {
		if isVoteRecord(rec) && rec.TaskID == taskID {
			if prev, ok := latest[rec.Envelope.FromSeat]; !ok || rec.Seq >= prev.Seq {
				latest[rec.Envelope.FromSeat] = rec
			}
		}
	}
	for _, voter := range voters {
		explicit := ""
		if rec, ok := latest[voter]; ok {
			explicit = rec.Provider
		}
		prov, _, _ := resolveVerifiedSeatProvider(stateDir, session, voter, explicit, taskID)
		if strings.TrimSpace(prov) == "" {
			continue
		}
		id, idErr := seal.CanonicalIdentity(prov)
		if idErr != nil {
			return evidenceGapErr("EVIDENCE_GAP: unknown voter identity")
		}
		if id == authID {
			return errors.New("ERR_QUORUM_UNMET: author vendor is not an independent accept")
		}
	}
	return nil
}
