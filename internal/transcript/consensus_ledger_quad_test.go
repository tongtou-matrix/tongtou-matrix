package transcript

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func quadFixture(t *testing.T) (*ConsensusLedger, QuadRoster, string, []LedgerBallot) {
	t.Helper()
	l := NewConsensusLedger(false)
	l.RequireQuad()
	ledgerOK(t, l.RegisterPendingItem("lead", ledgerSpec("A")))
	roster := QuadRoster{Task: "run-A", Seats: [4]provenance.LineupSeat{
		{Role: "deputy_a", Route: "cli:grok", Provider: "xai"},
		{Role: "lead", Route: "cli:agy", Provider: "google"},
		{Role: "deputy_b", Route: "cli:codex", Provider: "openai"},
		{Role: "blade", Route: "cli:claude", Provider: "anthropic"},
	}}
	for _, st := range roster.Seats {
		ledgerOK(t, l.Report(st.Role, []ItemSpec{}))
	}
	whole := "decision\n" + l.QuadManifest("thread-A", roster)
	ticket := seal.NewConsensusTicket(roster.Task, "v1", []byte(whole))
	var votes []LedgerBallot
	for i, st := range roster.Seats {
		votes = append(votes, LedgerBallot{Seat: st.Role, Ticket: ticket, ReplySHA256: quadDigest(st), Adopt: i == 0})
	}
	return l, roster, whole, votes
}

func TestLedgerQuadBinding(t *testing.T) {
	l, roster, whole, votes := quadFixture(t)
	ticket := votes[0].Ticket
	reject := func(r QuadRoster, b []LedgerBallot) {
		t.Helper()
		ledgerReject(t, l, func() error { return l.ResolveQuad("thread-A", r, ticket, whole, b) })
	}
	reject(roster, votes[:3])
	for name, change := range map[string]func([]LedgerBallot){
		"author":    func(b []LedgerBallot) { b[0].Adopt = false },
		"reviewer":  func(b []LedgerBallot) { b[2].Adopt = true },
		"duplicate": func(b []LedgerBallot) { b[3] = b[1] },
		"reply":     func(b []LedgerBallot) { b[2].ReplySHA256 = "" },
		"version":   func(b []LedgerBallot) { b[1].Ticket.Version = "v2" },
		"eof":       func(b []LedgerBallot) { b[2].Ticket.EOFSHA256 = quadDigest("other") },
		"domain":    func(b []LedgerBallot) { b[3].Ticket.Domain = seal.DomainCaliberAPrefix },
		"length":    func(b []LedgerBallot) { b[3].Ticket.ByteLength++ },
	} {
		t.Run(name, func(t *testing.T) { b := slices.Clone(votes); change(b); reject(roster, b) })
	}
	swapped := roster
	swapped.Seats[3].Model = "claude"
	reject(swapped, votes)
	swapped = roster
	swapped.Epochs[2]++
	reject(swapped, votes)
	swapped.Seats[3].Route = "cli:codex"
	swapped.Seats[3].Provider = "openai"
	if l.checkQuad(swapped, votes) == nil {
		t.Fatal("same family accepted")
	}
	ledgerOK(t, l.RegisterPendingItem("deputy_b", ledgerSpec("B")))
	reject(roster, votes)
}

func TestLedgerQuadReplay(t *testing.T) {
	l, roster, whole, votes := quadFixture(t)
	ledgerOK(t, l.ResolveQuad("thread-A", roster, votes[0].Ticket, whole, votes))
	ledgerOK(t, l.Close())
	key := bytes.Repeat([]byte{1}, 32)
	l.Authenticate("thread-A", key)
	var restored ConsensusLedger
	ledgerOK(t, json.Unmarshal(ledgerBytes(t, l), &restored))
	if !restored.Verified("thread-A", key) || len(restored.Items[0].QuadProof) != 64 {
		t.Fatal("missing quad evidence")
	}
	downgraded := restored.Clone()
	downgraded.Quad = false
	if downgraded.Verified("thread-A", key) {
		t.Fatal("accepted format change")
	}
	ledgerOK(t, restored.RegisterPendingItem("blade", ledgerSpec("late")))
	if restored.Status != LateItem || restored.Reports["blade"] != Unreported {
		t.Fatal("late obligation lost")
	}
	body := ledgerBody(&restored)
	ticket, b := ledgerProof(body)
	ledgerReject(t, &restored, func() error { return restored.Resolve("thread-A", "deputy_a", ticket, body, b) })
}
