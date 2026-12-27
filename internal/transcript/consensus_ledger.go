package transcript

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const (
	PendingConsensus = "pending_consensus"
	LateItem         = "invalidated_by_late_item"
	Closed           = "closed"
	Unreported       = "unreported"
	ReportedZero     = "reported_zero"
	ReportedOpen     = "reported_open"
)

var trio = []string{"lead", "deputy_a", "deputy_b"}

type ItemSpec struct {
	ItemID         string `json:"item_id"`
	TargetVersion  string `json:"target_version"`
	ResolutionPath string `json:"resolution_path"`
}

type ConsensusItem struct {
	ItemSpec
	SourceSeat string                `json:"source_seat"`
	Revision   uint64                `json:"revision"`
	Status     string                `json:"status"`
	Reported   bool                  `json:"reported,omitempty"`
	ClosedBy   *seal.ConsensusTicket `json:"closed_by,omitempty"`
	QuadProof  string                `json:"quad_proof_sha256,omitempty"`
}

type SeatReport struct {
	Seat      string `json:"seat"`
	Status    string `json:"status"`
	OpenCount int    `json:"open_count"`
}

// ConsensusLedger is published with its owning thread in one atomic rename.
// Mutate only a private clone, then authenticate that snapshot before saving.
type ConsensusLedger struct {
	Quad         bool              `json:"quad_v2,omitempty"`
	Revision     uint64            `json:"revision"`
	Status       string            `json:"status"`
	PriorVerdict bool              `json:"prior_verdict,omitempty"`
	Items        []ConsensusItem   `json:"items"`
	OpenCounts   map[string]int    `json:"open_counts"`
	Reports      map[string]string `json:"reports"`
	PreviousMAC  string            `json:"previous_mac,omitempty"`
	MAC          string            `json:"mac"`
}

func NewConsensusLedger(previousVerdict bool) *ConsensusLedger {
	l := &ConsensusLedger{Status: PendingConsensus, Reports: map[string]string{}, OpenCounts: map[string]int{}}
	for _, seat := range trio {
		l.Reports[seat] = Unreported
	}
	l.PriorVerdict = previousVerdict
	return l
}

func (l *ConsensusLedger) Clone() *ConsensusLedger {
	if l == nil {
		return nil
	}
	c := *l
	c.Items = slices.Clone(l.Items)
	for i, item := range c.Items {
		if item.ClosedBy != nil {
			t := *item.ClosedBy
			c.Items[i].ClosedBy = &t
		}
	}
	c.Reports = maps.Clone(l.Reports)
	c.OpenCounts = maps.Clone(l.OpenCounts)
	return &c
}

func validField(s string, max int) bool {
	return s != "" && len(s) <= max && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

func validSource(seat string) bool { return slices.Contains(trio, seat) || seat == "blade" }

func (l *ConsensusLedger) RegisterPendingItem(seat string, spec ItemSpec) error {
	return l.register(seat, spec, false)
}

func (l *ConsensusLedger) register(seat string, spec ItemSpec, reported bool) error {
	if !validSource(seat) || !validField(spec.ItemID, 160) || !validField(spec.TargetVersion, 128) || !validField(spec.ResolutionPath, 1024) {
		return errors.New("invalid pending item or seat")
	}
	for _, it := range l.Items {
		if it.ItemID != spec.ItemID {
			continue
		}
		if it.ItemSpec == spec && it.SourceSeat == seat && it.Reported == reported && it.Status == PendingConsensus {
			return nil
		}
		return errors.New("item_id already used")
	}
	if l.PriorVerdict || l.Status == Closed || l.Status == "ready" || (len(l.Items) > 0 && l.PendingCount() == 0) {
		l.PriorVerdict = false
		l.Status = LateItem
		for role, status := range l.Reports {
			if status == ReportedZero {
				l.Reports[role] = Unreported
			}
		}
	}
	if _, ok := l.Reports[seat]; !ok {
		l.Reports[seat] = Unreported
	}
	l.Revision++
	l.Items = append(l.Items, ConsensusItem{ItemSpec: spec, SourceSeat: seat, Revision: l.Revision, Status: PendingConsensus, Reported: reported})
	return nil
}

// A report must be explicit. Replacing an open list with [] cannot erase
// obligations. The seat must re-report zero after its items are co-signed.
func (l *ConsensusLedger) Report(seat string, items []ItemSpec) error {
	if !validSource(seat) || items == nil {
		return errors.New("seat and explicit items array required")
	}
	c := l.Clone()
	seen := map[string]bool{}
	for _, spec := range items {
		if seen[spec.ItemID] {
			return errors.New("duplicate reported item")
		}
		seen[spec.ItemID] = true
		if err := c.register(seat, spec, true); err != nil {
			return err
		}
	}
	for _, it := range c.Items {
		if it.SourceSeat == seat && it.Reported && it.Status != Closed && !seen[it.ItemID] {
			return errors.New("report omits unresolved item")
		}
	}
	status := ReportedZero
	if len(items) > 0 {
		status = ReportedOpen
	}
	if c.Reports[seat] != status || c.OpenCounts[seat] != len(items) {
		c.OpenCounts[seat] = len(items)
		c.Reports[seat] = status
		c.Revision++
	}
	c.refresh()
	*l = *c
	return nil
}

func (l *ConsensusLedger) Seats() []SeatReport {
	roles := trio
	if _, ok := l.Reports["blade"]; ok || l.Quad {
		roles = append(slices.Clone(trio), "blade")
	}
	out := make([]SeatReport, 0, len(roles))
	for _, role := range roles {
		s := SeatReport{Seat: role, Status: l.Reports[role]}
		if s.Status == "" {
			s.Status = Unreported
		}
		if s.Status == ReportedOpen {
			s.OpenCount = l.OpenCounts[role]
		}
		out = append(out, s)
	}
	return out
}

func (l *ConsensusLedger) PendingCount() int {
	n := 0
	for _, it := range l.Items {
		if it.Status != Closed || it.ClosedBy == nil {
			n++
		}
	}
	return n
}

func (l *ConsensusLedger) BlockingReason() string {
	var reasons []string
	if n := l.PendingCount(); n > 0 {
		reasons = append(reasons, fmt.Sprintf("%d pending_consensus", n))
	}
	for _, s := range l.Seats() {
		if s.Status != ReportedZero {
			reasons = append(reasons, s.Seat+" "+s.Status)
		}
	}
	return strings.Join(reasons, ", ")
}

func (l *ConsensusLedger) refresh() {
	if l.BlockingReason() == "" && l.Status != Closed {
		l.Status = "ready"
	}
}

func (l *ConsensusLedger) Close() error {
	if reason := l.BlockingReason(); reason != "" {
		return errors.New(reason)
	}
	if l.Status != Closed {
		l.Status = Closed
		l.Revision++
	}
	return nil
}

// Manifest is part of the voted EOF bytes. Each line identifies the business
// target and resolution independently of the synthesis version in the ticket.
func (l *ConsensusLedger) Manifest(threadID string) string {
	return l.manifest(threadID, "")
}

func (l *ConsensusLedger) manifest(threadID, roster string) string {
	var lines []string
	for _, it := range l.Items {
		if it.Status == Closed {
			continue
		}
		raw, _ := json.Marshal(struct {
			Thread   string        `json:"thread_id"`
			Revision uint64        `json:"ledger_revision"`
			Item     ConsensusItem `json:"item"`
			Roster   string        `json:"quad_v2_sha256,omitempty"`
		}{threadID, l.Revision, it, roster})
		lines = append(lines, "LEDGER-CLOSE "+string(raw))
	}
	return strings.Join(lines, "\n")
}

// Ballots are supplied only by the server's verified sign-off pipeline.
// The chair must have returned an explicit author adoption just like S2.08.
type LedgerBallot struct {
	Seat        string
	Adopt       bool
	Ticket      seal.ConsensusTicket
	ReplySHA256 string
}

func (l *ConsensusLedger) Resolve(threadID, chair string, expected seal.ConsensusTicket, whole string, ballots []LedgerBallot) error {
	if l.Quad {
		return errors.New("quad confirmation required")
	}
	return l.resolve(chair, expected, whole, ballots, trio, l.Manifest(threadID), "")
}

func (l *ConsensusLedger) resolve(chair string, expected seal.ConsensusTicket, whole string, ballots []LedgerBallot, roles []string, manifest, proof string) error {
	if len(ballots) != len(roles) || !slices.Contains(roles, chair) || expected != seal.NewConsensusTicket(expected.TaskID, expected.Version, []byte(whole)) {
		return errors.New("invalid roster or whole-file binding")
	}
	seen := map[string]bool{}
	for _, b := range ballots {
		if !slices.Contains(roles, b.Seat) || seen[b.Seat] || b.Adopt != (b.Seat == chair) || seal.VerifyConsensusTicket(b.Ticket, expected) != nil {
			return errors.New("missing or mismatched personal confirmation")
		}
		seen[b.Seat] = true
	}
	if manifest == "" || !strings.HasSuffix(strings.TrimSpace(whole), "\n"+manifest) ||
		strings.Count("\n"+whole, "\nLEDGER-CLOSE ") != l.PendingCount() {
		return errors.New("stale or incomplete pending item coverage")
	}
	for i := range l.Items {
		if l.Items[i].Status != Closed {
			l.Items[i].Status = Closed
			l.Items[i].ClosedBy = &expected
			l.Items[i].QuadProof = proof
		}
	}
	l.Revision++
	l.refresh()
	return nil
}

func (l ConsensusLedger) digest(threadID string, key []byte) string {
	l.MAC = ""
	raw, _ := json.Marshal(l)
	mac := hmac.New(sha256.New, key)
	domain := "tongtou.consensus.v1"
	if l.Quad {
		domain = "tongtou.consensus.quad.v2"
	}
	fmt.Fprintf(mac, "%s\x00%d:%s\x00", domain, len(threadID), threadID)
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

func (l *ConsensusLedger) Authenticate(threadID string, key []byte) {
	l.PreviousMAC = l.MAC
	l.MAC = l.digest(threadID, key)
}

func (l *ConsensusLedger) Verified(threadID string, key []byte) bool {
	return len(key) == 32 && l.Revision > 0 && l.Reports != nil && l.OpenCounts != nil && hmac.Equal([]byte(l.MAC), []byte(l.digest(threadID, key)))
}
