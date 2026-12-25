package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

// rejectAuthorRequiredVoters drops a required voter who is the author.
// Unknown seat names stay in the quorum. An unknown author stops the seal.
func rejectAuthorRequiredVoters(author string, voters []string) error {
	if len(voters) == 0 {
		return nil
	}
	auth, err := seal.CanonicalIdentity(strings.TrimSpace(author))
	if err != nil {
		return fmt.Errorf("ERR_QUORUM_UNMET: %w", err)
	}
	for _, voter := range voters {
		id, idErr := seal.CanonicalIdentity(strings.TrimSpace(voter))
		if idErr != nil {
			continue
		}
		if id == auth {
			return errors.New("ERR_QUORUM_UNMET: author vote is not an independent accept")
		}
	}
	return nil
}
