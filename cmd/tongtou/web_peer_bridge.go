package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const peerCLIUsage = `usage: tongtou peer [--to all|lead|deputy_a|deputy_b|blade] [--delegate-write] [--converge] "<message or neutral blind-review brief>"
Terminal: tongtou peer --to <role> [--wait-reply] [--timeout <duration>] "<message>"
Send a direct multi-directional message or independent blind-review brief from any active seat to teammate panes (--converge escalates to 5-step cross-exam & unanimous sign-off).`

const maxPeerCallsPerTurn = 4

type peerBridgeSession struct {
	configuredRoles                                    []string
	callerOwnsWriteLock, writeDelegated, writePoisoned bool
	rootGroup                                          *ownedGroup
	peerDispatches, consecutiveBusy                    int
	quorum                                             *convergenceQuorum
	app                                                *webApp
	secret                                             string
	callerRole                                         string
	callerRoute                                        string
	callerLabel                                        string
	callerCtx                                          context.Context
	sse                                                *sseWriter
	threadID                                           string
	runID                                              string
	locale                                             string
	workDir                                            string
	peerSeats                                          []streamSeatReq
	byRoute                                            map[string]studioModel
	closeOnce                                          sync.Once

	mu                sync.Mutex
	closing           bool
	convergeRequested bool
	acceptedCalls     int
	callerExecID      string
	onCallerTrace     func(string)
	priorByRole       map[string][]chatMessage
	seenClearSeq      map[string]uint64
	batches           [][]threadSeatTurn
	envelopes         []protocol.Envelope
	inflight          sync.WaitGroup
}

type peerDispatchReply struct {
	Role       string `json:"role"`
	Label      string `json:"label"`
	Model      string `json:"model"`
	Status     string `json:"status"`
	VoteStatus string `json:"vote_status,omitempty"`
	Output     string `json:"output"`
	Error      string `json:"error,omitempty"`
}

func peerQuickConsultVoteLabel(locale string) string {
	if locale == "zh-CN" {
		return "未表决"
	}
	return "Unvoted"
}

func (a *webApp) maybeOpenLeadPeerBridge(
	callerCtx context.Context,
	sse *sseWriter,
	threadID, runID, locale, workDir string,
	in streamRequest,
	byRoute map[string]studioModel,
	priorByRole map[string][]chatMessage,
	initClearSeq ...map[string]uint64,
) *peerBridgeSession {
	if in.Mode == "solo" || a.listenAddr == "" || len(in.Seats) != 1 || len(in.PeerSeats) == 0 {
		return nil
	}
	caller := in.Seats[0]
	var filteredPeers []streamSeatReq
	seenPeer := map[string]bool{caller.Role: true}
	for _, p := range in.PeerSeats {
		if validSeatRoleSet[p.Role] && !seenPeer[p.Role] {
			seenPeer[p.Role] = true
			filteredPeers = append(filteredPeers, p)
		}
	}
	if len(filteredPeers) == 0 {
		return nil
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil
	}
	secret := hex.EncodeToString(raw[:])
	cm := byRoute[caller.Route]
	cLabel := cm.Label
	if cLabel == "" {
		cLabel = caller.Route
	}
	clonedPrior := make(map[string][]chatMessage, len(priorByRole))
	for r, hist := range priorByRole {
		if strings.HasSuffix(r, "#peer") {
			clonedPrior[strings.TrimSuffix(r, "#peer")] = append([]chatMessage(nil), hist...)
		}
	}
	var initSeq map[string]uint64
	if len(initClearSeq) > 0 && initClearSeq[0] != nil {
		initSeq = maps.Clone(initClearSeq[0])
	} else {
		initSeq = a.studio.snapshotClearSeqs(threadID)
	}
	sess := &peerBridgeSession{
		app:                 a,
		configuredRoles:     append([]string(nil), in.ConfiguredRoles...),
		callerOwnsWriteLock: strings.HasPrefix(caller.Route, "cli:") && in.Permission == "workspace" && a.studio.ownsMeshWrite(workDir, runID),
		secret:              secret,
		callerRole:          caller.Role,
		callerRoute:         caller.Route,
		callerLabel:         cLabel,
		callerCtx:           b02Request(callerCtx, "stream", threadID, in.CommandID, in),
		sse:                 sse,
		threadID:            threadID,
		runID:               runID,
		locale:              locale,
		workDir:             workDir,
		peerSeats:           filteredPeers,
		byRoute:             maps.Clone(byRoute),
		priorByRole:         clonedPrior,
		seenClearSeq:        initSeq,
	}
	a.studio.mu.Lock()
	if a.studio.peerBridges == nil {
		a.studio.peerBridges = make(map[string]*peerBridgeSession)
	}
	a.studio.peerBridges[secret] = sess
	a.studio.mu.Unlock()
	return sess
}

func (a *webApp) closeLeadPeerBridge(sess *peerBridgeSession) {
	if sess == nil || sess.secret == "" {
		return
	}
	sess.closeOnce.Do(func() {
		a.studio.mu.Lock()
		delete(a.studio.peerBridges, sess.secret)
		a.studio.mu.Unlock()

		sess.mu.Lock()
		sess.closing = true
		sess.mu.Unlock()

		sess.inflight.Wait()
	})
}

func (b *peerBridgeSession) invokeNativeTool(ctx context.Context, to, task string, converge bool) (string, error) {
	replies, _, err := b.dispatchPeers(ctx, to, task, converge)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	anyOK := false
	for _, r := range replies {
		if r.VoteStatus != "" {
			fmt.Fprintf(&out, "=== [%s · %s (%s) · status=%s · %s] ===\n", r.Role, r.Label, r.Model, r.Status, r.VoteStatus)
		} else {
			fmt.Fprintf(&out, "=== [%s · %s (%s) · status=%s] ===\n", r.Role, r.Label, r.Model, r.Status)
		}
		if r.Status == "done" {
			anyOK = true
		}
		if r.Error != "" {
			fmt.Fprintf(&out, "ERROR: %s\n\n", r.Error)
		} else {
			fmt.Fprintf(&out, "%s\n\n", strings.TrimSpace(r.Output))
		}
	}
	if !anyOK {
		return "", fmt.Errorf("peer dispatch did not complete: %s", strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

func (b *peerBridgeSession) mergeIntoTurn(results []threadSeatTurn, envs []protocol.Envelope) ([]threadSeatTurn, []protocol.Envelope) {
	if b == nil {
		return results, envs
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, batch := range b.batches {
		if len(batch) > 0 {
			results = append(results, batch...)
		}
	}
	if len(b.envelopes) > 0 {
		envs = append(envs, b.envelopes...)
	}
	return results, envs
}

func (sess *peerBridgeSession) dispatchPeers(reqCtx context.Context, rawTo, rawTask string, convergeOpt ...bool) ([]peerDispatchReply, int, error) {
	converge := len(convergeOpt) > 0 && convergeOpt[0]
	if sess == nil {
		return nil, http.StatusUnauthorized, errors.New("expired or invalid peer bridge token")
	}
	if strings.TrimSpace(rawTask) == "" {
		return nil, http.StatusBadRequest, errors.New("task required")
	}
	delegate := len(convergeOpt) > 1 && convergeOpt[1]
	if delegate && !validSeatRoleSet[rawTo] {
		return nil, 400, errors.New("ERR_DELEGATE_WRITE_REQUIRES_EXPLICIT_ROLE")
	}
	target := strings.ToLower(strings.TrimSpace(rawTo))
	if target == "" {
		target = "all"
	}
	var targets []streamSeatReq
	for _, p := range sess.peerSeats {
		if target == "all" || target == "*" || p.Role == target {
			targets = append(targets, p)
		}
	}
	if len(targets) == 0 {
		return nil, http.StatusBadRequest, errors.New("no matching peer seat active")
	}

	cleanTask := sess.scrubMeshText(strings.TrimSpace(rawTask))
	batch, code, err := sess.admitBatch(target, cleanTask, targets, converge, delegate)
	if err != nil {
		return nil, code, err
	}
	defer sess.inflight.Done()
	baseCtx := sess.callerCtx
	perm := "read_only"
	var lease *peerBridgeSession
	if delegate && len(batch.acquired) > 0 {
		perm = "workspace"
		lease = sess
		defer sess.returnWrite()
	}
	if reqCtx == nil {
		reqCtx = baseCtx
	}
	a := sess.app
	var peers *peerRound
	if converge {
		peers = a.newPeerRound(sess.threadID, sess.runID, batch.ConvergeBatchID, batch.ExpectedRoles)
	}
	fromRole := sess.callerRole
	if fromRole == "" {
		fromRole = "lead"
	}

	senderTag := roleShortZH(fromRole)
	if sess.callerLabel != "" {
		senderTag += " · " + sess.callerLabel
	}
	displayBubble := fmt.Sprintf("[%s → 本席] %s", senderTag, cleanTask)
	peerWrapper := fmt.Sprintf("[来自 %s (%s) 的跨席直通消息]\n%s", senderTag, fromRole, cleanTask)

	replies := batch.replies
	recorded := make([]*threadSeatTurn, len(targets))
	var localEnvs []protocol.Envelope
	var envMu sync.Mutex
	acquired := batch.acquired
	var roles []string
	for _, p := range acquired {
		roles = append(roles, p.seat.Role)
	}
	for i, r := range replies {
		if r.Status == "busy" {
			sess.emitCallerTrace(formatPeerBusyLine(sess.locale, r.Role))
			if batch.busyLimit {
				replies[i].Error += "; stop retrying this turn"
			}
		}
	}
	if batch.firstEsc {
		sess.emitCallerTrace(formatPeerConvergeEscalationLine(sess.locale))
	}
	if len(roles) > 0 {
		sess.emitCallerTrace(formatPeerDispatchStartLine(sess.locale, roles))
	}

	var wg sync.WaitGroup
	for _, ap := range acquired {
		i, seat, execID, m, mdl, eff := ap.idx, ap.seat, ap.execID, ap.model, ap.mdl, ap.eff
		if bEnv, ok := mintBusEnvelope(sess.runID, "peer-dispatch", fromRole, seat.Role, "handoff", cleanTask); ok {
			envMu.Lock()
			localEnvs = append(localEnvs, bEnv)
			envMu.Unlock()
			sess.sse.send("envelope", bEnv)
		}
		curClearSeq := a.studio.seatClearSeq(sess.threadID, seat.Role)
		sess.mu.Lock()
		if sess.seenClearSeq == nil {
			sess.seenClearSeq = make(map[string]uint64)
		}
		if curClearSeq > sess.seenClearSeq[seat.Role] {
			sess.priorByRole[seat.Role] = nil
			sess.seenClearSeq[seat.Role] = curClearSeq
		}
		seatHist := append([]chatMessage(nil), sess.priorByRole[seat.Role]...)
		sess.mu.Unlock()

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer a.studio.releaseSeatRun(sess.threadID, seat.Role, execID)

			peerCtx, cancelPeer := context.WithTimeout(baseCtx, peerDispatchTimeout)
			peerCtx, disconnect := context.WithCancelCause(peerCtx)
			defer disconnect(nil)
			stopForward := context.AfterFunc(reqCtx, func() { disconnect(context.DeadlineExceeded) })
			peerCtx = b02Request(peerCtx, "peer", sess.threadID, "", []any{b02ScopeOf(baseCtx).id, fromRole, seat.Role, cleanTask, converge, delegate})
			peerCtx, closeControl := a.beginSeat(peerCtx, sess.runID, execID, seat.Role, seat.Route)
			defer closeControl()
			cancelCleared := false
			defer func() {
				stopForward()
				cancelPeer()
				if !cancelCleared {
					a.studio.clearSeatCancel(execID, seat.Role)
				}
			}()

			started := time.Now()
			strength := streamEffort(seat.Route, mdl, eff)
			process := sess.sse.startSeat(a.studio, peers != nil, map[string]any{
				"role": seat.Role, "route": seat.Route, "label": m.Label,
				"model": mdl, "effort": eff, "requested_effort": strength.RequestedEffort, "effective_effort": strength.EffectiveEffort, "effort_note": strength.EffortNote, "phase": "peer",
				"permission": perm, "prompt": displayBubble, "exec_id": execID,
			})
			var outBuf, reasonBuf strings.Builder
			reportedTokens, reportedCached, reportedHasCached := 0, 0, false
			var continuations int
			err := a.execMeshStream(peerCtx, seatExecSpec{
				peerContinuations: &continuations,
				PureCollab:        sess.sse.pureCollab, Process: process,
				peerRound: peers,
				ThreadID:  sess.threadID, PeerChild: true, writeLease: lease,
				Role:   seat.Role,
				Route:  seat.Route,
				Model:  mdl,
				Effort: eff,
				OnUsage: func(u seatUsage) {
					applySeatUsage(&reportedTokens, &reportedCached, &reportedHasCached, u)
				},
				System:     roleSystemPromptForSeat(seat.Role, seat.Route, "trio", perm, sess.locale, true),
				Prompt:     peerWrapper,
				History:    seatHist,
				Permission: perm,
				WorkDir:    sess.workDir,
				Locale:     sess.locale,
			}, sess, func(chunk string, reasoning bool) {
				const maxBytes = 2 << 20
				if reasoning {
					if reasonBuf.Len() < maxBytes {
						reasonBuf.WriteString(chunk)
					}
				} else if outBuf.Len() < maxBytes {
					outBuf.WriteString(chunk)
				}
				sess.sse.send("delta", map[string]any{"role": seat.Role, "chunk": chunk, "reasoning": reasoning, "phase": "peer", "exec_id": execID})
			})
			cancelCleared = true
			userStoppedSeat := !a.endSeat(peerCtx, err)
			parentUserStopped := errors.Is(baseCtx.Err(), context.Canceled)
			timedOut := errors.Is(context.Cause(peerCtx), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) ||
				errors.Is(peerCtx.Err(), context.DeadlineExceeded) ||
				errors.Is(reqCtx.Err(), context.DeadlineExceeded) ||
				errors.Is(baseCtx.Err(), context.DeadlineExceeded)
			reqDropped := !userStoppedSeat && !parentUserStopped && reqCtx.Err() != nil
			elapsed := time.Since(started).Milliseconds()
			status, errMsg := "done", ""
			if timedOut || reqDropped {
				status, errMsg = "error", peerTimeoutErrorMessage(sess.locale)
			} else if userStoppedSeat || parentUserStopped {
				status = "stopped"
			} else if err != nil {
				status, errMsg = "error", redact.RedactCrashText(sess.scrubMeshText(err.Error()))
			}
			turnRec := threadSeatTurn{effortReceipt: strength,
				PeerContinuations: continuations,
				Role:              seat.Role, Route: seat.Route, Label: m.Label, Model: mdl, Effort: eff,
				Provider: effectiveSeatProvider(m, mdl), Prompt: displayBubble, Status: status, Reasoning: reasonBuf.String(),
				Output: outBuf.String(), Error: errMsg, ElapsedMS: elapsed,
				Tokens: reportedTokens, CachedTokens: reportedCached, HasCachedTokens: reportedHasCached, ClearEpoch: curClearSeq,
			}
			stampMeshSeat(&turnRec, batch.convergenceQuorum, converge)
			if delegate {
				turnRec.Phase = "delegate_write"
			}
			recorded[i] = &turnRec
			voteLabel := ""
			if !converge {
				voteLabel = peerQuickConsultVoteLabel(sess.locale)
			}
			replies[i] = peerDispatchReply{
				Role: seat.Role, Label: m.Label, Model: mdl, Status: status,
				VoteStatus: voteLabel, Output: outBuf.String(), Error: errMsg,
			}
			if status == "done" && outBuf.Len() > 0 {
				afterClearSeq := a.studio.seatClearSeq(sess.threadID, seat.Role)
				sess.mu.Lock()
				if afterClearSeq == curClearSeq {
					sess.priorByRole[seat.Role] = append(sess.priorByRole[seat.Role],
						chatMessage{Role: "user", Content: displayBubble},
						chatMessage{Role: "assistant", Content: outBuf.String()},
					)
				} else {
					sess.priorByRole[seat.Role] = nil
					sess.seenClearSeq[seat.Role] = afterClearSeq
				}
				sess.mu.Unlock()
				if rEnv, ok := mintBusEnvelope(sess.runID, "peer-reply", seat.Role, fromRole, "critique", outBuf.String()); ok {
					envMu.Lock()
					localEnvs = append(localEnvs, rEnv)
					envMu.Unlock()
					sess.sse.send("envelope", rEnv)
				}
			}
			donePayload := map[string]any{"role": seat.Role, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "peer", "exec_id": execID}
			if voteLabel != "" {
				donePayload["vote_status"] = voteLabel
			}
			sess.sse.seatDone(peerCtx, donePayload)
			sess.emitCallerTrace(formatPeerResultLine(sess.locale, seat.Role, status, errMsg, timedOut || reqDropped, elapsed))
		}()
	}
	wg.Wait()

	var batchTurns []threadSeatTurn
	for _, tr := range recorded {
		if tr != nil {
			batchTurns = append(batchTurns, *tr)
		}
	}
	sess.mu.Lock()
	sess.batches[batch.index] = batchTurns
	sess.envelopes = append(sess.envelopes, localEnvs...)
	sess.mu.Unlock()
	if converge {
		// The initiating seat is also a blind author. Only the host keeps
		// the draft and raw diagnostics until the formal batch is claimed.
		for i := range replies {
			replies[i].Output = "Blind draft withheld until cross-exam."
			if replies[i].Error != "" {
				replies[i].Error = "Blind draft unavailable."
			}
		}
	}
	return replies, http.StatusOK, nil
}

func (b *peerBridgeSession) scrubMeshText(s string) string {
	if b != nil && b.secret != "" {
		s = strings.ReplaceAll(s, b.secret, "[REDACTED]")
	}
	return b.app.studio.scrubLocalText(s)
}

// Buffer only a possible prefix of the capability, independently for
// reasoning and answer deltas. Never publish a partial capability.
func (a *webApp) execMeshStream(ctx context.Context, spec seatExecSpec, b *peerBridgeSession, emit deltaFunc) error {
	if b == nil || b.secret == "" {
		return a.execSeatStream(ctx, spec, emit)
	}
	pending := map[bool]string{}
	err := a.execSeatStream(ctx, spec, func(chunk string, reason bool) {
		text := strings.ReplaceAll(pending[reason]+chunk, b.secret, "[REDACTED]")
		n := min(len(text), len(b.secret)-1)
		for n > 0 && !strings.HasSuffix(text, b.secret[:n]) {
			n--
		}
		pending[reason] = text[len(text)-n:]
		if n < len(text) {
			emit(b.scrubMeshText(text[:len(text)-n]), reason)
		}
	})
	for _, reason := range []bool{true, false} {
		if pending[reason] != "" {
			emit(b.scrubMeshText(pending[reason]), reason)
		}
	}
	return err
}
