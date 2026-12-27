package observe

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestDormancyLifecycle(t *testing.T) {
	for _, tc := range []struct {
		inFlight, pending, broken, exited bool
		want                              string
	}{
		{true, false, false, false, "active"},
		{false, true, false, false, "active"},
		{false, true, true, true, "active"},
		{true, false, true, true, "active"},
		{false, false, false, false, "idle_warm"},
		{false, false, true, false, ""},
		{false, false, true, true, "dormant"},
		{false, false, false, true, "dormant"},
	} {
		got := Lifecycle(tc.inFlight, tc.pending, tc.broken, tc.exited)
		if got.State != tc.want || got.InFlight != tc.inFlight || got.PendingApproval != tc.pending ||
			got.TransportBroken != tc.broken || got.ExitConfirmed != tc.exited {
			t.Errorf("sample %+v produced %+v", tc, got)
		}
	}
}

func TestDormancyObservation(t *testing.T) {
	st, _ := observeStore(t)
	st.PutApproval(ApprovalRecord{TaskID: "task", ApprovalID: "approval", Status: "pending"})
	c := NewCollector(st)
	collect := func(inputs ...SeatObserveInput) Snapshot {
		t.Helper()
		snap, err := c.Collect(context.Background(), "task", inputs)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	legacy := collect(SeatObserveInput{Seat: "legacy"})
	wire, err := json.Marshal(legacy)
	if err != nil || legacy.SeatLifecycles != nil || strings.Contains(string(wire), "seat_lifecycles") {
		t.Fatalf("fabricated legacy seat data: %s %v", wire, err)
	}
	water := 70.0
	warm := Lifecycle(false, false, false, false)
	pending := Lifecycle(false, true, false, false)
	first := collect(
		SeatObserveInput{Seat: "a", Lifecycle: &warm, ContextWaterlinePct: &water},
		SeatObserveInput{Seat: "b", Lifecycle: &pending},
	)
	warm = Lifecycle(false, false, false, true)
	if first.CompactSuggested || first.SeatLifecycles["a"].State != IdleWarm || first.SeatLifecycles["b"] != pending {
		t.Fatalf("lost pending approval or mutable seat snapshot: %+v", first)
	}
	next := collect(SeatObserveInput{Seat: "a", Lifecycle: &warm})
	if len(next.SeatLifecycles) != 1 || next.SeatLifecycles["a"].State != Dormant ||
		len(next.Approvals) != 1 || next.Approvals[0].ApprovalID != "approval" || next.SnapshotID != legacy.SnapshotID {
		t.Fatalf("seat data leaked or audit snapshot changed: %+v", next)
	}
}

func TestDormancyUnconfirmedEvidence(t *testing.T) {
	st, _ := observeStore(t)
	c := NewCollector(st)
	water := 70.0
	for _, m := range []SeatLifecycle{{}, {State: Dormant}, Lifecycle(false, false, true, false)} {
		in := SeatObserveInput{Seat: "a", Lifecycle: &m, ContextWaterlinePct: &water}
		snap, err := c.Collect(context.Background(), "task", []SeatObserveInput{in})
		got, ok := snap.SeatLifecycles["a"]
		if err != nil || !ok || got.State != "" || got.TransportBroken != m.TransportBroken || snap.CompactSuggested {
			t.Errorf("unconfirmed observation %+v: %+v %v", m, snap, err)
		}
	}
	warm := Lifecycle(false, false, false, false)
	in := SeatObserveInput{Seat: "a", Lifecycle: &warm, ContextWaterlinePct: &water, InFlight: true}
	snap, err := c.Collect(context.Background(), "task", []SeatObserveInput{in})
	if err != nil || snap.SeatLifecycles["a"].State != Active || snap.CompactSuggested {
		t.Errorf("legacy in-flight signal lost: %+v %v", snap, err)
	}
}
