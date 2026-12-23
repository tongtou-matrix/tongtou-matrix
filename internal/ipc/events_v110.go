package ipc

import (
	"errors"
	"fmt"
	"slices"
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
	UserInitiated bool                        `json:"user_initiated,omitempty"`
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

// Validate enforces structural, per-kind, and prohibition-token invariants on
// an IPC EventEnvelope (B-03 / B2).
func (e EventEnvelope) Validate() error {
	if e.SchemaVersion != EventSchemaV1 {
		return fmt.Errorf("unsupported ipc event schema %q", e.SchemaVersion)
	}
	if e.Seq == 0 {
		return errors.New("event seq must be positive")
	}
	for _, s := range []string{e.SessionID, e.RouteID, e.Summary} {
		if hasControlRune(s) {
			return errors.New("control character forbidden in ipc event")
		}
	}
	if len(e.Summary) > protocol.MaxSummaryBytes {
		return fmt.Errorf("event summary exceeds %d bytes", protocol.MaxSummaryBytes)
	}
	seenTok := make(map[protocol.ProhibitionToken]bool, len(e.Prohibitions))
	for _, tok := range e.Prohibitions {
		if !protocol.ValidProhibitionToken(tok) {
			return fmt.Errorf("invalid prohibition token %q", tok)
		}
		if seenTok[tok] {
			return fmt.Errorf("duplicate prohibition token %q", tok)
		}
		seenTok[tok] = true
	}
	if e.PrimaryState != "" {
		req, ok := protocol.RequiredProhibitions(e.PrimaryState)
		if !ok {
			return fmt.Errorf("invalid recovery state %q", e.PrimaryState)
		}
		for _, want := range req {
			if !slices.Contains(e.Prohibitions, want) {
				return fmt.Errorf("event missing mandatory prohibition %q for state %q", want, e.PrimaryState)
			}
		}
	}
	if e.RouteStatus != "" && !validRouteAvailability(e.RouteStatus) {
		return fmt.Errorf("invalid route status %q", e.RouteStatus)
	}
	switch e.Kind {
	case EventRecoveryEvaluated, EventResumePacketIssued:
		if strings.TrimSpace(e.SessionID) == "" {
			return errors.New("session_id required for recovery/resume events")
		}
		if e.PrimaryState == "" {
			return errors.New("primary_state required for recovery/resume events")
		}
	case EventDispatchIntent, EventDispatchStarted:
		if strings.TrimSpace(e.SessionID) == "" {
			return errors.New("session_id required for dispatch events")
		}
	case EventRouteStatusUpdated:
		if strings.TrimSpace(e.RouteID) == "" || !validRouteAvailability(e.RouteStatus) {
			return errors.New("route_id and valid route_status required for route.status_updated")
		}
	case EventConnectivityChecked:
		if strings.TrimSpace(e.RouteID) == "" || !e.UserInitiated {
			return errors.New("route_id and user_initiated=true required for preflight.connectivity_checked")
		}
	default:
		return fmt.Errorf("invalid ipc event kind %q", e.Kind)
	}
	if e.OccurredAt.IsZero() {
		return errors.New("occurred_at required")
	}
	return nil
}

func validRouteAvailability(s protocol.RouteAvailability) bool {
	switch s {
	case protocol.RouteAvailable, protocol.RouteNeedsConfig, protocol.RouteUnavailable:
		return true
	default:
		return false
	}
}
