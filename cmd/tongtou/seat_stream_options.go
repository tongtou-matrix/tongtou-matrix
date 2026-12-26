package main

import (
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

// Claude's safe mode also disables MCP. Keep the controlled peer transport
// intact and report the weaker preamble-only behavior for those turns.
func collabCLI(name string, mcp bool) string {
	if mcp && (name == "cli:claude" || name == "claude") {
		return "claude-peer"
	}
	return name
}

func (s seatExecSpec) collabCLI(name string) string {
	return collabCLI(name, s.peerRound != nil || s.peer != nil)
}

func collabMode(route string, enabled, mcp bool) string {
	return adapter.PureCollabMode(collabCLI(route, mcp), enabled)
}

// Keep default resume keys byte-for-byte stable. Separate native and fallback
// conversations, including pending sessions, under the same role/clear epoch.
func (s seatExecSpec) sessionRoute() string {
	if mode := adapter.PureCollabMode(s.collabCLI(s.Route), s.PureCollab); mode != "" {
		return s.Route + "#" + mode
	}
	return s.Route
}

type processStepFrame struct {
	Role   string `json:"role"`
	ExecID string `json:"exec_id"`
	Phase  string `json:"phase"`
	processStep
}

// Use the initiating page's authenticated stream only. No process output
// enters the transcript, turn history, shared process registry or model input.
func (s *sseWriter) startSeat(studio *studioState, mcp bool, payload map[string]any) *processSummary {
	route, _ := payload["route"].(string)
	if mode := collabMode(route, s.pureCollab, mcp); mode != "" {
		payload["pure_collab_mode"] = mode
	}
	s.send("seat_start", payload)
	if !strings.HasPrefix(route, "cli:") {
		return nil
	}
	role, _ := payload["role"].(string)
	execID, _ := payload["exec_id"].(string)
	phase, _ := payload["phase"].(string)
	if phase == "" {
		phase = "draft"
	}
	p := newProcessSummary(func(step processStep) {
		s.send("process_step", processStepFrame{role, execID, phase, step})
	})
	p.studio = studio
	if s.request != nil {
		p.scrubAuth = func(text string) string { return scrubWebAuth(s.request, text) }
	}
	return p
}
