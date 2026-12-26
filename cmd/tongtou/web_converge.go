package main

import (
	"context"
	"crypto/rand"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

// runCrossExamAndVerdict executes Phase 2 (all-to-all cross-exam) + Phase 3 (chair sha256_16 synthesis) + Phase 4 (all-seat ACCEPT/blockers=0 vote).
func (a *webApp) runCrossExamAndVerdict(
	ctx context.Context,
	sse *sseWriter,
	threadID, runID, locale, workDir string,
	draftSeats []threadSeatTurn,
	byRoute map[string]studioModel,
	ownerOpt ...string,
) (converged bool, resultErr error) {
	defer func() {
		if !converged {
			sse.send("quorum_incomplete", map[string]any{"converged": false, "run_id": runID, "persisted": resultErr == nil})
		}
	}()
	ownerID := ""
	if len(ownerOpt) > 0 {
		ownerID = ownerOpt[0]
	}
	if ownerID == "" {
		ownerID = "cx-" + rand.Text()[:12]
	}
	if len(draftSeats) < 2 || ctx.Err() != nil {
		return false, nil
	}
	newlyAcquired, ok := a.studio.acquireMissingSeatRuns(threadID, ownerID, draftSeats)
	if !ok {
		return false, nil
	}
	defer func() {
		for _, rName := range newlyAcquired {
			a.studio.releaseSeatRun(threadID, rName, ownerID)
		}
	}()
	// Re-read thread AFTER acquiring seat locks so any prior close-step or /clear invalidates stale pre-lock drafts.
	draftSeats, task := a.refreshConvergenceDrafts(threadID, runID, draftSeats, ownerOpt)
	if len(draftSeats) < 2 || ctx.Err() != nil {
		return false, nil
	}
	if err := a.studio.checkDraftInputs(threadID, runID, task, draftSeats); err != nil {
		sse.send("error", map[string]string{"message": err.Error()})
		return false, nil
	}
	if ok, err := a.studio.claimFormalBatch(threadID, runID); err != nil || !ok {
		return false, err
	}
	ctx = a.studio.b02FormalContext(ctx, threadID, runID)
	peers := a.crossExamPeers(ctx, threadID, runID, draftSeats)
	ledger := newConvergenceLedger(len(draftSeats))
	for _, draft := range draftSeats {
		if draft.PeerContinuations < 0 || draft.PeerContinuations > maxPeerCallsPerTurn {
			return false, errPeerBinding
		}
		ledger.remaining.Add(-int32(draft.PeerContinuations))
	}
	instID := runID + ":" + rand.Text()[:6]

	// Phase 2: ALL active seats (Lead + Deputy A + Deputy B + optional Blade) cross-examine peers in parallel!
	sse.send("phase", map[string]any{"phase": "cross_exam", "step": 2})
	critiques := make([]threadSeatTurn, len(draftSeats))
	var wg sync.WaitGroup
	for i, seat := range draftSeats {
		i, seat := i, seat
		m := byRoute[seat.Route]
		cxExecID := instID + ":cx:" + seat.Role
		wg.Add(1)
		go func() {
			defer wg.Done()
			cxCtx, cancelCX := a.beginSeat(ctx, runID, cxExecID, seat.Role, seat.Route)
			defer func() {
				cancelCX()
				a.studio.clearSeatCancel(cxExecID, seat.Role)
			}()
			started := time.Now()
			sse.send("seat_start", map[string]any{"role": seat.Role, "route": seat.Route, "model": seat.Model, "phase": "cross_exam", "exec_id": cxExecID})
			var outBuf, reasonBuf strings.Builder
			err := ledger.exec(b02Phase(cxCtx, "cross"), a, seatExecSpec{
				peerRound:  peers,
				ThreadID:   threadID,
				Role:       seat.Role,
				Route:      seat.Route,
				Model:      seat.Model,
				Effort:     seat.Effort,
				System:     "You are participating in multi-directional cross-examination across all seats. Challenge peer blind spots concisely.\n" + singlePassReviewRule(locale),
				Prompt:     crossExamPrompt(locale, task, draftSeats, seat.Role),
				Permission: "read_only",
				WorkDir:    workDir,
				Locale:     locale,
			}, func(chunk string, reasoning bool) {
				const maxSeatBytes = 2 << 20
				if reasoning {
					if reasonBuf.Len() < maxSeatBytes {
						reasonBuf.WriteString(chunk)
					}
				} else if outBuf.Len() < maxSeatBytes {
					outBuf.WriteString(chunk)
				}
				sse.send("delta", map[string]any{"role": seat.Role, "chunk": a.studio.scrubLocalText(chunk), "reasoning": reasoning, "phase": "cross_exam", "exec_id": cxExecID})
			})
			cxStopped := !a.endSeat(cxCtx, err) || cxCtx.Err() != nil || ctx.Err() != nil
			elapsed := time.Since(started).Milliseconds()
			status, errMsg := "done", ""
			if cxStopped {
				status = "stopped"
			} else if err != nil {
				status, errMsg = "error", a.studio.scrubText(err.Error())
			}
			critiques[i] = threadSeatTurn{effortReceipt: streamEffort(seat.Route, seat.Model, seat.Effort),
				Role: seat.Role, Route: seat.Route, Label: m.Label, Model: seat.Model, Effort: seat.Effort,
				Provider: m.Provider, Status: status, Reasoning: reasonBuf.String(),
				Output: a.studio.scrubLocalText(outBuf.String()), Error: errMsg, ElapsedMS: elapsed,
			}
			if status == "done" && outBuf.Len() > 0 {
				if env, ok := mintBusEnvelope(runID, "cross_exam", seat.Role, "*", "critique", critiques[i].Output); ok {
					ledger.append(a.studio, threadID, runID, env)
					sse.send("envelope", env)
				}
			}
			sse.send("seat_done", map[string]any{"role": seat.Role, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "cross_exam", "exec_id": cxExecID})
		}()
	}
	wg.Wait()
	if ledger.saveErr != nil {
		return false, ledger.saveErr
	}
	if serr := a.studio.setCritiques(threadID, runID, critiques); serr != nil {
		sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(serr.Error())})
		return false, serr
	}
	reviewBase, checkErr := a.studio.checkReviewInputs(threadID, runID, task, draftSeats, critiques, "")
	if checkErr != nil {
		sse.send("error", map[string]string{"message": checkErr.Error()})
		return false, nil
	}
	if ctx.Err() != nil {
		return false, nil
	}

	// Phase 3: The chair produces converged synthesis + Caliber-A sha256_16
	chair := draftSeats[0]
	vExecID := instID + ":verdict:" + chair.Role
	vCtx, cancelV := a.beginSeat(ctx, runID, vExecID, chair.Role, chair.Route)
	sse.send("phase", map[string]any{"phase": "verdict", "step": 3})
	sse.send("seat_start", map[string]any{"role": chair.Role, "route": chair.Route, "model": chair.Model, "phase": "verdict", "exec_id": vExecID})
	started := time.Now()
	var synthBuf strings.Builder
	err := ledger.exec(b02Phase(vCtx, "verdict"), a, seatExecSpec{
		ThreadID:   threadID,
		Role:       chair.Role,
		Route:      chair.Route,
		Model:      chair.Model,
		Effort:     chair.Effort,
		System:     "You are the chair producing the zero-conflict Consensus Verdict.\n" + singlePassReviewRule(locale),
		Prompt:     verdictPrompt(locale, task, draftSeats, critiques),
		Permission: "read_only",
		WorkDir:    workDir,
		Locale:     locale,
	}, func(chunk string, reasoning bool) {
		if !reasoning && synthBuf.Len() < 2<<20 {
			synthBuf.WriteString(chunk)
		}
	})
	vStopped := !a.endSeat(vCtx, err) || vCtx.Err() != nil || ctx.Err() != nil
	cancelV()
	elapsed := time.Since(started).Milliseconds()
	status, errMsg := "done", ""
	if vStopped {
		status = "stopped"
	} else if err != nil {
		status, errMsg = "error", a.studio.scrubText(err.Error())
	}
	rawSynthesis := synthBuf.String()
	if vStopped || err != nil || status != "done" || strings.TrimSpace(rawSynthesis) == "" {
		sse.send("seat_done", map[string]any{"role": chair.Role, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "verdict", "exec_id": vExecID})
		return false, nil
	}
	synthesis, serr := a.studio.screenReviewVerdict(threadID, runID, sse, chair.Role, vExecID, rawSynthesis)
	if serr != nil {
		return false, serr
	}
	sha16, evasions, serr := sealCaliberASynthesis(runID, synthesis)
	if serr != nil || sha16 == "" {
		sse.send("error", map[string]string{"message": "caliber seal failed"})
		return false, evidenceGapErr("caliber seal failed")
	}
	if err := seal.VerifyDomainDigest(seal.DomainWholeFileVote, seal.DomainWholeFileVote, wholeFileDigest(synthesis), nil, []byte(synthesis), wholeFileDigest(synthesis)); err != nil {
		return false, err
	}
	sha16 = wholeFileSHA16(synthesis)
	sse.send("seat_done", map[string]any{"role": chair.Role, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "verdict", "sha256_16": sha16, "evasions": evasions, "exec_id": vExecID})
	if serr := a.studio.setSynthesis(threadID, runID, rawSynthesis); serr != nil {
		sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(serr.Error())})
		return false, serr
	}
	if vEnv, ok := mintBusEnvelope(runID, "verdict", chair.Role, "*", "verdict", "sha256_16="+sha16+" "+synthesis); ok {
		ledger.append(a.studio, threadID, runID, vEnv)
		sse.send("envelope", vEnv)
	}

	if err := a.studio.checkSigningInputs(threadID, runID, task, draftSeats, critiques, synthesis, reviewBase); err != nil {
		return false, err
	}
	votes, votesOK := a.pollSignOffVotes(b02Phase(ctx, "vote"), ledger, sse, threadID, runID, locale, workDir, sha16, synthesis, draftSeats, byRoute)
	st, aborted, renErr := a.runBoundedRenegotiation(ctx, ledger, sse, threadID, runID, instID, locale, workDir, draftSeats, byRoute, convergeRoundState{
		reviewBase: reviewBase,
		synthesis:  synthesis,
		sha16:      sha16,
		evasions:   evasions,
		votes:      votes,
		votesOK:    votesOK,
	})
	if ledger.saveErr != nil {
		return false, ledger.saveErr
	}
	if aborted {
		return false, renErr
	}
	synthesis, sha16, evasions, votes, votesOK = st.synthesis, st.sha16, st.evasions, st.votes, st.votesOK
	execConfirmed := votesOK && allVotesMatchDigest(votes, draftSeats, sha16, evasions) && ctx.Err() == nil
	converged, lc, saveErr := a.studio.commitConvergenceOutcome(threadID, runID, synthesis, sha16, draftSeats, votes, execConfirmed, ctx)
	verdictLabel := chairVerdictLabel(locale, converged && saveErr == nil, votes)
	sse.send("votes", map[string]any{
		"sha256_16":     sha16,
		"votes":         votes,
		"evasions":      evasions,
		"converged":     converged && saveErr == nil,
		"persisted":     saveErr == nil,
		"verdict_label": verdictLabel,
	})
	if saveErr != nil {
		sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(saveErr.Error())})
		return false, saveErr
	}
	if converged {
		sse.send("lifecycle", lc)
	}
	return converged, nil
}

func formatConvergenceVerdictLabel(locale string, leadAdopted bool, deputyAOK bool, deputyBOK bool) string {
	if leadAdopted && deputyAOK && deputyBOK {
		if locale == "zh-CN" {
			return "主写采纳 + 两席复核"
		}
		return "Lead Adopted + 2-Seat Review"
	}
	if locale == "zh-CN" {
		return "复核未齐"
	}
	return "Incomplete Review"
}

// collectThreadMultiSeatDrafts supports converging BOTH simultaneous multi-seat turns
// AND separate per-pane async chats / point-to-point handoffs within the same thread.
func collectThreadMultiSeatDrafts(th *studioThread, runID string) (*threadTurn, []threadSeatTurn) {
	if th == nil || len(th.Turns) == 0 {
		return nil, nil
	}
	targetIdx := -1
	for i := len(th.Turns) - 1; i >= 0; i-- {
		if runID == "" || th.Turns[i].RunID == runID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return nil, nil
	}
	target := &th.Turns[targetIdx]
	if target.Quorum != nil {
		drafts := target.Quorum.drafts(target.Seats)
		for _, st := range drafts {
			if st.ClearEpoch < th.ClearSeq[st.Role] || targetIdx < th.ClearedTurnIdx[st.Role] {
				return target, nil
			}
		}
		return target, drafts
	}
	// A quick consult without a formal batch cannot become a draft by retry.
	for _, st := range target.Seats {
		if st.Phase != "" {
			return target, nil
		}
	}
	targetWT := target.Worktree
	if targetWT == "" {
		targetWT = th.Worktree
	}
	normTargetWT := ""
	if targetWT != "" {
		normTargetWT = normalizeWorktreeLockKey(targetWT)
	}
	var validTarget []threadSeatTurn
	for _, st := range target.Seats {
		clearCut := 0
		if th.ClearedTurnIdx != nil {
			clearCut = th.ClearedTurnIdx[st.Role]
		}
		if st.Status == "done" && strings.TrimSpace(st.Output) != "" && st.ClearEpoch >= th.ClearSeq[st.Role] && targetIdx >= clearCut {
			validTarget = append(validTarget, st)
		}
	}
	if len(target.Seats) > 1 || target.Pipeline == "converge" {
		if len(validTarget) != len(target.Seats) {
			return target, nil
		}
		return target, ensureLeadFirstConsolidated(validTarget)
	}
	latestByRole := map[string]threadSeatTurn{}
	for idx := 0; idx <= targetIdx; idx++ {
		turn := th.Turns[idx]
		if turn.Quorum != nil || turn.Pipeline == "converge" {
			continue
		}
		turnWT := turn.Worktree
		if turnWT == "" {
			turnWT = th.Worktree
		}
		if normTargetWT != "" && turnWT != "" && normalizeWorktreeLockKey(turnWT) != normTargetWT {
			continue
		}
		for _, st := range turn.Seats {
			if st.Phase != "" {
				continue
			}
			clearCut := 0
			if th.ClearedTurnIdx != nil {
				clearCut = th.ClearedTurnIdx[st.Role]
			}
			if st.Status == "done" && strings.TrimSpace(st.Output) != "" && st.ClearEpoch >= th.ClearSeq[st.Role] && idx >= clearCut {
				latestByRole[st.Role] = st
			}
		}
	}
	order := []string{"lead", "deputy_a", "deputy_b", "blade"}
	var merged []threadSeatTurn
	for _, r := range order {
		if st, ok := latestByRole[r]; ok {
			merged = append(merged, st)
		}
	}
	return target, ensureLeadFirstConsolidated(merged)
}

// Check both snapshots: a stopped or incomplete target must not borrow
// older successful drafts from the same thread.
func (a *webApp) crossExamConflict(turn *threadTurn) string {
	if turn == nil {
		return ""
	}
	if strings.TrimSpace(turn.RunID) == "" {
		return "run_id required for cross-examination"
	}
	if a.controls.isRunStopped(turn.RunID) {
		return "run_stopped"
	}
	if (turn.FormalStarted || turn.Converged) && !turnNeedsResign(turn, a.studio.stateDir) {
		return "review_already_started"
	}
	if turn.Truncated || len(turn.Seats) == 0 {
		return "run_incomplete"
	}
	for _, seat := range turn.Seats {
		if seat.Status == "stopped" {
			return "run_stopped"
		}
		if seat.Status != "done" || strings.TrimSpace(seat.Output) == "" {
			return "run_incomplete"
		}
	}
	return ""
}

func (a *webApp) serveCrossExam(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID string `json:"thread_id"`
		RunID    string `json:"run_id"`
		Locale   string `json:"locale,omitempty"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	th := a.studio.getThread(in.ThreadID)
	if th == nil || len(th.Turns) == 0 {
		http.Error(w, "thread not found", 404)
		return
	}
	preSlices := 0
	if th.Lifecycle != nil {
		preSlices = th.Lifecycle.SlicesClosed
	}
	preTarget, preDrafts := collectReviewDrafts(th, in.RunID, a.studio.stateDir)
	if reason := a.crossExamConflict(preTarget); reason != "" {
		http.Error(w, reason, http.StatusConflict)
		return
	}
	if preTarget == nil || len(preDrafts) < 2 {
		http.Error(w, "multi-seat turn required for cross-examination", 400)
		return
	}
	cxOwner := "cx-" + rand.Text()[:12]
	var acquired []string
	for _, st := range preDrafts {
		if !a.studio.tryAcquireSeatRun(th.ID, st.Role, cxOwner) {
			for _, rName := range acquired {
				a.studio.releaseSeatRun(th.ID, rName, cxOwner)
			}
			http.Error(w, "seat "+st.Role+" is currently busy", http.StatusConflict)
			return
		}
		acquired = append(acquired, st.Role)
	}
	defer func() {
		for _, rName := range acquired {
			a.studio.releaseSeatRun(th.ID, rName, cxOwner)
		}
	}()
	a.studio.markThreadRun(th.ID, 1)
	defer a.studio.markThreadRun(th.ID, -1)
	// Re-read thread AFTER acquiring seat locks & active-run guard so concurrent close-step invalidates stale drafts.
	freshTh := a.studio.getThread(th.ID)
	if freshTh == nil || len(freshTh.Turns) == 0 {
		http.Error(w, "thread not found", 404)
		return
	}
	freshSlices := 0
	if freshTh.Lifecycle != nil {
		freshSlices = freshTh.Lifecycle.SlicesClosed
	}
	if freshSlices != preSlices {
		http.Error(w, "step version changed before lock acquisition", http.StatusConflict)
		return
	}
	target, draftSeats := collectReviewDrafts(freshTh, preTarget.RunID, a.studio.stateDir)
	if reason := a.crossExamConflict(target); reason != "" {
		http.Error(w, reason, http.StatusConflict)
		return
	}
	if target == nil || len(draftSeats) < 2 {
		http.Error(w, "multi-seat turn invalidated by step closure or clear", http.StatusConflict)
		return
	}
	extra, extraOK := a.studio.acquireMissingSeatRuns(freshTh.ID, cxOwner, draftSeats)
	if !extraOK {
		http.Error(w, "seat is currently busy", http.StatusConflict)
		return
	}
	acquired = append(acquired, extra...)
	th = freshTh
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
	locale := in.Locale
	if locale == "" {
		locale = a.locale
	}
	byRoute := map[string]studioModel{}
	for _, m := range a.studio.models() {
		byRoute[m.Route] = m
	}
	runCtx, endRun := a.controls.beginRun(r.Context(), target.RunID)
	defer endRun()
	if runCtx.Err() != nil {
		http.Error(w, "run_stopped", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	sse := &sseWriter{w: w, flush: flush}
	convOK, convSaveErr := a.runCrossExamAndVerdict(runCtx, sse, th.ID, target.RunID, locale, a.studio.resolveSafeWorktree(th.Worktree), draftSeats, byRoute, cxOwner)
	if !convOK && target.Grade == "cross_vendor_independent" {
		a.studio.setTurnGrade(th.ID, target.RunID, "assisted_review")
	}
	sse.send("done", map[string]any{"ok": convOK, "complete": convOK, "persisted": convSaveErr == nil, "thread_id": th.ID, "run_id": target.RunID})
}
