package adapter

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func testEnvelope(id string) protocol.Envelope {
	return protocol.Envelope{SchemaVersion: protocol.SchemaVersion, EnvelopeID: id,
		TaskID: "task", StageID: "stage", FromSeat: "lead", ToSeat: "agy", Kind: "brief",
		DataClass: protocol.DataClassP0, Summary: "synthetic", CreatedAt: time.Now().UTC()}
}

func TestCLIAdaptersUseStreamJSONAndSchema(t *testing.T) {
	var gotPath string
	var gotArgs []string
	var gotInput []byte
	run := func(_ context.Context, path string, args []string, input []byte) ([]byte, error) {
		gotPath, gotArgs, gotInput = path, args, input
		return []byte(`{"ok":true}`), nil
	}
	a := NewAgyAdapter("agy", "schema.json", run)
	if _, err := a.Dispatch(context.Background(), testEnvelope("envelope-001")); !errors.Is(err, ErrDispatchPermitRequired) {
		t.Fatalf("direct CLI dispatch bypassed gate: %v", err)
	}
	if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("envelope-001")); err != nil {
		t.Fatal(err)
	}
	if gotPath != "agy" || !reflect.DeepEqual(gotArgs, []string{"--output", "stream_json", "--json-schema", "schema.json"}) || len(gotInput) == 0 {
		t.Fatalf("unexpected CLI invocation: path=%q args=%v input=%q", gotPath, gotArgs, gotInput)
	}
	if _, err := a.PollReceipt(context.Background(), "envelope-001"); err != nil {
		t.Fatal(err)
	}
	if err := a.Interrupt(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("envelope-002")); !errors.Is(err, ErrAdapterUnavailable) {
		t.Fatalf("interrupt did not stop dispatch: %v", err)
	}
	if _, err := (CodexAdapter{}).Dispatch(context.Background(), testEnvelope("envelope-003")); !errors.Is(err, ErrCodexExecForbidden) {
		t.Fatalf("codex dispatch was not denied: %v", err)
	}
}

type statusSupervisor struct {
	status int
	calls  int
}

func (s *statusSupervisor) Dispatch(context.Context, protocol.Envelope) (DispatchResult, error) {
	s.calls++
	return DispatchResult{}, ProviderStatusError{StatusCode: s.status, RetryAfter: time.Minute}
}
func (s *statusSupervisor) PollReceipt(context.Context, string) (Receipt, error) {
	return Receipt{}, ErrExternalIndeterminate
}
func (s *statusSupervisor) Interrupt(context.Context, bool) error { return nil }

func TestClaudeSupervisorHardStopsAndRateLimits(t *testing.T) {
	for _, status := range []int{401, 403, 429} {
		s := &statusSupervisor{status: status}
		a := NewClaudeAdapter(s)
		if _, err := a.Dispatch(context.Background(), testEnvelope("envelope-004")); !errors.Is(err, ErrDispatchPermitRequired) {
			t.Errorf("direct supervisor dispatch bypassed gate: %v", err)
		}
		_, _ = a.Dispatch(authorizedContext(context.Background()), testEnvelope("envelope-004"))
		if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("envelope-005")); !errors.Is(err, ErrAdapterUnavailable) {
			t.Errorf("status %d did not stop/backoff: %v", status, err)
		}
		if s.calls != 1 {
			t.Errorf("status %d retried without permission", status)
		}
	}
}
