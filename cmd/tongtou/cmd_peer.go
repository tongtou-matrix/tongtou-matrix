package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func runPeerCLI(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, peerCLIUsage)
		return nil
	}
	if os.Getenv("TONGTOU_PEER_URL") == "" && os.Getenv("TONGTOU_PEER_CAP") == "" {
		return runTerminalPeer(args)
	}
	var delegate bool
	to, bodyText, converge, err := parsePeerCLIArgs(args, &delegate)
	if err != nil {
		return err
	}
	if err := validateLosslessReviewItem("peer dispatch task", bodyText, maxLosslessReviewItemBytes); err != nil {
		return err
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("TONGTOU_PEER_URL")), "/")
	tok := strings.TrimSpace(os.Getenv("TONGTOU_PEER_CAP"))
	if baseURL == "" || len(tok) != 64 {
		return errors.New("tongtou peer requires an active Web multi-pane session")
	}
	payload, _ := json.Marshal(peerBridgeReq{To: to, Task: bodyText, Converge: converge, DelegateWrite: delegate})
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: peerDispatchTimeout + 30*time.Second}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/peer/dispatch", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tongtou-Peer-Token", tok)
	replies, err := b02PeerDispatch(client, req, to, payload)
	if err != nil {
		return err
	}
	for _, r := range replies {
		if r.VoteStatus != "" {
			fmt.Fprintf(os.Stdout, "=== [%s · %s (%s) · status=%s · %s] ===\n", r.Role, r.Label, r.Model, r.Status, r.VoteStatus)
		} else {
			fmt.Fprintf(os.Stdout, "=== [%s · %s (%s) · status=%s] ===\n", r.Role, r.Label, r.Model, r.Status)
		}
		if r.Error != "" {
			fmt.Fprintf(os.Stdout, "ERROR: %s\n\n", r.Error)
		} else {
			fmt.Fprintf(os.Stdout, "%s\n\n", strings.TrimSpace(r.Output))
		}
	}
	return nil
}

func collectValidTurnSeats(th *studioThread, target *threadTurn) []threadSeatTurn {
	if th == nil || target == nil {
		return nil
	}
	targetIdx := -1
	for i := len(th.Turns) - 1; i >= 0; i-- {
		if (target.RunID != "" && th.Turns[i].RunID == target.RunID) || (target.ID != "" && th.Turns[i].ID == target.ID) {
			targetIdx = i
			break
		}
	}
	var out []threadSeatTurn
	for _, st := range target.Seats {
		clearCut := 0
		if th.ClearedTurnIdx != nil {
			clearCut = th.ClearedTurnIdx[st.Role]
		}
		if st.Status == "done" && strings.TrimSpace(st.Output) != "" && st.ClearEpoch >= th.ClearSeq[st.Role] && (targetIdx < 0 || targetIdx >= clearCut) {
			out = append(out, st)
		}
	}
	return consolidateSeatsByRole(out)
}

var errTargetNotFound = errors.New("target thread or turn not found")

func (s *studioState) updateTurnAndSaveLocked(threadID, runID string, mutate func(*threadTurn) bool) error {
	for idx, orig := range s.threads {
		if threadID != "" && orig.ID != threadID {
			continue
		}
		for i := len(orig.Turns) - 1; i >= 0; i-- {
			if runID != "" && orig.Turns[i].RunID != runID {
				continue
			}
			thCopy := *orig
			thCopy.Turns = append([]threadTurn(nil), orig.Turns...)
			if !mutate(&thCopy.Turns[i]) {
				return nil
			}
			thCopy.UpdatedAt = time.Now().UTC()
			next := promoteThreadToFront(s.threads, idx, &thCopy)
			return s.saveThreadsCandidateLockedWithTarget(next, orig.ID, thCopy.Turns[i].RunID)
		}
	}
	if threadID != "" || runID != "" {
		return errTargetNotFound
	}
	return nil
}

func slimConvergeSeat(st threadSeatTurn) threadSeatTurn {
	outDigest := ""
	if strings.TrimSpace(st.Output) != "" {
		outDigest = "sha256:" + digestHex([]byte(st.Output))[:16]
	}
	return threadSeatTurn{
		Role:       st.Role,
		Route:      st.Route,
		Label:      st.Label,
		Model:      st.Model,
		Effort:     st.Effort,
		Provider:   st.Provider,
		Status:     st.Status,
		Output:     outDigest,
		ClearEpoch: st.ClearEpoch,
	}
}

func (s *studioState) commitConvergenceOutcome(
	threadID, runID, synthesis, sha16 string,
	seats []threadSeatTurn,
	votes []seatVoteRecord,
	execConfirmed bool,
	activeRun ...context.Context,
) (bool, threadLifecycle, error) {
	slim := make([]threadSeatTurn, len(seats))
	for i, st := range seats {
		slim[i] = s.sanitizeSeatTurn(slimConvergeSeat(st))
	}
	votesCopy := append([]seatVoteRecord(nil), votes...)
	s.mu.Lock()
	defer s.mu.Unlock()
	for idx, orig := range s.threads {
		if orig.ID != threadID {
			continue
		}
		thCopy := *orig
		thCopy.CLISessions = maps.Clone(orig.CLISessions)
		thCopy.ClearedTurnIdx = maps.Clone(orig.ClearedTurnIdx)
		thCopy.ResetMarkers = cloneResetMarkers(orig.ResetMarkers)
		thCopy.ClearSeq = maps.Clone(orig.ClearSeq)
		s.syncThreadClearSeqLocked(&thCopy)
		thCopy.Lifecycle = cloneLifecycle(orig.Lifecycle)
		thCopy.Turns = append([]threadTurn(nil), orig.Turns...)
		found := false
		converged := false
		wasAlreadyConverged := false
		for i := range thCopy.Turns {
			if thCopy.Turns[i].RunID == runID {
				found = true
				wasAlreadyConverged = thCopy.Turns[i].Converged
				// A seat may have been cleared while its vote was in flight.
				// Reconcile inside the same lock that publishes closure.
				if len(activeRun) > 0 && !wasAlreadyConverged {
					for _, st := range seats {
						autoReset := thCopy.Turns[i].Resign != nil && autoClosedDraft(&thCopy, runID, st)
						if (st.ClearEpoch != thCopy.ClearSeq[st.Role] && !autoReset) || activeRun[0].Err() != nil {
							execConfirmed = false
						}
					}
				}
				if synthesis != thCopy.Turns[i].Synthesis || sha16 != thCopy.Turns[i].SynthesisSHA16 {
					return false, *newDefaultLifecycle(), errors.New("convergence synthesis changed before commit")
				}
				thCopy.Turns[i].ConvergeSeats = slim
				thCopy.Turns[i].Votes = votesCopy
				thCopy.Turns[i].Converged = false
				if validateConvergenceTurnPayloads(reviewTask(thCopy.Turns[i]), seats, thCopy.Turns[i].Critiques, synthesis, votesCopy, thCopy.Turns[i].Gaps) != nil || matrixBlocksClose(s.stateDir, runID, thCopy.Turns[i].WholeFileSHA256, voteBallotSHA16(votesCopy), reviewBaseFor(thCopy.Turns[i])) != nil || !voteIdentitiesAllow(votesCopy, writerIdentitySet(thCopy.Turns[i])) {
					execConfirmed = false
				}
				if execConfirmed && verifyTurnVotesAndSynthesis(thCopy.Turns[i], s.stateDir) {
					allowed, err := s.reconcileLedger(&thCopy, thCopy.Turns[i])
					if err != nil {
						return false, *newDefaultLifecycle(), err
					}
					thCopy.Turns[i].Converged = allowed
					converged = allowed
				}
				break
			}
		}
		if !found {
			return false, *newDefaultLifecycle(), errors.New("turn not found for convergence commit")
		}
		thCopy.UpdatedAt = time.Now().UTC()
		var lc threadLifecycle
		alreadyClosed := wasAlreadyConverged || (thCopy.Lifecycle != nil && runID != "" && thCopy.Lifecycle.LastClosedRunID == runID)
		if converged && !alreadyClosed {
			var closeErr error
			_, lc, closeErr = applyCloseSliceOnThread(&thCopy, synthesis, sha16, false, participatingDeputyRoles(seats), runID)
			if closeErr != nil {
				return false, *newDefaultLifecycle(), closeErr
			}
		} else if thCopy.Lifecycle != nil {
			lc = *cloneLifecycle(thCopy.Lifecycle)
		} else {
			lc = *newDefaultLifecycle()
		}
		next := promoteThreadToFront(s.threads, idx, &thCopy)
		if err := s.saveThreadsCandidateLockedWithTarget(next, threadID, runID); err != nil {
			return false, *newDefaultLifecycle(), err
		}
		s.publishClearSeqLocked(&thCopy)
		if committed := s.findThreadLocked(threadID); committed != nil && committed.Lifecycle != nil {
			lc = *cloneLifecycle(committed.Lifecycle)
		}
		return converged, lc, nil
	}
	return false, *newDefaultLifecycle(), errors.New("thread not found for convergence commit")
}

func (a *webApp) serveSynthesize(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PureCollab bool   `json:"pure_collab,omitempty"`
		ThreadID   string `json:"thread_id"`
		RunID      string `json:"run_id"`
		Route      string `json:"route"`
		Model      string `json:"model,omitempty"`
		Locale     string `json:"locale,omitempty"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	th := a.studio.getThread(in.ThreadID)
	if th == nil || len(th.Turns) == 0 {
		http.Error(w, "thread turn not found", 404)
		return
	}
	preSlices := 0
	if th.Lifecycle != nil {
		preSlices = th.Lifecycle.SlicesClosed
	}
	flush, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unavailable", 500)
		return
	}
	select {
	case a.studio.streamSem <- struct{}{}:
		defer func() { <-a.studio.streamSem }()
	default:
		http.Error(w, "too many concurrent streams; stop or wait for active runs", 429)
		return
	}
	synthOwner := fmt.Sprintf("synth-%s-%d", in.RunID, time.Now().UnixNano())
	if !a.studio.tryAcquireSeatRun(th.ID, "lead", synthOwner) {
		http.Error(w, "lead seat is currently busy", 409)
		return
	}
	defer a.studio.releaseSeatRun(th.ID, "lead", synthOwner)
	a.studio.markThreadRun(th.ID, 1)
	defer a.studio.markThreadRun(th.ID, -1)
	th = a.studio.getThread(th.ID)
	if th == nil || len(th.Turns) == 0 {
		http.Error(w, "thread turn not found", 404)
		return
	}
	freshSlices := 0
	if th.Lifecycle != nil {
		freshSlices = th.Lifecycle.SlicesClosed
	}
	if freshSlices != preSlices {
		http.Error(w, "step version changed before lock acquisition", http.StatusConflict)
		return
	}
	target, synthSeats := collectThreadMultiSeatDrafts(th, in.RunID)
	if target == nil {
		http.Error(w, "run not found", 404)
		return
	}
	if len(synthSeats) == 0 {
		synthSeats = collectValidTurnSeats(th, target)
	}
	if len(synthSeats) == 0 {
		http.Error(w, "no active un-cleared seat outputs available to synthesize", http.StatusConflict)
		return
	}
	if !utf8.ValidString(target.Prompt) || len(target.Prompt) > maxLosslessReviewItemBytes {
		http.Error(w, "ERR_EVIDENCE_GAP: prompt invalid UTF-8 or exceeds 128 KiB lossless synthesis limit", http.StatusRequestEntityTooLarge)
		return
	}
	for _, s := range synthSeats {
		if err := validateLosslessReviewItem("seat "+s.Role, s.Output, maxLosslessReviewItemBytes); err != nil {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return
		}
	}
	route := in.Route
	if route == "" && len(synthSeats) > 0 {
		route = synthSeats[0].Route
	}
	locale := in.Locale
	if locale == "" {
		locale = a.locale
	}
	var b strings.Builder
	if locale == "zh-CN" {
		b.WriteString("请综合以下多席独立意见，去重并解决分歧，输出一份清晰、无矛盾、可直接执行的【三席一致综合结论】。\n\n原始任务：\n")
	} else {
		b.WriteString("Synthesize the following independent seat outputs into one clear, unified, actionable consensus conclusion.\n\nOriginal task:\n")
	}
	b.WriteString(target.Prompt)
	b.WriteString("\n\n")
	for _, s := range synthSeats {
		b.WriteString("### " + s.Role + " (" + s.Label + ")\n" + s.Output + "\n\n")
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	sse := &sseWriter{w: w, flush: flush, pureCollab: in.PureCollab, request: r}
	var synth strings.Builder
	ctx := b02Context(executionContext(r.Context()), "synthesize", th.ID, target.RunID)
	spec := seatExecSpec{
		PureCollab: in.PureCollab,
		Role:       "lead",
		Route:      route,
		Model:      in.Model,
		System:     "Merge all seats into one crisp, decisive Markdown conclusion.",
		Prompt:     b.String(),
		Permission: "read_only",
		WorkDir:    a.studio.resolveSafeWorktree(th.Worktree),
		Locale:     locale,
	}
	if strings.HasPrefix(route, "cli:") {
		var cancel context.CancelFunc
		ctx, cancel = a.directSeat(ctx, spec)
		defer cancel()
		if e := currentExecution(ctx); e != nil {
			spec.Process = sse.startSeat(a.studio, false, map[string]any{
				"role": "lead", "route": route, "phase": "synthesis", "exec_id": e.proc.ExecID,
			})
		}
	}
	err := a.execSeatStream(ctx, spec, func(chunk string, reasoning bool) {
		if !reasoning {
			synth.WriteString(chunk)
		}
		sse.send("delta", map[string]any{"chunk": chunk, "reasoning": reasoning})
	})
	if spec.Process != nil {
		status := "done"
		if !a.endSeat(ctx, err) {
			err, status = context.Canceled, "stopped"
		} else if err != nil {
			status = "error"
		}
		sse.seatDone(ctx, map[string]any{"role": "lead", "phase": "synthesis", "exec_id": currentExecution(ctx).proc.ExecID, "status": status})
	}
	if err != nil || ctx.Err() != nil || strings.TrimSpace(synth.String()) == "" {
		if err != nil && ctx.Err() == nil {
			sse.send("error", map[string]string{"message": redact.RedactCrashText(err.Error())})
		}
		return
	}
	if serr := a.studio.setSynthesis(th.ID, target.RunID, a.studio.scrubLocalText(synth.String())); serr != nil {
		sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(serr.Error())})
		sse.send("done", map[string]any{"ok": false, "complete": false, "persisted": false, "run_id": target.RunID})
		return
	}
	sse.send("done", map[string]any{"ok": true, "complete": true, "persisted": true, "run_id": target.RunID})
}

func renegotiatePrompt(locale, prevSynth string, votes []seatVoteRecord, evasions []string) string {
	return renegotiatePromptWithHistory(locale, 1, 1, prevSynth, votes, evasions, nil)
}

func (s *studioState) deleteThread(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.threadsUnavailable {
		return errLedgerBlocked
	}
	if s.hasActiveRun(id) {
		return errThreadBusy
	}
	for i, th := range s.threads {
		if th.ID == id {
			if err := ledgerCloseError(th); err != nil {
				return err
			}
			next := make([]*studioThread, 0, len(s.threads)-1)
			next = append(next, s.threads[:i]...)
			next = append(next, s.threads[i+1:]...)
			if err := s.saveThreadsCandidateLocked(next); err != nil {
				return err
			}
			for role := range validSeatRoleSet {
				s.invalidateSessionCallbacks(id, role)
			}
			maps.DeleteFunc(s.pendingSessions, func(k, _ string) bool { return strings.HasPrefix(k, id+"|") })
			delete(s.threadClearSeq, id)
			return nil
		}
	}
	return nil
}

func (s *studioState) listThreads() []threadSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]threadSummary, 0, len(s.threads))
	for _, th := range s.threads {
		grade := ""
		converged := false
		if len(th.Turns) > 0 {
			last := th.Turns[len(th.Turns)-1]
			grade = last.Grade
			converged = ledgerCloseError(th) == nil && isTurnConverged(last, s.stateDir)
		}
		states := make(map[string]string)
		for i, turn := range th.Turns {
			for _, seat := range turn.Seats {
				pending := th.PendingSeats[seat.Role].Route != "" || (seat.Role == "lead" && th.PendingLead != nil)
				if !pending && i >= th.ClearedTurnIdx[seat.Role] {
					states[seat.Role] = seat.Status
				}
			}
		}
		out = append(out, threadSummary{
			SeatStates: states,
			ID:         th.ID,
			Title:      th.Title,
			Mode:       th.Mode,
			TurnCount:  len(th.Turns),
			UpdatedAt:  th.UpdatedAt,
			LastGrade:  grade,
			Converged:  converged,
		})
	}
	return out
}

func crossExamPrompt(locale, task string, seats []threadSeatTurn, selfRole string) string {
	var b strings.Builder
	if locale == "zh-CN" {
		b.WriteString("进入【第二阶·全员多向交叉质询】。所有席位已完成独立盲写并完整附在下方（无需重复全仓扫描，直接聚焦对比与交叉质疑；严禁客套附和，严禁搁置分歧）：\n")
		b.WriteString(singlePassReviewRuleZH + "\n")
		b.WriteString("1. **已确认共识**：1-2 条各方一致成立的核心结论；\n")
		b.WriteString("2. **多向质询与关键缺陷**：明确点名指出其他席位草案中遗漏的边界、冲突或错误假设；\n")
		b.WriteString("3. **分歧消解修正项**：给出可直接合入最终综合定盘稿的具体修改方案。\n\n")
		b.WriteString("【原始任务】\n")
	} else {
		b.WriteString("Enter [Phase 2 · All-to-All Multi-Directional Cross-Examination]. Inspect every peer seat's Round-1 proposal and challenge blind spots directly:\n")
		b.WriteString(singlePassReviewRuleEN + "\n")
		b.WriteString("1. **Confirmed Consensus**: 1-2 core points verified across seats;\n")
		b.WriteString("2. **Peer Challenges & Gaps Caught**: Specific flaws, conflicts, or missed edge cases in named peer drafts;\n")
		b.WriteString("3. **Conflict-Resolving Fixes**: Concrete adjustments to converge on zero blockers.\n\n")
		b.WriteString("[Original Task]\n")
	}
	b.WriteString(task + "\n\n")
	for _, s := range seats {
		tag := s.Role + " (" + s.Label + ")"
		if s.Role == selfRole {
			tag += " [Your Round-1 Proposal]"
		}
		b.WriteString("### " + tag + "\n")
		if err := validateLosslessReviewItem("round-1 proposal "+s.Role, s.Output, maxLosslessReviewItemBytes); err != nil {
			b.WriteString(err.Error() + "\n\n")
			continue
		}
		b.WriteString(s.Output + "\n\n")
	}
	return b.String()
}

func crossExamPromptChecked(locale, task string, seats []threadSeatTurn, selfRole string) (string, error) {
	if err := validateConvergenceTurnPayloads(task, seats, nil, "", nil, materialGaps{}); err != nil {
		return "", err
	}
	return crossExamPrompt(locale, task, seats, selfRole), nil
}
