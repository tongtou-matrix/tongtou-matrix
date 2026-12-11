package adapter

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type blockingSeatAdapter struct {
	entered  chan struct{}
	canceled chan struct{}
}

func (a *blockingSeatAdapter) Capabilities(context.Context) (CapManifest, error) {
	return CapManifest{Provider: "blocking-synthetic", DispatchMode: "offline",
		EffectiveMaxRisk: protocol.RiskR0, ProviderAtMostOnceGuaranteed: true}, nil
}

func (a *blockingSeatAdapter) Dispatch(ctx context.Context, _ protocol.Envelope) (DispatchResult, error) {
	close(a.entered)
	<-ctx.Done()
	close(a.canceled)
	return DispatchResult{}, ctx.Err()
}

func (*blockingSeatAdapter) PollReceipt(context.Context, string) (Receipt, error) {
	return Receipt{}, ErrExternalIndeterminate
}

func (*blockingSeatAdapter) Interrupt(context.Context, bool) error { return nil }

func TestDispatcherLeadHaltCancelsInflightAndMarksIndeterminate(t *testing.T) {
	st := NewMemoryDispatchStore()
	if err := st.CreateTask("task", "synthetic", "lead", "stage", 1000, 5, 60); err != nil {
		t.Fatal(err)
	}
	a := &blockingSeatAdapter{entered: make(chan struct{}), canceled: make(chan struct{})}
	d := NewDispatcher(st)
	cap, err := a.Capabilities(context.Background())
	if err != nil || d.BindSeat("agy", a, cap) != nil {
		t.Fatalf("bind blocking adapter: %v", err)
	}
	halted := make(chan struct{})
	d.OnLeadHalt = func() error { close(halted); return nil }
	req := DispatchRequest{Envelope: testEnvelope("inflight-001"), Risk: protocol.RiskR0,
		ExternalActionID: "ext-inflight-001", IdempotencyKey: "idem-inflight-001"}
	result := make(chan error, 1)
	go func() { _, err := d.Dispatch(context.Background(), req); result <- err }()
	select {
	case <-a.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("adapter dispatch never entered")
	}
	started := time.Now()
	if err := d.MarkLeadUnavailable(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.canceled:
	case <-time.After(time.Second):
		t.Fatal("inflight dispatch context not canceled promptly")
	}
	if time.Since(started) >= time.Second {
		t.Fatal("lead halt cancellation exceeded one second")
	}
	select {
	case <-halted:
	default:
		t.Fatal("OnLeadHalt was not called")
	}
	select {
	case err := <-result:
		if !errors.Is(err, ErrExternalIndeterminate) {
			t.Fatalf("inflight dispatch error=%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("inflight dispatch did not return")
	}
	if _, err := d.Dispatch(context.Background(), DispatchRequest{Envelope: testEnvelope("new-001"),
		Risk: protocol.RiskR0, ExternalActionID: "ext-new-001", IdempotencyKey: "idem-new-001"}); !errors.Is(err, ErrLeadUnavailable) {
		t.Fatalf("new dispatch after halt: %v", err)
	}
	action, err := st.GetExternalAction(req.ExternalActionID)
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.GetTask("task")
	if err != nil {
		t.Fatal(err)
	}
	if action.Phase != "indeterminate" || !task.UnknownCostLocked {
		t.Fatalf("external action not fenced: phase=%q locked=%v", action.Phase, task.UnknownCostLocked)
	}
}
