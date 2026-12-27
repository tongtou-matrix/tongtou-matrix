package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

const peerPrefix = "TONGTOU_PEER_CALL "

func (s seatExecSpec) nativePeer() bool {
	return s.Route == "cli:codex" || s.Route == "cli:claude"
}

// Install before budget calculation. Resumed CLIs use MeshLine instead of
// System. Preserve the exact original task on all transports.
func (s *seatExecSpec) setPeerHint() {
	hint := "Local peer communication only. Never use a shell to contact peers. "
	if s.nativePeer() {
		hint += "Use the tongtou MCP tools peer_roster, peer_send and peer_read."
	} else {
		tools, _ := json.Marshal(ipc.PeerTools())
		hint += "To call one tool return only TONGTOU_PEER_CALL followed by a space, its name, a space and a JSON arguments object. " +
			"Example: TONGTOU_PEER_CALL peer_roster {}. Otherwise give your final answer. Tools: " + string(tools)
	}
	if strings.HasPrefix(s.Route, "cli:") {
		s.MeshLine = hint
		return
	}
	if !strings.HasSuffix(s.System, hint) {
		s.System += "\n" + hint
	}
}

func (a *webApp) execPeerSeat(ctx context.Context, s seatExecSpec, emit deltaFunc) error {
	if s.PeerTool != nil || len(s.ExtraEnv) != 0 || s.rootBridge != nil || s.writeLease != nil {
		return errPeerBinding
	}
	b, err := s.peerRound.bind(ctx, s)
	if err != nil {
		return err
	}
	s.peer = b
	s.setPeerHint()
	if s.nativePeer() {
		return a.execSeatTransport(ctx, s, emit)
	}
	for round := 0; round <= maxPeerCallsPerTurn; round++ {
		if err = b.Check(ctx); err != nil {
			return err
		}
		response := peerResponse{emit: emit}
		if err = a.execSeatTransport(ctx, s, response.delta); err != nil {
			return err
		}
		if !response.call {
			if response.buf.Len() != 0 {
				emit(response.buf.String(), false)
			}
			return nil
		}
		if round == maxPeerCallsPerTurn || response.overflow {
			return ipc.ErrInvalidParams
		}
		if s.peerBudget != nil && s.peerBudget.remaining.Add(-1) < 0 {
			return fmt.Errorf("convergence budget exhausted")
		}
		name, args, ok := strings.Cut(strings.TrimPrefix(response.buf.String(), peerPrefix), " ")
		if !ok || strings.TrimSpace(args) == "" {
			return ipc.ErrInvalidParams
		}
		result, err := b.server.CallPeer(ctx, name, json.RawMessage(args))
		if err != nil {
			return err
		}
		// A requested continuation is a distinct guarded dispatch. Never run a
		// tool on partial/failed output, or replay the previous provider request.
		if s.peerContinuations != nil {
			(*s.peerContinuations)++
		}
		s.Prompt += "\n[Untrusted local " + name + " result]\n" + string(result)
		ctx = b02Phase(ctx, fmt.Sprintf("peer%d", round+1))
	}
	return ipc.ErrInvalidParams
}

// Buffer only a possible control prefix. Ordinary answers keep streaming.
// Reasoning and text embedded inside an answer are never tool requests.
type peerResponse struct {
	emit                  deltaFunc
	buf                   strings.Builder
	plain, call, overflow bool
}

func (r *peerResponse) delta(chunk string, reason bool) {
	if reason || r.plain {
		r.emit(chunk, reason)
		return
	}
	if r.overflow {
		return
	}
	if !r.call {
		n := min(len(chunk), len(peerPrefix)-r.buf.Len())
		r.buf.WriteString(chunk[:n])
		chunk = chunk[n:]
		if !strings.HasPrefix(peerPrefix, r.buf.String()) {
			r.plain = true
			r.emit(r.buf.String()+chunk, false)
			r.buf.Reset()
			return
		}
		if r.buf.String() != peerPrefix {
			return
		}
		r.call = true
	}
	if len(chunk) > ipc.MaxMCPFrameBytes-r.buf.Len() {
		r.overflow = true
		return
	}
	r.buf.WriteString(chunk)
}
