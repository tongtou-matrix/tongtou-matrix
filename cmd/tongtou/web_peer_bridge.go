package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const peerCLIUsage = `usage: tongtou peer [--to all|lead|deputy_a|deputy_b|blade] "<message or neutral blind-review brief>"
Send a direct multi-directional message or independent blind-review brief from any active seat to teammate panes.`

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

	mu            sync.Mutex
	closing       bool
	acceptedCalls int
	priorByRole   map[string][]chatMessage
	seenClearSeq  map[string]uint64
	batches       [][]threadSeatTurn
	envelopes     []protocol.Envelope
	inflight      sync.WaitGroup
}

type peerDispatchReply struct {
	Role   string `json:"role"`
	Label  string `json:"label"`
	Model  string `json:"model"`
	Status string `json:"status"`
	Output string `json:"output"`
	Error  string `json:"error,omitempty"`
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
			guide := fmt.Sprintf(
				"\n【一窗三屏多向直通总线（在席队友：%s）】\n"+
					"1. 普通单人问答：你直接自然作答即可，不要打扰其他屏，也不要背诵席位分工口号。\n"+
					"2. 打招呼或跨席对话：直接执行 `%q peer \"<自然对话内容>\"`（单发某席加 `--to lead|deputy_a|deputy_b|blade`），对端分屏会实时亮起并将真实回复原路返回给你。\n"+
					"3. 你负责牵头或推进三人小组任务/审查：直接按一窗三屏工作流推进——① 先通过 `%q peer \"<不带自身倾向的无选项中立题面>\"` 让队友背靠背独立盲审取证；② 对比三方结论，如有分歧或漏项，同轮再次执行 `%q peer` 交叉质询核实直至阻塞分歧归零（绝不求同存异或向用户抛选择题）；③ 输出定盘结果或落地执行。",
				peersDesc, exe, exe, exe,
			)
			spec.System += guide
			spec.Prompt = fmt.Sprintf("[在席队友: %s | 跨屏直通命令: `%q peer \"...\"` (单人问答直接作答；打招呼或三人协作任务直接运行该命令联动队友)]\n%s",
				peersDesc, exe, spec.Prompt)
		} else {
			guide := fmt.Sprintf(
				"\n[1-Window 3-Pane Mesh Bus (Teammates: %s)]\n"+
					"- Solo Q&A: answer directly and naturally on your own.\n"+
					"- Greet/chat with peers or coordinate a 3-seat task/blind review: run `%q peer \"<message or neutral zero-spoiler brief>\"` (optional `--to <role>`). Teammate panes stream live and return replies directly to you.",
				peersDesc, exe,
			)
			spec.System += guide
			spec.Prompt = fmt.Sprintf("[Active teammates: %s | Mesh command: `%q peer \"...\"`]\n%s", peersDesc, exe, spec.Prompt)
		}
		return
	}
	spec.PeerTool = b.invokeNativeTool
	if b.locale == "zh-CN" {
		spec.System += fmt.Sprintf("\n【一窗三屏多向直通（在席队友：%s）】普通单人问题直接自然作答；当用户要求与队友打招呼、跨席对话或牵头联合盲审时，直接调用原生工具 `tongtou_peer`（可传 `to` 与无选项中立 `task`），对端分屏将实时亮起并将真实回复返回给你汇总。", peersDesc)
	} else {
		spec.System += fmt.Sprintf("\n[Mesh Bus (Teammates: %s)] Answer solo questions directly; to greet peers or dispatch a neutral blind review, invoke the `tongtou_peer` tool.", peersDesc)
	}
}

func (b *peerBridgeSession) invokeNativeTool(ctx context.Context, to, task string) (string, error) {
	replies, _, err := b.dispatchPeers(ctx, to, task)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	anyOK := false
	for _, r := range replies {
		fmt.Fprintf(&out, "=== [%s · %s (%s) · status=%s] ===\n", r.Role, r.Label, r.Model, r.Status)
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

func (a *webApp) lookupPeerBridge(provided string) *peerBridgeSession {
	if len(provided) != 64 {
		return nil
	}
	a.studio.mu.RLock()
	sess := a.studio.peerBridges[provided]
	a.studio.mu.RUnlock()
	return sess
}

var roleShortZHMap = map[string]string{
	"lead": "主写席", "deputy_a": "审席 A", "deputy_b": "审席 B", "blade": "第 4 屏",
}

func roleShortZH(role string) string {
	if s, ok := roleShortZHMap[role]; ok {
		return s
	}
	return role
}

func (sess *peerBridgeSession) dispatchPeers(reqCtx context.Context, rawTo, rawTask string) ([]peerDispatchReply, int, error) {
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

	var wg sync.WaitGroup
	for i, seat := range targets {
		i, seat := i, seat
		m := sess.byRoute[seat.Route]
		mdl := normalizeModelChoice(seat.Model, m.ActiveModel)
		eff := normalizeModelChoice(seat.Effort, m.DefaultEffort)
		execID := fmt.Sprintf("%s:d%d:%s", sess.runID, batchIdx, seat.Role)
		if !a.studio.tryAcquireSeatRun(sess.threadID, seat.Role, execID) {
			replies[i] = peerDispatchReply{
				Role: seat.Role, Label: m.Label, Model: mdl, Status: "busy",
				Error: "seat is currently busy with another active turn",
			}
			continue
		}
		acquiredAny = true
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

			peerCtx, cancelPeer := context.WithCancel(baseCtx)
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
			peerStopped := !a.studio.clearSeatCancel(execID, seat.Role) || peerCtx.Err() != nil || reqCtx.Err() != nil || baseCtx.Err() != nil
			elapsed := time.Since(started).Milliseconds()
			status, errMsg := "done", ""
			if peerStopped {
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
			replies[i] = peerDispatchReply{
				Role: seat.Role, Label: m.Label, Model: mdl, Status: status,
				Output: outBuf.String(), Error: errMsg,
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
			sess.sse.send("seat_done", map[string]any{"role": seat.Role, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "peer", "exec_id": execID})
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

func (a *webApp) servePeerDispatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if !loopbackHost(host) || len(r.Header.Values("Origin")) > 0 {
		http.Error(w, "loopback CLI bridge only", http.StatusForbidden)
		return
	}
	sess := a.lookupPeerBridge(strings.TrimSpace(r.Header.Get("X-Tongtou-Peer-Token")))
	if sess == nil {
		http.Error(w, "expired or invalid peer bridge token", http.StatusUnauthorized)
		return
	}
	var in struct {
		To   string `json:"to"`
		Task string `json:"task"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	replies, code, derr := sess.dispatchPeers(r.Context(), in.To, in.Task)
	if derr != nil {
		http.Error(w, derr.Error(), code)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "replies": replies})
}
