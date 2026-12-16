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

const peerCLIUsage = `usage: tongtou peer [--to all|lead|deputy_a|deputy_b|blade] [--converge] "<message or neutral blind-review brief>"
Send a direct multi-directional message or independent blind-review brief from any active seat to teammate panes (--converge escalates to 5-step cross-exam & unanimous sign-off).`

const maxPeerCallsPerTurn = 4

type peerBridgeSession struct {
	app         *webApp
	secret      string
	callerRole  string
	callerRoute string
	callerLabel string
	callerCtx   context.Context
	sse         *sseWriter
	threadID    string
	runID       string
	locale      string
	workDir     string
	peerSeats   []streamSeatReq
	byRoute     map[string]studioModel
	closeOnce   sync.Once

	mu                sync.Mutex
	closing           bool
	convergeRequested bool
	acceptedCalls     int
	callerExecID  string
	onCallerTrace func(string)
	priorByRole   map[string][]chatMessage
	seenClearSeq  map[string]uint64
	batches       [][]threadSeatTurn
	envelopes     []protocol.Envelope
	inflight      sync.WaitGroup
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
	if a.listenAddr == "" || len(in.Seats) != 1 || len(in.PeerSeats) == 0 {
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
		clonedPrior[r] = append([]chatMessage(nil), hist...)
	}
	var initSeq map[string]uint64
	if len(initClearSeq) > 0 && initClearSeq[0] != nil {
		initSeq = maps.Clone(initClearSeq[0])
	} else {
		initSeq = a.studio.snapshotClearSeqs(threadID)
	}
	sess := &peerBridgeSession{
		app:          a,
		secret:       secret,
		callerRole:   caller.Role,
		callerRoute:  caller.Route,
		callerLabel:  cLabel,
		callerCtx:    callerCtx,
		sse:          sse,
		threadID:     threadID,
		runID:        runID,
		locale:       locale,
		workDir:      workDir,
		peerSeats:    filteredPeers,
		byRoute:      maps.Clone(byRoute),
		priorByRole:  clonedPrior,
		seenClearSeq: initSeq,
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

func (b *peerBridgeSession) augmentLeadSpec(listenAddr string, spec *seatExecSpec) {
	if b == nil || spec == nil || spec.Role != b.callerRole {
		return
	}
	// In read_only mode, all CLI seats strictly disable shell execution (HTTP API/Sub seats continue using native function tools).
	if spec.Permission != "workspace" && strings.HasPrefix(spec.Route, "cli:") {
		return
	}
	var peerNames []string
	for _, p := range b.peerSeats {
		m := b.byRoute[p.Route]
		mdl := normalizeModelChoice(p.Model, m.ActiveModel)
		peerNames = append(peerNames, fmt.Sprintf("%s %s (%s · %s)", roleShortZH(p.Role), p.Role, m.Label, mdl))
	}
	peersDesc := strings.Join(peerNames, ", ")
	if strings.HasPrefix(spec.Route, "cli:") {
		exe := selfBinaryPath()
		spec.ExtraEnv = append(spec.ExtraEnv,
			"TONGTOU_PEER_URL=http://"+listenAddr,
			"TONGTOU_PEER_CAP="+b.secret,
		)
		if b.locale == "zh-CN" {
			spec.System += fmt.Sprintf(
				"\n【多屏协同环境】当前工作台同在席队友：%s。日常寒暄或单轮征询使用 `%q peer \"<中立题面或消息>\"`（可选 `--to <role>`）；正式三席独立盲审、方案评审或一致性定盘使用 `%q peer --converge \"<中立题面>\"`（将自动触发服务端强制执行的交叉质询、最多 3 轮有界续商与口径 A `sha256_16` 全票签批收口）。",
				peersDesc, exe, exe,
			)
		} else {
			spec.System += fmt.Sprintf(
				"\n[Multi-Pane Workbench] Active teammate panes: %s. For quick consultation or greetings use `%q peer \"<neutral question>\"` (optional `--to <role>`); for formal 3-seat blind review, planning, or consensus decisions use `%q peer --converge \"<neutral task>\"` (automatically triggers Go-enforced cross-exam, up to 3-round reconciliation, and Caliber-A `sha256_16` unanimous sign-off).",
				peersDesc, exe, exe,
			)
		}
		return
	}
	spec.PeerTool = b.invokeNativeTool
	if b.locale == "zh-CN" {
		spec.System += fmt.Sprintf("\n【多屏协同环境】当前工作台同在席队友：%s。日常寒暄或单轮征询可调用工具 `tongtou_peer`（参数 `to`、`task`）；正式三席独立盲审、方案评审或一致性定盘请附加 `converge: true`（将自动触发服务端强制执行的交叉质询、最多 3 轮有界续商与口径 A `sha256_16` 全票签批收口）。", peersDesc)
	} else {
		spec.System += fmt.Sprintf("\n[Mesh Bus] Active teammate panes: %s. For quick consultation or greetings call `tongtou_peer` (`to`, `task`); for formal 3-seat blind review, planning, or consensus decisions pass `converge: true` (automatically triggers Go-enforced cross-exam, up to 3-round reconciliation, and Caliber-A `sha256_16` unanimous sign-off).", peersDesc)
	}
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

	sess.mu.Lock()
	baseCtx := sess.callerCtx
	if sess.closing || baseCtx == nil || baseCtx.Err() != nil {
		sess.mu.Unlock()
		return nil, http.StatusUnauthorized, errors.New("peer bridge session closed")
	}
	if sess.acceptedCalls >= maxPeerCallsPerTurn {
		sess.mu.Unlock()
		return nil, http.StatusTooManyRequests, fmt.Errorf("max %d peer dispatches per turn reached", maxPeerCallsPerTurn)
	}
	sess.acceptedCalls++
	batchIdx := len(sess.batches)
	sess.batches = append(sess.batches, nil)
	sess.inflight.Add(1)
	sess.mu.Unlock()
	defer sess.inflight.Done()

	if reqCtx == nil {
		reqCtx = baseCtx
	}
	a := sess.app
	fromRole := sess.callerRole
	if fromRole == "" {
		fromRole = "lead"
	}
	cleanTask := a.studio.scrubLocalText(strings.TrimSpace(rawTask))
	senderTag := roleShortZH(fromRole)
	if sess.callerLabel != "" {
		senderTag += " · " + sess.callerLabel
	}
	displayBubble := fmt.Sprintf("[%s → 本席] %s", senderTag, cleanTask)
	peerWrapper := fmt.Sprintf("[来自 %s (%s) 的跨席直通消息]\n%s", senderTag, fromRole, cleanTask)

	replies := make([]peerDispatchReply, len(targets))
	recorded := make([]*threadSeatTurn, len(targets))
	var localEnvs []protocol.Envelope
	var envMu sync.Mutex
	acquiredAny := false

	type acquiredPeer struct {
		idx    int
		seat   streamSeatReq
		execID string
		model  studioModel
		mdl    string
		eff    string
	}
	var acquired []acquiredPeer
	var acquiredRoles []string
	for i, seat := range targets {
		m := sess.byRoute[seat.Route]
		mdl := normalizeModelChoice(seat.Model, m.ActiveModel)
		eff := normalizeModelChoice(seat.Effort, m.DefaultEffort)
		execID := fmt.Sprintf("%s:d%d:%s", sess.runID, batchIdx, seat.Role)
		if !a.studio.tryAcquireSeatRun(sess.threadID, seat.Role, execID) {
			replies[i] = peerDispatchReply{
				Role: seat.Role, Label: m.Label, Model: mdl, Status: "busy",
				Error: "seat is currently busy with another active turn",
			}
			sess.emitCallerTrace(formatPeerBusyLine(sess.locale, seat.Role))
			continue
		}
		acquiredAny = true
		acquired = append(acquired, acquiredPeer{idx: i, seat: seat, execID: execID, model: m, mdl: mdl, eff: eff})
		acquiredRoles = append(acquiredRoles, seat.Role)
	}
	if len(acquiredRoles) > 0 {
		if converge {
			sess.mu.Lock()
			firstEsc := !sess.convergeRequested
			sess.convergeRequested = true
			sess.mu.Unlock()
			if firstEsc {
				sess.emitCallerTrace(formatPeerConvergeEscalationLine(sess.locale))
			}
		}
		sess.emitCallerTrace(formatPeerDispatchStartLine(sess.locale, acquiredRoles))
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
			stopForward := context.AfterFunc(reqCtx, cancelPeer)
			a.studio.registerSeatCancel(execID, seat.Role, cancelPeer)
			cancelCleared := false
			defer func() {
				stopForward()
				cancelPeer()
				if !cancelCleared {
					a.studio.clearSeatCancel(execID, seat.Role)
				}
			}()

			started := time.Now()
			sess.sse.send("seat_start", map[string]any{
				"role": seat.Role, "route": seat.Route, "label": m.Label,
				"model": mdl, "effort": eff, "phase": "peer",
				"permission": "read_only", "prompt": displayBubble, "exec_id": execID,
			})
			var outBuf, reasonBuf strings.Builder
			reportedTokens, reportedCached, reportedHasCached := 0, 0, false
			err := a.execSeatStream(peerCtx, seatExecSpec{
				ThreadID: sess.threadID,
				Role:     seat.Role,
				Route:    seat.Route,
				Model:    mdl,
				Effort:   eff,
				OnUsage: func(u seatUsage) {
					applySeatUsage(&reportedTokens, &reportedCached, &reportedHasCached, u)
				},
				System:     roleSystemPromptForSeat(seat.Role, seat.Route, "trio", "read_only", sess.locale, true),
				Prompt:     peerWrapper,
				History:    seatHist,
				Permission: "read_only",
				WorkDir:    sess.workDir,
				Locale:     sess.locale,
			}, func(chunk string, reasoning bool) {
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
			userStoppedSeat := !a.studio.clearSeatCancel(execID, seat.Role)
			parentUserStopped := errors.Is(baseCtx.Err(), context.Canceled)
			timedOut := errors.Is(err, context.DeadlineExceeded) ||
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
				status, errMsg = "error", redact.RedactCrashText(err.Error())
			}
			turnRec := threadSeatTurn{
				Role: seat.Role, Route: seat.Route, Label: m.Label, Model: mdl, Effort: eff,
				Provider: m.Provider, Prompt: displayBubble, Status: status, Reasoning: reasonBuf.String(),
				Output: outBuf.String(), Error: errMsg, ElapsedMS: elapsed,
				Tokens: reportedTokens, CachedTokens: reportedCached, HasCachedTokens: reportedHasCached, ClearEpoch: curClearSeq,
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
			sess.sse.send("seat_done", donePayload)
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
	if !acquiredAny && sess.acceptedCalls > 0 {
		sess.acceptedCalls--
	}
	sess.batches[batchIdx] = batchTurns
	sess.envelopes = append(sess.envelopes, localEnvs...)
	sess.mu.Unlock()
	return replies, http.StatusOK, nil
}
