package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	maxPeerDispatchesPerTurn = 8
	maxConsecutiveBusyPolls  = 2
)

func (in *streamRequest) validateRoster() error {
	for _, seats := range [][]streamSeatReq{in.Seats, in.PeerSeats} {
		for i, seat := range seats {
			if strings.HasPrefix(seat.Route, "custom:") {
				seats[i].Model = gatewayModelChoice(seat.Model)
			}
		}
	}
	if in.Mode == "solo" && (len(in.PeerSeats) > 0 || len(in.Seats) > 1 || len(in.ConfiguredRoles) > 1) {
		return errors.New("solo cannot open peer bridge")
	}
	if len(in.ConfiguredRoles) == 0 {
		return nil
	}
	var roles []string
	for _, r := range in.ConfiguredRoles {
		if !validSeatRoleSet[r] {
			return errors.New("invalid configured_roles")
		}
		if !slices.Contains(roles, r) {
			roles = append(roles, r)
		}
	}
	for _, list := range [][]streamSeatReq{in.Seats, in.PeerSeats} {
		for _, st := range list {
			if !slices.Contains(roles, st.Role) {
				return errors.New("configured_roles omits a requested seat")
			}
		}
	}
	in.ConfiguredRoles = roles
	return nil
}

func (s *studioState) ownsMeshWrite(wd, run string) bool {
	if wd == "" || run == "" {
		return false
	}
	s.runMu.RLock()
	defer s.runMu.RUnlock()
	return s.busyWorktrees[normalizeWorktreeLockKey(wd)] == run
}

func (b *peerBridgeSession) augmentLeadSpec(addr string, spec *seatExecSpec) {
	if b == nil || spec == nil || spec.Role != b.callerRole || spec.PeerChild {
		return
	}
	spec.PeerTool = nil
	spec.ExtraEnv = nil
	spec.MeshLine = ""
	roles := make([]string, 0, len(b.peerSeats))
	for _, st := range b.peerSeats {
		roles = append(roles, st.Role)
	}
	prefix := "Teammates: " + strings.Join(roles, ", ") + ". "
	if b.locale == "zh-CN" {
		prefix = "在席队友：" + strings.Join(roles, "、") + "。"
	}
	switch {
	case strings.HasPrefix(spec.Route, "cli:"):
		if !b.callerOwnsWriteLock || spec.Permission != "workspace" {
			spec.Permission = "read_only"
			spec.MeshLine = prefix + "Read-only or no workspace write lock. Shell dispatch unavailable."
			if b.locale == "zh-CN" {
				spec.MeshLine = prefix + "当前只读或未持有工作区写锁，无法通过命令派发。"
			}
			return
		}
		spec.rootBridge = b
		spec.ExtraEnv = []string{"TONGTOU_PEER_URL=http://" + addr, "TONGTOU_PEER_CAP=" + b.secret}
		if b.app != nil {
			spec.ExtraEnv = append(spec.ExtraEnv, "TONGTOU_PEER_STATE_DIR="+b.app.b02Dir(), "TONGTOU_PEER_SESSION="+b.threadID, "TONGTOU_PEER_TURN="+digestHex([]byte(b02ScopeOf(b.callerCtx).id)))
		}
		spec.MeshLine = cliPeerMeshLine(prefix, shellSingleQuote(selfBinaryPath()), spec.DirectChat)
	case strings.HasPrefix(spec.Route, "custom:"):
		spec.Permission = "read_only"
		if b.app == nil || b.app.studio == nil {
			return
		}
		g, _, ok := b.app.studio.customGateway(spec.Route)
		if !ok || g.Protocol != gatewayOpenAI {
			spec.MeshLine = prefix + gatewayChatOnly(b.locale)
			return
		}
		fallthrough
	case strings.HasPrefix(spec.Route, "api:"), strings.HasPrefix(spec.Route, "sub:"), strings.HasPrefix(spec.Route, "local:"):
		spec.PeerTool = b.invokeNativeTool
		spec.MeshLine = prefix + "tongtou_peer(to, task, converge) for read-only consultation. Set converge=true for formal independent review and unanimous sign-off."
	}
}

func newMeshQuorum(chair, topic string, roles []string) *convergenceQuorum {
	return &convergenceQuorum{ChairRole: chair, Topic: topic, ExpectedRoles: slices.Clone(roles), TopicSHA16: digestHex([]byte(topic))[:16], ConvergeBatchID: rand.Text()}
}

func stampMeshSeat(st *threadSeatTurn, q *convergenceQuorum, formal bool) {
	st.ConvergeBatchID = q.ConvergeBatchID
	st.TopicSHA16 = q.TopicSHA16
	st.Phase = "quick_consult"
	if formal {
		st.Phase = "converge_draft"
	}
}

// Called after the bridge has drained. Preserve all records for display,
// but the formal pipeline accepts only the frozen batch.
func freezeStreamQuorum(b *peerBridgeSession, in streamRequest, turn *threadTurn, peers *peerRound) {
	if turn.Gaps.blocksAccept() {
		turn.Truncated = true
	}
	if b != nil && b.quorum != nil {
		turn.Quorum = b.quorum
		stampReviewGaps(&turn.Gaps, "", b.quorum.Topic, "", nil, nil)
		turn.Truncated = turn.Truncated || turn.Gaps.blocksAccept()
		stampMeshSeat(&turn.Seats[0], b.quorum, true)
		return
	}
	if len(in.Seats) < 2 {
		return
	}
	roles := make([]string, len(in.Seats))
	chair := in.Seats[0].Role
	for i, st := range in.Seats {
		roles[i] = st.Role
		if st.Role == "lead" {
			chair = st.Role
		}
	}
	turn.Quorum = newMeshQuorum(chair, turn.Prompt, roles)
	if peers != nil {
		turn.Quorum.ConvergeBatchID = peers.batch
	}
	stampReviewGaps(&turn.Gaps, "", turn.Quorum.Topic, "", nil, nil)
	turn.Truncated = turn.Truncated || turn.Gaps.blocksAccept()
	for i := range turn.Seats {
		stampMeshSeat(&turn.Seats[i], turn.Quorum, true)
	}
}

type acquiredPeer struct {
	idx      int
	seat     streamSeatReq
	execID   string
	model    studioModel
	mdl, eff string
}
type meshBatch struct {
	*convergenceQuorum
	index               int
	acquired            []acquiredPeer
	replies             []peerDispatchReply
	firstEsc, busyLimit bool
}

func (b *peerBridgeSession) checkWriteLease(targets []streamSeatReq, converge bool) (int, error) {
	if converge || len(targets) != 1 || !strings.HasPrefix(targets[0].Route, "cli:") ||
		!strings.HasPrefix(b.callerRoute, "cli:") || !b.callerOwnsWriteLock ||
		!b.app.studio.ownsMeshWrite(b.workDir, b.runID) {
		return 400, errors.New("ERR_DELEGATE_WRITE_FORBIDDEN")
	}
	if b.writeDelegated || b.writePoisoned || b.activeRunner() {
		return 409, errors.New("ERR_WRITE_LEASE_BUSY")
	}
	return 0, nil
}

func (b *peerBridgeSession) activeRunner() bool {
	if b.app.runner == nil {
		return false
	}
	r := b.app.runner
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.active {
		if normalizeWorktreeLockKey(p.Worktree) == normalizeWorktreeLockKey(b.workDir) {
			return true
		}
	}
	return false
}

func (b *peerBridgeSession) reserveSeats(batch *meshBatch, targets []streamSeatReq) {
	batch.replies = make([]peerDispatchReply, len(targets))
	for i, seat := range targets {
		m := b.byRoute[seat.Route]
		mdl := normalizeModelChoice(seat.Model, m.ActiveModel)
		eff := normalizeModelChoice(seat.Effort, m.DefaultEffort)
		id := fmt.Sprintf("%s:d%d:%s", b.runID, batch.index, seat.Role)
		if !b.app.studio.tryAcquireSeatRun(b.threadID, seat.Role, id) {
			batch.replies[i] = peerDispatchReply{Role: seat.Role, Label: m.Label, Model: mdl, Status: "busy", Error: "seat is currently busy with another active turn"}
			continue
		}
		batch.acquired = append(batch.acquired, acquiredPeer{i, seat, id, m, mdl, eff})
	}
}

func (b *peerBridgeSession) admitBatch(target, topic string, targets []streamSeatReq, formal, delegate bool) (*meshBatch, int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closing || b.callerCtx == nil || b.callerCtx.Err() != nil {
		return nil, 401, errors.New("peer bridge session closed")
	}
	if b.quorum != nil && !formal {
		return nil, 409, errors.New("blind review in progress")
	}
	if delegate {
		if code, err := b.checkWriteLease(targets, formal); err != nil {
			return nil, code, err
		}
	}
	roles := b.configuredRoles
	if target != "all" && target != "*" {
		roles = []string{b.callerRole, target}
	}
	if formal {
		if len(roles) < 2 {
			return nil, 400, errors.New("quorum_incomplete: configured_roles required")
		}
		if q := b.quorum; q != nil && (q.Topic != topic || !sameRoleSet(q.ExpectedRoles, roles)) {
			return nil, 409, errors.New("convergence topic and roster already frozen")
		}
	}
	if b.consecutiveBusy >= maxConsecutiveBusyPolls {
		return nil, 429, errors.New("ERR_PEER_BUSY_BACKOFF")
	}
	if b.acceptedCalls >= maxPeerCallsPerTurn {
		return nil, 429, errors.New("peer call budget exhausted")
	}
	batch := &meshBatch{convergenceQuorum: newMeshQuorum(b.callerRole, topic, roles), index: len(b.batches)}
	b.reserveSeats(batch, targets)
	n := len(batch.acquired)
	rollback := func() {
		for _, p := range batch.acquired {
			b.app.studio.releaseSeatRun(b.threadID, p.seat.Role, p.execID)
		}
	}
	if b.peerDispatches+n > maxPeerDispatchesPerTurn {
		rollback()
		return nil, 429, errors.New("peer dispatch budget exhausted")
	}
	if delegate && n > 0 {
		if !b.pauseRoot() {
			rollback()
			return nil, 409, errors.New("ERR_WRITE_LEASE_BUSY")
		}
		b.writeDelegated = true
	}
	b.consecutiveBusy++
	if n > 0 {
		b.consecutiveBusy = 0
	}
	batch.busyLimit = b.consecutiveBusy >= maxConsecutiveBusyPolls
	b.acceptedCalls++
	b.peerDispatches += n
	b.batches = append(b.batches, nil)
	if formal && b.quorum == nil {
		b.quorum = batch.convergenceQuorum
		b.convergeRequested = true
		batch.firstEsc = true
	}
	b.inflight.Add(1)
	return batch, 200, nil
}

func sameRoleSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, r := range a {
		if !slices.Contains(b, r) {
			return false
		}
	}
	return true
}

func (b *peerBridgeSession) returnWrite() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writeDelegated = false
	b.resumeRoot()
}

func (b *peerBridgeSession) setRootGroup(group *ownedGroup) {
	b.mu.Lock()
	b.rootGroup = group
	b.mu.Unlock()
}

func meshIncludesLead(th *studioThread, runID string) bool {
	for _, turn := range th.Turns {
		if runID != "" && turn.RunID == runID && turn.Quorum != nil {
			return slices.Contains(turn.Quorum.ExpectedRoles, "lead")
		}
	}
	return true
}
