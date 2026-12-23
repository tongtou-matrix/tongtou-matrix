package ipc

import (
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestEventEnvelopeValidation(t *testing.T) {
	ev := EventEnvelope{
		SchemaVersion: EventSchemaV1,
		Seq:           1,
		Kind:          EventRecoveryEvaluated,
		SessionID:     "sess-1",
		PrimaryState:  protocol.RecoveryUnknown,
		Prohibitions:  []protocol.ProhibitionToken{protocol.ProhibNoResume, protocol.ProhibNoAutoContinue, protocol.ProhibNoAutoResend},
		Summary:       "recovery classified",
		OccurredAt:    time.Now().UTC(),
	}
	if err := ev.Validate(); err != nil {
		t.Fatalf("valid recovery event failed: %v", err)
	}

	routeEv := EventEnvelope{
		SchemaVersion: EventSchemaV1,
		Seq:           2,
		Kind:          EventRouteStatusUpdated,
		RouteID:       "api:deepseek",
		RouteStatus:   protocol.RouteNeedsConfig,
		Summary:       "route requires API key",
		OccurredAt:    time.Now().UTC(),
	}
	if err := routeEv.Validate(); err != nil {
		t.Fatalf("valid route event failed: %v", err)
	}

	// Negative cases: missing route_id, control char, oversized summary, zero seq, bad kind.
	badRoute := routeEv
	badRoute.RouteID = ""
	if err := badRoute.Validate(); err == nil {
		t.Fatal("missing route_id must fail")
	}
	badCtrl := ev
	badCtrl.Summary = "bad\nline"
	if err := badCtrl.Validate(); err == nil {
		t.Fatal("control char must fail")
	}
	badSize := ev
	badSize.Summary = strings.Repeat("x", protocol.MaxSummaryBytes+1)
	if err := badSize.Validate(); err == nil {
		t.Fatal("oversized summary must fail")
	}
	badSeq := ev
	badSeq.Seq = 0
	if err := badSeq.Validate(); err == nil {
		t.Fatal("zero seq must fail")
	}
	badKind := ev
	badKind.Kind = "unknown.event"
	if err := badKind.Validate(); err == nil {
		t.Fatal("unknown event kind must fail")
	}
}
