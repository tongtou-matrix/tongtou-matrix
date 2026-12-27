package main

import (
	"errors"
	"os"
	"path/filepath"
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
		return evidenceGapErr("unknown author identity")
	}
	seen := map[string]bool{}
	for _, voter := range voters {
		id, idErr := seal.CanonicalIdentity(strings.TrimSpace(voter))
		if idErr != nil {
			return evidenceGapErr("unknown voter identity")
		}
		if seen[id] {
			return errors.New("ERR_QUORUM_UNMET: repeated voter identity")
		}
		seen[id] = true
		if seal.RejectWriterVote(auth, id) != nil {
			return errors.New("ERR_QUORUM_UNMET: author vote is not an independent accept")
		}
	}
	return nil
}

// Only a ledger containing pure role votes, with no provider evidence at all,
// can operate without a roster. It can never prove cross-vendor approval.
func roleOnlyBallot(dir, session, author string, voters []string, recs []busRecord, taskID string) bool {
	for _, sub := range []string{"trio", "blade-receipts"} {
		if _, err := os.Lstat(filepath.Join(dir, sub, session+".json")); !os.IsNotExist(err) {
			return false
		}
	}
	for _, rec := range recs {
		if rec.TaskID == taskID && rec.Provider != "" {
			return false
		}
	}
	for _, seat := range append([]string{author}, voters...) {
		role, err := seal.CanonicalIdentity(seat)
		if err != nil || !validSeatRoleSet[role] {
			return false
		}
	}
	return true
}

func taskVotes(recs []busRecord, tid string) map[string]busRecord {
	latest := map[string]busRecord{}
	for _, r := range recs {
		if isVoteRecord(r) && r.TaskID == tid {
			seat := r.Envelope.FromSeat
			if prev, ok := latest[seat]; !ok || r.Seq >= prev.Seq {
				latest[seat] = r
			}
		}
	}
	return latest
}

// Reject hints and self-declared providers: only session evidence can bind a
// vendor to the author or an independent voter.
func verifiedBusVendor(stateDir, session, seat, claimed, taskID string) (string, error) {
	provider, conflict, verified := resolveVerifiedSeatProvider(stateDir, session, seat, claimed, taskID)
	if conflict {
		return "", errors.New("ERR_CROSS_VENDOR_REQUIRED: provider mismatch with session manifest")
	}
	id, err := seal.CanonicalIdentity(provider)
	if !verified || err != nil || validSeatRoleSet[id] {
		return "", evidenceGapErr("ERR_CROSS_VENDOR_UNVERIFIED: missing verified provider for " + seat)
	}
	return id, nil
}

func checkRequiredVoteIdentities(stateDir, session, author string, voters []string, recs []busRecord, taskID string, crossVendor bool) error {
	if err := rejectAuthorRequiredVoters(author, voters); err != nil {
		return err
	}
	if !crossVendor && roleOnlyBallot(stateDir, session, author, voters, recs, taskID) {
		return nil
	}
	return rejectAuthorVendorVotes(stateDir, session, author, voters, recs, taskID)
}

func rejectAuthorVendorVotes(stateDir, session, author string, voters []string, recs []busRecord, taskID string) error {
	latest := taskVotes(recs, taskID)
	writer, err := verifiedBusVendor(stateDir, session, author, latest[author].Provider, taskID)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, voter := range voters {
		id, err := verifiedBusVendor(stateDir, session, voter, latest[voter].Provider, taskID)
		if err != nil {
			return err
		}
		if seal.RejectWriterVote(writer, id) != nil {
			return errors.New("ERR_QUORUM_UNMET: author vendor is not an independent accept")
		}
		if seen[id] {
			return errors.New("ERR_QUORUM_UNMET: duplicate vendor is not an independent accept")
		}
		seen[id] = true
	}
	return nil
}

func conflictingProvider(explicit, verified string) bool {
	if explicit == "" || explicit == verified {
		return false
	}
	got, err := seal.CanonicalIdentity(explicit)
	want, werr := seal.CanonicalIdentity(verified)
	return err != nil || werr != nil || got != want
}
