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
		Prohibitions:  []protocol.ProhibitionToken{protocol.ProhibNoResume, protocol.ProhibNoAutoContinue, protocol.ProhibNoAutoResend, protocol.ProhibNoAutoWrite}, // composite addition allowed
		Summary:       "recovery classified",
		OccurredAt:    time.Now().UTC(),
	}
	if err := ev.Validate(); err != nil {
		t.Fatalf("valid composite recovery event failed: %v", err)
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

	connEv := EventEnvelope{
		SchemaVersion: EventSchemaV1,
		Seq:           3,
		Kind:          EventConnectivityChecked,
		RouteID:       "cli:agy",
		UserInitiated: true,
		Summary:       "user-triggered connectivity check",
		OccurredAt:    time.Now().UTC(),
	}
	if err := connEv.Validate(); err != nil {
		t.Fatalf("valid user-initiated connectivity event failed: %v", err)
	}

	// B-03 / B2 negative cases:
	missingState := ev
	missingState.PrimaryState = ""
	missingState.Prohibitions = nil
	if err := missingState.Validate(); err == nil {
		t.Fatal("recovery.evaluated without primary_state must fail")
	}

	missingRouteStatus := routeEv
	missingRouteStatus.RouteStatus = ""
	if err := missingRouteStatus.Validate(); err == nil {
		t.Fatal("route.status_updated without route_status must fail")
	}

	badToken := ev
	badToken.PrimaryState = protocol.RecoveryHalted
	badToken.Prohibitions = []protocol.ProhibitionToken{"BAD\nTOKEN"}
	if err := badToken.Validate(); err == nil {
		t.Fatal("unknown token with newline must fail")
	}

	haltedMissingBan := ev
	haltedMissingBan.PrimaryState = protocol.RecoveryHalted
	haltedMissingBan.Prohibitions = []protocol.ProhibitionToken{protocol.ProhibNoWrite}
	if err := haltedMissingBan.Validate(); err == nil {
		t.Fatal("Halted event missing mandatory prohibitions must fail")
	}

	silentConn := connEv
	silentConn.UserInitiated = false
	if err := silentConn.Validate(); err == nil {
		t.Fatal("non-user-initiated connectivity event must fail")
	}

	badSize := ev
	badSize.Summary = strings.Repeat("x", protocol.MaxSummaryBytes+1)
	if err := badSize.Validate(); err == nil {
		t.Fatal("oversized summary must fail")
	}
}
