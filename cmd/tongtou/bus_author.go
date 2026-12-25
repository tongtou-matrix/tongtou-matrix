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
