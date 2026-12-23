package ipc

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// EventSchemaV1 is the frozen IPC event schema version shared by F2 and F3 (Plan V3.6 §8.2).
const EventSchemaV1 = "ipc_event.v1"

// EventKind enumerates the frozen F2/F3 IPC event types.
type EventKind string

const (
	EventRecoveryEvaluated   EventKind = "recovery.evaluated"
	EventDispatchIntent      EventKind = "dispatch.intent_recorded"
	EventDispatchStarted     EventKind = "dispatch.started"
	EventResumePacketIssued  EventKind = "resume.packet_issued"
	EventRouteStatusUpdated  EventKind = "route.status_updated"
	EventConnectivityChecked EventKind = "preflight.connectivity_checked"
)

// EventEnvelope is the bounded, control-char-free IPC event shared across F2 and F3.
type EventEnvelope struct {
	SchemaVersion string                      `json:"schema_version"`
	Seq           uint64                      `json:"seq"`
	Kind          EventKind                   `json:"kind"`
	SessionID     string                      `json:"session_id,omitempty"`
	PrimaryState  protocol.RecoveryState      `json:"primary_state,omitempty"`
	Prohibitions  []protocol.ProhibitionToken `json:"prohibitions,omitempty"`
	RouteID       string                      `json:"route_id,omitempty"`
	RouteStatus   protocol.RouteAvailability  `json:"route_status,omitempty"`
	Summary       string                      `json:"summary"`
	OccurredAt    time.Time                   `json:"occurred_at"`
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// Validate enforces structural and fail-closed invariants on an IPC EventEnvelope.
func (e EventEnvelope) Validate() error {
	if e.SchemaVersion != EventSchemaV1 {
		return fmt.Errorf("unsupported ipc event schema %q", e.SchemaVersion)
	}
	if e.Seq == 0 {
		return errors.New("event seq must be positive")
	}
	switch e.Kind {
	case EventRecoveryEvaluated, EventDispatchIntent, EventDispatchStarted,
		EventResumePacketIssued, EventRouteStatusUpdated, EventConnectivityChecked:
	default:
		return fmt.Errorf("invalid ipc event kind %q", e.Kind)
	}
	for _, s := range []string{e.SessionID, e.RouteID, e.Summary} {
		if hasControlRune(s) {
			return errors.New("control character forbidden in ipc event")
		}
	}
	if len(e.Summary) > protocol.MaxSummaryBytes {
		return fmt.Errorf("event summary exceeds %d bytes", protocol.MaxSummaryBytes)
	}
	if e.PrimaryState != "" && !protocol.ValidRecoveryState(e.PrimaryState) {
		return fmt.Errorf("invalid recovery state %q", e.PrimaryState)
	}
	if e.RouteStatus != "" {
		switch e.RouteStatus {
		case protocol.RouteAvailable, protocol.RouteNeedsConfig, protocol.RouteUnavailable:
		default:
			return fmt.Errorf("invalid route status %q", e.RouteStatus)
		}
	}
	if (e.Kind == EventRouteStatusUpdated || e.Kind == EventConnectivityChecked) && strings.TrimSpace(e.RouteID) == "" {
		return errors.New("route_id required for route/preflight events")
	}
	if e.OccurredAt.IsZero() {
		return errors.New("occurred_at required")
	}
	return nil
}
