package transcript

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

// A quad ledger never shrinks when a later turn has fewer participants.
// Existing v1 snapshots retain their original bytes until the next mutation.
func (l *ConsensusLedger) RequireQuad() {
	if l.Quad {
		return
	}
	l.Quad = true
	if l.Reports["blade"] == "" {
		l.Reports["blade"] = Unreported
		if l.Status == "ready" || l.Status == Closed {
			l.Status = PendingConsensus
		}
	}
	l.Revision++
}

// The elected author is first, then the other three frozen draft participants.
// Each LEDGER-CLOSE line commits to this roster before sign-off.
type QuadRoster struct {
	Task   string                   `json:"task"`
	Seats  [4]provenance.LineupSeat `json:"seats"`
	Epochs [4]uint64                `json:"epochs"`
}

func quadDigest(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (l *ConsensusLedger) QuadManifest(threadID string, roster QuadRoster) string {
	return l.manifest(threadID, quadDigest(struct {
		Roster  QuadRoster
		Catalog string
	}{roster, provenance.VendorCatalogVersion}))
}

func (l *ConsensusLedger) checkQuad(roster QuadRoster, ballots []LedgerBallot) error {
	if len(ballots) != 4 {
		return errors.New("four confirmations required")
	}
	rep := provenance.EvaluateLineupHeterogeneity(roster.Seats[:])
	if !rep.Allowed {
		return errors.New("independent families required")
	}
	replies := map[string]bool{}
	for i, seat := range roster.Seats {
		if rep.Resolutions[i].Status != provenance.VendorStatusResolved || seat.Provider == "" || seat.Route == "" || seat.Role != ballots[i].Seat {
			return errors.New("invalid frozen participant")
		}
		switch l.Reports[seat.Role] {
		case ReportedOpen, ReportedZero:
		default:
			return errors.New("missing explicit seat report")
		}
		reply := ballots[i].ReplySHA256
		raw, err := hex.DecodeString(reply)
		if err != nil || len(raw) != sha256.Size || hex.EncodeToString(raw) != reply || replies[reply] {
			return errors.New("invalid personal reply")
		}
		replies[reply] = true
	}
	return nil
}

// ResolveQuad accepts only server-verified ballots, in frozen draft order.
// Persist a commitment to the actual replies alongside each EOF ticket.
func (l *ConsensusLedger) ResolveQuad(threadID string, roster QuadRoster, expected seal.ConsensusTicket, whole string, ballots []LedgerBallot) error {
	if expected.TaskID != roster.Task {
		return errors.New("different task")
	}
	if err := l.checkQuad(roster, ballots); err != nil {
		return err
	}
	proof := quadDigest(struct {
		Roster   QuadRoster
		Revision uint64
		Ballots  []LedgerBallot
	}{roster, l.Revision, ballots})
	roles := append([]string{}, trio...)
	roles = append(roles, "blade")
	if err := l.resolve(roster.Seats[0].Role, expected, whole, ballots, roles, l.QuadManifest(threadID, roster), proof); err != nil {
		return err
	}
	l.Quad = true
	return nil
}
