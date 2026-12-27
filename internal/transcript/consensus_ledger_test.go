package transcript

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func ledgerSpec(id string) ItemSpec {
	return ItemSpec{ItemID: id, TargetVersion: "release-7", ResolutionPath: "verify " + id + " with the chair"}
}

func ledgerOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ledgerBytes(t *testing.T, l *ConsensusLedger) []byte {
	t.Helper()
	raw, err := json.Marshal(l)
	ledgerOK(t, err)
	return raw
}

func ledgerReject(t *testing.T, l *ConsensusLedger, attempt func() error) {
	t.Helper()
	before := ledgerBytes(t, l)
	for range 2 {
		if attempt() == nil {
			t.Fatal("unexpected success")
		}
		if !bytes.Equal(before, ledgerBytes(t, l)) {
			t.Fatal("rejected attempt mutated the ledger")
		}
	}
}

func ledgerProof(whole string) (seal.ConsensusTicket, []LedgerBallot) {
	ticket := seal.NewConsensusTicket("run-A", "v8", []byte(whole))
	return ticket, []LedgerBallot{
		{Seat: "lead", Ticket: ticket},
		{Seat: "deputy_a", Ticket: ticket, Adopt: true},
		{Seat: "deputy_b", Ticket: ticket},
	}
}

func ledgerBody(l *ConsensusLedger) string {
	return "已审核全部子项\n" + l.Manifest("thread-A") + "\n"
}

func ledgerSign(t *testing.T, l *ConsensusLedger) seal.ConsensusTicket {
	t.Helper()
	whole := ledgerBody(l)
	ticket, ballots := ledgerProof(whole)
	ledgerOK(t, l.Resolve("thread-A", "deputy_a", ticket, whole, ballots))
	return ticket
}

func TestLedgerPersonalTickets(t *testing.T) {
	l := NewConsensusLedger(false)
	ledgerOK(t, l.RegisterPendingItem("lead", ledgerSpec("A")))
	whole := ledgerBody(l)
	for name, mutate := range map[string]func([]LedgerBallot){
		"empty chair":     func(b []LedgerBallot) { b[1].Ticket = seal.ConsensusTicket{} },
		"absent adoption": func(b []LedgerBallot) { b[1].Adopt = false },
		"extra author":    func(b []LedgerBallot) { b[0].Adopt = true },
		"duplicate":       func(b []LedgerBallot) { b[2].Seat = b[0].Seat },
		"unknown seat":    func(b []LedgerBallot) { b[2].Seat = "other" },
		"caliber A":       func(b []LedgerBallot) { b[0].Ticket.Domain = seal.DomainCaliberAPrefix },
		"D09":             func(b []LedgerBallot) { b[1].Ticket.Domain = seal.DomainD09PostCommit },
		"wrong task":      func(b []LedgerBallot) { b[0].Ticket.TaskID = "run-B" },
		"old version":     func(b []LedgerBallot) { b[1].Ticket.Version = "v7" },
		"byte length":     func(b []LedgerBallot) { b[1].Ticket.ByteLength-- },
		"same prefix":     func(b []LedgerBallot) { b[2].Ticket.EOFSHA256 = b[2].Ticket.SHA25616 + strings.Repeat("a", 48) },
		"prefix":          func(b []LedgerBallot) { b[2].Ticket.SHA25616 = "" },
		"blocker":         func(b []LedgerBallot) { b[0].Ticket.Blockers = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			ticket, b := ledgerProof(whole)
			mutate(b)
			ledgerReject(t, l, func() error { return l.Resolve("thread-A", "deputy_a", ticket, whole, b) })
		})
	}
	ticket, b := ledgerProof(whole)
	ledgerReject(t, l, func() error { return l.Resolve("thread-A", "deputy_a", ticket, whole, b[:2]) })
	ledgerReject(t, l, func() error { return l.Resolve("thread-A", "deputy_a", ticket, whole+"\n", b) })
	ledgerReject(t, l, func() error { return l.Resolve("thread-B", "deputy_a", ticket, whole, b) })
	ledgerSign(t, l)
	ledgerReject(t, l, func() error { return l.Resolve("thread-A", "deputy_a", ticket, whole, b) })
}

func TestLedgerCoverageRequiresExactRevisionAndEveryItem(t *testing.T) {
	l := NewConsensusLedger(false)
	ledgerOK(t, l.RegisterPendingItem("lead", ledgerSpec("A")))
	old := ledgerBody(l)
	ledgerOK(t, l.RegisterPendingItem("deputy_a", ledgerSpec("B")))
	both := ledgerBody(l)
	ledgerOK(t, l.Report("lead", []ItemSpec{}))
	fresh := ledgerBody(l)
	lines := strings.Split(strings.TrimSpace(fresh), "\n")
	for _, whole := range []string{
		old, both, strings.Join(lines[:2], "\n"),
		strings.Replace(fresh, "release-7", "release-6", 1),
		strings.Replace(fresh, "verify B", "skip B", 1),
		lines[1] + "\n" + fresh,
	} {
		ticket, b := ledgerProof(whole)
		ledgerReject(t, l, func() error { return l.Resolve("thread-A", "deputy_a", ticket, whole, b) })
	}
	ticket := ledgerSign(t, l)
	if l.PendingCount() != 0 || len(l.Items) != 2 {
		t.Fatalf("coverage lost: %+v", l.Items)
	}
	for _, it := range l.Items {
		if it.Status != Closed || it.ClosedBy == nil || *it.ClosedBy != ticket {
			t.Fatalf("unbound item: %+v", it)
		}
	}
	ledgerReject(t, l, l.Close)
	ledgerOK(t, l.RegisterPendingItem("deputy_b", ledgerSpec("C")))
	if l.Status != LateItem || l.PendingCount() != 1 {
		t.Fatalf("post-consensus late item: %+v", l)
	}
}

func TestLedgerMarkerInsideItemIsData(t *testing.T) {
	l := NewConsensusLedger(false)
	item := ledgerSpec("A")
	item.ResolutionPath = "verify LEDGER-CLOSE marker"
	ledgerOK(t, l.RegisterPendingItem("lead", item))
	ledgerSign(t, l)
}

func TestLedgerSeatReportsAreExplicitAndAtomic(t *testing.T) {
	l := NewConsensusLedger(false)
	if len(l.Seats()) != 3 {
		t.Fatal(l.Seats())
	}
	for _, s := range l.Seats() {
		if s.Status != Unreported || s.OpenCount != 0 {
			t.Fatalf("default: %+v", s)
		}
	}
	ledgerReject(t, l, l.Close)
	ledgerReject(t, l, func() error { return l.Report("lead", nil) })
	ledgerReject(t, l, func() error { return l.Report("unknown", []ItemSpec{}) })
	ledgerOK(t, l.Report("lead", []ItemSpec{}))
	ledgerOK(t, l.Report("deputy_b", []ItemSpec{}))
	ledgerReject(t, l, l.Close)
	a, b := ledgerSpec("A"), ledgerSpec("B")
	ledgerReject(t, l, func() error { return l.Report("deputy_a", []ItemSpec{a, a}) })
	ledgerReject(t, l, func() error { return l.Report("deputy_a", []ItemSpec{a, {}}) })
	ledgerOK(t, l.Report("deputy_a", []ItemSpec{a, b}))
	if s := l.Seats()[1]; s.Status != ReportedOpen || s.OpenCount != 2 {
		t.Fatal(s)
	}
	rev := l.Revision
	ledgerOK(t, l.Report("deputy_a", []ItemSpec{a, b}))
	if l.Revision != rev {
		t.Fatal("duplicate report changed revision")
	}
	for _, subset := range [][]ItemSpec{{}, {a}, {b, ledgerSpec("C")}} {
		ledgerReject(t, l, func() error { return l.Report("deputy_a", subset) })
	}
	ledgerReject(t, l, l.Close)
	ledgerSign(t, l)
	ledgerReject(t, l, l.Close)
	if s := l.Seats()[1]; s.Status != ReportedOpen || s.OpenCount != 2 {
		t.Fatalf("seat did not re-report: %+v", s)
	}
	ledgerOK(t, l.Report("deputy_a", []ItemSpec{}))
	if s := l.Seats()[1]; s.Status != ReportedZero || s.OpenCount != 0 {
		t.Fatal(s)
	}
	ledgerOK(t, l.Close())
	rev = l.Revision
	ledgerOK(t, l.Close())
	if l.Revision != rev || l.Status != Closed {
		t.Fatal("double close")
	}
}

func TestLedgerLateItemReloadAndRecovery(t *testing.T) {
	for _, reported := range []bool{false, true} {
		l := NewConsensusLedger(false)
		first := ledgerSpec("first")
		ledgerOK(t, l.RegisterPendingItem("lead", first))
		for _, seat := range []string{"lead", "deputy_a", "deputy_b"} {
			ledgerOK(t, l.Report(seat, []ItemSpec{}))
		}
		ledgerReject(t, l, l.Close)
		whole := ledgerBody(l)
		old := ledgerSign(t, l)
		ledgerOK(t, l.Close())
		rev := l.Revision
		late := ledgerSpec("late")
		if reported {
			ledgerOK(t, l.Report("deputy_b", []ItemSpec{late}))
		} else {
			ledgerOK(t, l.RegisterPendingItem("lead", late))
		}
		key := bytes.Repeat([]byte{7}, 32)
		l.Authenticate("thread-A", key)
		var loaded ConsensusLedger
		ledgerOK(t, json.Unmarshal(ledgerBytes(t, l), &loaded))
		if !loaded.Verified("thread-A", key) || loaded.Status != LateItem || loaded.Revision <= rev || loaded.PendingCount() != 1 {
			t.Fatalf("lost late item across restart: %+v", loaded)
		}
		ledgerReject(t, &loaded, loaded.Close)
		_, b := ledgerProof(whole)
		ledgerReject(t, &loaded, func() error { return loaded.Resolve("thread-A", "deputy_a", old, whole, b) })
		next := ledgerSign(t, &loaded)
		if *loaded.Items[0].ClosedBy != old || *loaded.Items[1].ClosedBy != next || old == next {
			t.Fatal("closure evidence overwritten")
		}
		for _, seat := range []string{"lead", "deputy_a", "deputy_b"} {
			ledgerOK(t, loaded.Report(seat, []ItemSpec{}))
		}
		ledgerOK(t, loaded.Close())
	}
}

func TestLedgerIdentityAndMAC(t *testing.T) {
	l := NewConsensusLedger(true)
	spec := ledgerSpec("A")
	ledgerReject(t, l, func() error { return l.RegisterPendingItem("other", spec) })
	ledgerReject(t, l, func() error { return l.RegisterPendingItem("lead", ledgerSpec("x\ny")) })
	ledgerOK(t, l.RegisterPendingItem("lead", spec))
	rev := l.Revision
	ledgerOK(t, l.RegisterPendingItem("lead", spec))
	if l.Status != LateItem || l.Revision != rev || len(l.Items) != 1 {
		t.Fatal(l)
	}
	ledgerReject(t, l, func() error { return l.RegisterPendingItem("blade", spec) })
	spec.TargetVersion = "other"
	ledgerReject(t, l, func() error { return l.RegisterPendingItem("lead", spec) })
	key := bytes.Repeat([]byte{3}, 32)
	l.Authenticate("thread-A", key)
	if !l.Verified("thread-A", key) || l.Verified("thread-B", key) || l.Verified("thread-A", make([]byte, 32)) {
		t.Fatal("MAC binding")
	}
	prev := l.MAC
	ledgerOK(t, l.Report("blade", []ItemSpec{}))
	ledgerSign(t, l)
	l.Authenticate("thread-A", key)
	if l.MAC == prev || l.PreviousMAC != prev || !l.Verified("thread-A", key) {
		t.Fatal("chain linkage")
	}
	for _, mutate := range []func(*ConsensusLedger){
		func(c *ConsensusLedger) { c.Revision++ },
		func(c *ConsensusLedger) { c.PreviousMAC = "" },
		func(c *ConsensusLedger) { c.Reports["lead"] = ReportedZero },
		func(c *ConsensusLedger) { c.Items[0].SourceSeat = "blade" },
		func(c *ConsensusLedger) { c.Items[0].ClosedBy.Version = "v9" },
	} {
		c := l.Clone()
		mutate(c)
		if c.Verified("thread-A", key) || !l.Verified("thread-A", key) {
			t.Fatal("clone alias or alteration accepted")
		}
	}
}
