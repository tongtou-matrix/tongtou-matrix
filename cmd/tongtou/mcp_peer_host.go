package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var errPeerBinding = errors.New("invalid or expired peer binding")

// A round is immutable. Cross-exam gets new executions only after the host
// has checked the persisted drafts and atomically claimed the formal batch.
// Neither a message kind nor a tool argument can open a blind round.
type peerRound struct {
	app                   *webApp
	thread, task, session string
	batch                 string
	roles                 []string
	generations           map[string]sessionGeneration
	unsealed              bool
}

func (a *webApp) newPeerRound(tid, run, batch string, roles []string) *peerRound {
	roles = slices.Clone(roles)
	slices.Sort(roles)
	scope, _ := json.Marshal([]any{tid, run, batch, roles})
	p := &peerRound{app: a, thread: tid, task: run, session: "peer-" + digestHex(scope)[:40],
		batch: batch, roles: roles, generations: make(map[string]sessionGeneration)}
	a.studio.mu.RLock()
	defer a.studio.mu.RUnlock()
	for _, role := range roles {
		p.generations[role] = a.studio.sessionGenerationLocked(tid, role)
	}
	return p
}

func (a *webApp) preparePeerDrafts(ctx context.Context, specs []seatExecSpec, run string, clear map[string]uint64) error {
	if len(specs) < 2 {
		return nil
	}
	roles := make([]string, len(specs))
	for i, s := range specs {
		roles[i] = s.Role
	}
	p := a.newPeerRound(specs[0].ThreadID, run, rand.Text(), roles)
	for i := range specs {
		s := &specs[i]
		if clear[s.Role] != p.generations[s.Role].clear {
			return errPeerBinding
		}
		s.peerRound = p
		s.setPeerHint()
	}
	return a.checkStreamBatch(ctx, specs)
}

func (a *webApp) crossExamPeers(ctx context.Context, tid, run string, drafts []threadSeatTurn) *peerRound {
	roles := make([]string, len(drafts))
	for i, d := range drafts {
		roles[i] = d.Role
	}
	batch := drafts[0].ConvergeBatchID
	if batch == "" || b02ScopeOf(ctx).entry == "formal.resign" {
		batch = rand.Text()
	}
	p := a.newPeerRound(tid, run, batch, roles)
	p.unsealed = true
	return p
}

type peerBinding struct {
	round          *peerRound
	live           context.Context
	instance, seat string
	generation     sessionGeneration
	server         *ipc.Server
}

// Bind the execution actually registered by beginSeat, never a role supplied
// by a model, the relay environment, a response, or a resume ID.
func (p *peerRound) bind(ctx context.Context, spec seatExecSpec) (*peerBinding, error) {
	e := currentExecution(ctx)
	if e == nil || p == nil || p.app == nil || p.thread == "" || p.thread != spec.ThreadID || p.task == "" || p.batch == "" ||
		len(p.roles) < 2 || len(p.roles) != len(p.generations) || len(p.roles) > 4 {
		return nil, errPeerBinding
	}
	for _, r := range p.roles {
		if !validSeatRoleSet[r] {
			return nil, errPeerBinding
		}
	}
	e.hub.mu.Lock()
	instance := e.proc.ID
	e.hub.mu.Unlock()
	b := &peerBinding{round: p, live: ctx, instance: instance, seat: spec.Role, generation: p.generations[spec.Role]}
	if b.Check(ctx) != nil {
		return nil, errPeerBinding
	}
	server, err := ipc.NewPeerServer(b)
	if err != nil {
		return nil, err
	}
	b.server = server
	return b, nil
}

func (b *peerBinding) checkLocked(ctx context.Context) error {
	p := b.round
	gen, ok := p.generations[b.seat]
	if !ok || b.generation != gen || b.live.Err() != nil || ctx.Err() != nil {
		return errPeerBinding
	}
	for role, expected := range p.generations {
		if p.app.studio.sessionGenerationLocked(p.thread, role) != expected {
			return errPeerBinding
		}
	}
	e := currentExecution(b.live)
	if e == nil || e.hub != &p.app.controls || b.instance == "" {
		return errPeerBinding
	}
	e.hub.mu.Lock()
	defer e.hub.mu.Unlock()
	if e.ended() || e.stopping || e.failed || e.hub.closed || !slices.Contains(e.hub.entries, e) ||
		e.proc.RunID != p.task || e.proc.ID != b.instance || e.proc.Role != b.seat {
		return errPeerBinding
	}
	return nil
}

func (b *peerBinding) Check(ctx context.Context) error {
	if b == nil || b.round == nil || b.live == nil {
		return errPeerBinding
	}
	b.round.app.studio.mu.RLock()
	defer b.round.app.studio.mu.RUnlock()
	return b.checkLocked(ctx)
}

func (b *peerBinding) Roster(ctx context.Context) (any, error) {
	if err := b.Check(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"task": b.round.task, "instance": b.instance, "seat": b.seat,
		"epoch": 1 + b.generation.clear + b.generation.swap, "blind_phase": !b.round.unsealed, "seats": slices.Clone(b.round.roles)}, nil
}

func (b *peerBinding) Send(ctx context.Context, in protocol.PeerSend) (any, error) {
	if err := b.Check(ctx); err != nil {
		return nil, err
	}
	to := normalizeBusRecipient(in.To)
	if in.Validate() != nil || to == b.seat || to != "*" && !slices.Contains(b.round.roles, to) {
		return nil, ipc.ErrInvalidParams
	}
	in.To = to
	for _, text := range []string{in.Body, in.Summary, in.InReplyTo} {
		if b.round.app.studio.scrubText(text) != text || verifyBytesWithRedactFinal([]byte(text)) != nil {
			return nil, ipc.ErrInvalidParams
		}
	}
	return b.appendPeer(ctx, in)
}

func (b *peerBinding) Read(ctx context.Context, q protocol.PeerRead) (any, error) {
	if err := b.Check(ctx); err != nil {
		return nil, err
	}
	if q.SinceSeq < 0 {
		return nil, ipc.ErrInvalidParams
	}
	if q.UseCursor && q.SinceSeq >= blindCursorBase {
		q.SinceSeq -= blindCursorBase
		if b.round.unsealed {
			q.SinceSeq = 0
		}
	}
	page, err := b.readPeer(ctx, q.SinceSeq)
	if err != nil {
		return nil, err
	}
	if err = b.Check(ctx); err != nil {
		return nil, err
	}
	return page, nil
}
