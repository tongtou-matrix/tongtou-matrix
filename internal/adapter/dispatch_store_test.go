package adapter

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"
)

func TestMemoryDispatchStoreBudgetAndQuotaBounds(t *testing.T) {
	m := NewMemoryDispatchStore()
	if err := m.CreateTask("task", "", "", "", math.MaxInt64, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.PrepareExternalActionStrictTx("first", "task", "seat", "tool", "idem-1", math.MaxInt64-1); err != nil {
		t.Fatal(err)
	}
	if err := m.PrepareExternalActionStrictTx("overflow", "task", "seat", "tool", "idem-2", 2); !errors.Is(err, ErrStageConflict) {
		t.Fatalf("budget overflow admitted: %v", err)
	}
	if err := m.MarkExternalDispatchedStrict("first", "seat", false); err != nil {
		t.Fatal(err)
	}
	if err := m.SettleBudgetTx("first", math.MaxInt64, true); err != nil {
		t.Fatal(err)
	}
	if err := m.PrepareExternalActionStrictTx("spent", "task", "seat", "tool", "idem-3", 1); !errors.Is(err, ErrStageConflict) {
		t.Fatalf("spent budget bypass: %v", err)
	}

	q := NewMemoryDispatchStore()
	if err := q.CreateTask("task", "", "", "", 100, 0, 0); err != nil {
		t.Fatal(err)
	}
	prepare := func(id string, tokens int64, override QuotaOverride) error {
		_, err := q.PrepareExternalActionWithQuotaTx(id, "task", "seat", "tool", id, 0, "route", tokens, 60, 1, math.MaxInt64, time.Now().Unix(), override)
		return err
	}
	if err := prepare("one", math.MaxInt64-1, QuotaOverride{}); err != nil {
		t.Fatal(err)
	}
	if err := prepare("overflow", 2, QuotaOverride{approvalID: "claimed"}); !errors.Is(err, ErrQuotaWindowExceeded) {
		t.Fatalf("quota overflow admitted: %v", err)
	}
	if err := prepare("unverified", 0, QuotaOverride{approvalID: "claimed"}); !errors.Is(err, ErrQuotaWindowExceeded) {
		t.Fatalf("unverified override admitted: %v", err)
	}
	if err := prepare("verified", 0, QuotaOverride{approvalID: "ack", validated: true}); err != nil {
		t.Fatal(err)
	}
	if err := prepare("replayed", 0, QuotaOverride{approvalID: "ack", validated: true}); !errors.Is(err, ErrQuotaWindowExceeded) {
		t.Fatalf("override replay admitted: %v", err)
	}
}

func TestMemoryDispatchStoreCredentialAndGrantIsolation(t *testing.T) {
	m := NewMemoryDispatchStore()
	if err := m.BindRelayCredSeatTx("task", "fingerprint", "seat-a", false); err != nil {
		t.Fatal(err)
	}
	if err := m.CheckRelayCredSeat("task", "fingerprint", "seat-b", false); !errors.Is(err, ErrRelaySharedCredential) {
		t.Fatalf("cross-seat credential admitted: %v", err)
	}
	if err := m.CheckRelayCredSeat("task", "fingerprint", "seat-a", true); !errors.Is(err, ErrRelaySharedCredential) {
		t.Fatalf("declared shared credential admitted: %v", err)
	}
	g := EgressGrant{GrantID: "grant", TaskID: "task", Destination: "https://example.com", Protocol: "https", MaxDataClass: "P0", ExpiresAtUnix: time.Now().Add(time.Minute).Unix()}
	if err := m.AddEgressGrant(g); err != nil {
		t.Fatal(err)
	}
	if err := m.RevokeEgressGrantContext(context.Background(), "grant", "owner", time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.GetActiveEgressGrant("grant", time.Now().Unix()); !errors.Is(err, ErrDispatchNotFound) {
		t.Fatalf("revoked grant accepted: %v", err)
	}
}

func TestMemoryDispatchStoreRechecksTaskAndOtherReservationsAtSend(t *testing.T) {
	m := NewMemoryDispatchStore()
	if err := m.CreateTask("task", "", "", "", 100, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.PrepareExternalActionStrictTx("a", "task", "seat", "tool", "idem-a", 40); err != nil {
		t.Fatal(err)
	}
	if err := m.PrepareExternalActionStrictTx("b", "task", "seat", "tool", "idem-b", 50); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkExternalDispatchedStrict("a", "seat", false); err != nil {
		t.Fatal(err)
	}
	if err := m.SettleBudgetTx("a", 60, true); !errors.Is(err, ErrStageConflict) {
		t.Fatalf("other action reservation ignored: %v", err)
	}
	if err := m.MarkExternalIndeterminate("a", "seat"); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkExternalDispatchedStrict("b", "seat", false); !errors.Is(err, ErrStageConflict) {
		t.Fatalf("prepared action sent after unknown cost: %v", err)
	}
	if action, err := m.GetExternalAction("b"); err != nil || action.DispatchCount != 0 {
		t.Fatalf("forbidden action sent: %+v %v", action, err)
	}
	other := NewMemoryDispatchStore()
	if err := other.CreateTask("task", "", "", "", 10, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := other.PrepareExternalActionStrictTx("queued", "task", "seat", "tool", "idem", 1); err != nil {
		t.Fatal(err)
	}
	task := other.tasks["task"]
	task.State = "PAUSED"
	other.tasks["task"] = task
	if err := other.MarkExternalDispatchedStrict("queued", "seat", false); !errors.Is(err, ErrStageConflict) {
		t.Fatalf("paused task sent: %v", err)
	}
}

func TestMemoryDispatchStoreGrantRevocationBetweenPrepareAndSend(t *testing.T) {
	m := NewMemoryDispatchStore()
	if err := m.CreateTask("task", "", "", "", 100, 0, 0); err != nil {
		t.Fatal(err)
	}
	g := EgressGrant{GrantID: "grant", TaskID: "task", Destination: "https://example.com", Protocol: "https", MaxDataClass: "P1", ExpiresAtUnix: time.Now().Add(time.Minute).Unix()}
	if err := m.AddEgressGrant(g); err != nil {
		t.Fatal(err)
	}
	binding := DispatchGrant{ID: "grant", Destination: g.Destination, DataClass: "P0"}
	if err := m.PrepareExternalActionStrictTx("wrong", "task", "seat", "tool", "wrong", 1, DispatchGrant{ID: "grant", Destination: "https://wrong.example", DataClass: "P0"}); !errors.Is(err, ErrNetworkGrantRequired) {
		t.Fatalf("wrong grant binding admitted: %v", err)
	}
	if err := m.PrepareExternalActionStrictTx("network", "task", "seat", "tool", "idem", 1, binding); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		result <- m.RevokeEgressGrantContext(context.Background(), "grant", "owner", time.Now().Unix())
	}()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := m.MarkExternalDispatchedStrict("network", "seat", true); !errors.Is(err, ErrNetworkGrantRequired) {
		t.Fatalf("revoked grant sent: %v", err)
	}
	if action, err := m.GetExternalAction("network"); err != nil || action.Phase != "prepared" || action.DispatchCount != 0 {
		t.Fatalf("revoked action sent: %+v %v", action, err)
	}
}
