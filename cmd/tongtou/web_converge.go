package main

import (
	"context"
	"crypto/rand"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

// runCrossExamAndVerdict executes Phase 2 (all-to-all cross-exam) + Phase 3 (Lead sha256_16 synthesis) + Phase 4 (all-seat ACCEPT/blockers=0 vote).
func (a *webApp) runCrossExamAndVerdict(
	ctx context.Context,
	sse *sseWriter,
	threadID, runID, locale, workDir string,
	draftSeats []threadSeatTurn,
	byRoute map[string]studioModel,
	ownerOpt ...string,
) (bool, error) {
	ownerID := ""
	if len(ownerOpt) > 0 {
		ownerID = ownerOpt[0]
	}
	if ownerID == "" {
		ownerID = "cx-" + rand.Text()[:12]
	}
	draftSeats = ensureLeadFirstConsolidated(draftSeats)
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
	freshTh := a.studio.getThread(threadID)
	if freshTh == nil || ctx.Err() != nil {
		return false, nil
	}
	freshTarget, freshDrafts := collectThreadMultiSeatDrafts(freshTh, runID)
	if freshTarget == nil || len(freshDrafts) < 2 {
		return false, nil
	}
	if freshTarget.Converged || (freshTh.Lifecycle != nil && runID != "" && freshTh.Lifecycle.LastClosedRunID == runID) {
		return false, nil
	}
	curSeq := a.studio.snapshotClearSeqs(threadID)
	var unCleared []threadSeatTurn
	for _, st := range freshDrafts {
		if st.Status == "done" && strings.TrimSpace(st.Output) != "" && st.ClearEpoch >= curSeq[st.Role] {
			unCleared = append(unCleared, st)
		}
	}
	draftSeats = ensureLeadFirstConsolidated(unCleared)
	if len(draftSeats) < 2 || ctx.Err() != nil {
		return false, nil
	}
	extraAcquired, extraOK := a.studio.acquireMissingSeatRuns(threadID, ownerID, draftSeats)
	if !extraOK {
		return false, nil
	}
	newlyAcquired = append(newlyAcquired, extraAcquired...)
	instID := runID + ":" + rand.Text()[:6]
	task := a.findTurnPrompt(threadID, runID)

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
			cxCtx, cancelCX := context.WithCancel(ctx)
			a.studio.registerSeatCancel(cxExecID, seat.Role, cancelCX)
			defer func() {
				cancelCX()
				a.studio.clearSeatCancel(cxExecID, seat.Role)
			}()
			started := time.Now()
			sse.send("seat_start", map[string]any{"role": seat.Role, "route": seat.Route, "model": seat.Model, "phase": "cross_exam", "exec_id": cxExecID})
			var outBuf, reasonBuf strings.Builder
			err := a.execSeatStream(cxCtx, seatExecSpec{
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
				sse.send("delta", map[string]any{"role": seat.Role, "chunk": chunk, "reasoning": reasoning, "phase": "cross_exam", "exec_id": cxExecID})
			})
			cxStopped := !a.studio.clearSeatCancel(cxExecID, seat.Role) || cxCtx.Err() != nil || ctx.Err() != nil
			elapsed := time.Since(started).Milliseconds()
			status, errMsg := "done", ""
			if cxStopped {
				status = "stopped"
			} else if err != nil {
				status, errMsg = "error", redact.RedactCrashText(err.Error())
			}
			critiques[i] = threadSeatTurn{
				Role: seat.Role, Route: seat.Route, Label: m.Label, Model: seat.Model, Effort: seat.Effort,
				Provider: m.Provider, Status: status, Reasoning: reasonBuf.String(),
				Output: outBuf.String(), Error: errMsg, ElapsedMS: elapsed,
			}
			if status == "done" && outBuf.Len() > 0 {
				if env, ok := mintBusEnvelope(runID, "cross_exam", seat.Role, "*", "critique", outBuf.String()); ok {
					a.studio.appendEnvelope(threadID, runID, env)
					sse.send("envelope", env)
				}
			}
			sse.send("seat_done", map[string]any{"role": seat.Role, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "cross_exam", "exec_id": cxExecID})
		}()
	}
	wg.Wait()
	if serr := a.studio.setCritiques(threadID, runID, critiques); serr != nil {
		sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(serr.Error())})
		return false, serr
	}
	for _, cr := range critiques {
		if cr.Status != "done" || strings.TrimSpace(cr.Output) == "" {
			return false, nil
		}
	}
	if ctx.Err() != nil {
		return false, nil
	}

	// Phase 3: Lead seat produces converged synthesis + Caliber-A sha256_16
	lead := draftSeats[0]
	vExecID := instID + ":verdict:lead"
	vCtx, cancelV := context.WithCancel(ctx)
	a.studio.registerSeatCancel(vExecID, "lead", cancelV)
	sse.send("phase", map[string]any{"phase": "verdict", "step": 3})
	sse.send("seat_start", map[string]any{"role": "lead", "route": lead.Route, "model": lead.Model, "phase": "verdict", "exec_id": vExecID})
	started := time.Now()
	var synthBuf strings.Builder
	err := a.execSeatStream(vCtx, seatExecSpec{
		ThreadID:   threadID,
		Role:       "lead",
		Route:      lead.Route,
		Model:      lead.Model,
		Effort:     lead.Effort,
		System:     "You are the Lead chair producing the zero-conflict Consensus Verdict.\n" + singlePassReviewRule(locale),
		Prompt:     verdictPrompt(locale, task, draftSeats, critiques),
		Permission: "read_only",
		WorkDir:    workDir,
		Locale:     locale,
	}, func(chunk string, reasoning bool) {
		if !reasoning && synthBuf.Len() < 2<<20 {
			synthBuf.WriteString(chunk)
		}
		sse.send("delta", map[string]any{"role": "lead", "chunk": chunk, "reasoning": reasoning, "phase": "verdict", "exec_id": vExecID})
	})
	vStopped := !a.studio.clearSeatCancel(vExecID, "lead") || vCtx.Err() != nil || ctx.Err() != nil
	cancelV()
	elapsed := time.Since(started).Milliseconds()
	status, errMsg := "done", ""
	if vStopped {
		status = "stopped"
	} else if err != nil {
		status, errMsg = "error", redact.RedactCrashText(err.Error())
	}
	synthesis := a.studio.scrubText(synthBuf.String())
	if vStopped || err != nil || status != "done" || strings.TrimSpace(synthesis) == "" {
		sse.send("seat_done", map[string]any{"role": "lead", "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "verdict", "exec_id": vExecID})
		return false, nil
	}
	sha16, evasions := sealCaliberASynthesis(runID, synthesis)
	sse.send("seat_done", map[string]any{"role": "lead", "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "verdict", "sha256_16": sha16, "evasions": evasions, "exec_id": vExecID})
	if serr := a.studio.setSynthesis(threadID, runID, synthesis); serr != nil {
		sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(serr.Error())})
		return false, serr
	}
	if vEnv, ok := mintBusEnvelope(runID, "verdict", "lead", "*", "verdict", "sha256_16="+sha16+" "+synthesis); ok {
		a.studio.appendEnvelope(threadID, runID, vEnv)
		sse.send("envelope", vEnv)
	}

	votes, votesOK := a.pollSignOffVotes(ctx, sse, threadID, runID, locale, workDir, sha16, synthesis, draftSeats, byRoute)
	st, aborted, renErr := a.runBoundedRenegotiation(ctx, sse, threadID, runID, instID, locale, workDir, draftSeats, byRoute, convergeRoundState{
		synthesis: synthesis,
		sha16:     sha16,
		evasions:  evasions,
		votes:     votes,
		votesOK:   votesOK,
	})
	if aborted {
		return false, renErr
	}
	synthesis, sha16, evasions, votes, votesOK = st.synthesis, st.sha16, st.evasions, st.votes, st.votesOK
	execConfirmed := votesOK && allVotesMatchDigest(votes, draftSeats, sha16, evasions) && ctx.Err() == nil
	converged, lc, saveErr := a.studio.commitConvergenceOutcome(threadID, runID, synthesis, sha16, draftSeats, votes, execConfirmed)
	verdictLabel := convergenceVerdictLabelForSeats(locale, converged && saveErr == nil, draftSeats, votes)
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

func (a *webApp) pollSignOffVotes(
	ctx context.Context,
	sse *sseWriter,
	threadID, runID, locale, workDir, sha16, synthesis string,
	draftSeats []threadSeatTurn,
	byRoute map[string]studioModel,
) ([]seatVoteRecord, bool) {
	const maxSignOffSynthesisBytes = 64 << 10
	lead := draftSeats[0]
	sse.send("phase", map[string]any{"phase": "vote", "step": 4, "sha256_16": sha16})
	votes := make([]seatVoteRecord, len(draftSeats))
	if len(synthesis) > maxSignOffSynthesisBytes {
		for i, st := range draftSeats {
			votes[i] = seatVoteRecord{Role: st.Role, Label: st.Label, Provider: st.Provider, Verdict: "CONTEST", Blockers: 1, SHA25616: sha16, Note: "synthesis exceeds full-text sign-off review limit (64 KiB)"}
		}
		return votes, false
	}
	execFailed := make([]bool, len(draftSeats))
	votes[0] = seatVoteRecord{Role: lead.Role, Label: lead.Label, Provider: lead.Provider, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha16, Note: "Lead synthesis sealed"}
	if lVote, ok := mintBusEnvelope(runID, "vote", lead.Role, "lead", "vote", "ACCEPT blockers=0 sha256_16="+sha16); ok {
		a.studio.appendEnvelope(threadID, runID, lVote)
		sse.send("envelope", lVote)
	}
	var voteWG sync.WaitGroup
	for i := 1; i < len(draftSeats); i++ {
		i, rev := i, draftSeats[i]
		m := byRoute[rev.Route]
		voteWG.Add(1)
		go func() {
			defer voteWG.Done()
			const maxVoteReplyBytes = 16384
			var vBuf strings.Builder
			voteOverflow := false
			vErr := a.execSeatStream(ctx, seatExecSpec{
				ThreadID: threadID, Role: rev.Role, Route: rev.Route, Model: rev.Model,
				Effort: "low", System: "Cast an explicit sign-off vote on the full Caliber-A sealed synthesis.\n" + singlePassReviewRule(locale),
				Prompt: votePrompt(locale, sha16, synthesis), Permission: "read_only",
				WorkDir: workDir, Locale: locale,
			}, func(chunk string, reasoning bool) {
				if !reasoning {
					if vBuf.Len()+len(chunk) > maxVoteReplyBytes {
						voteOverflow = true
					} else {
						vBuf.WriteString(chunk)
					}
				}
			})
			if vErr != nil || ctx.Err() != nil || voteOverflow {
				execFailed[i] = true
				note := "vote reply exceeded maximum length"
				if ctx.Err() != nil {
					note = "vote canceled"
				} else if vErr != nil {
					note = redact.RedactCrashText(vErr.Error())
				}
				votes[i] = seatVoteRecord{Role: rev.Role, Label: m.Label, Provider: m.Provider, Verdict: "CONTEST", Blockers: 1, SHA25616: sha16, Note: note}
				return
			}
			rec := parseVoteOutput(rev.Role, m.Label, m.Provider, sha16, vBuf.String())
			votes[i] = rec
			if voteEnv, ok := mintBusEnvelope(runID, "vote", rev.Role, "lead", "vote", rec.Verdict+" sha256_16="+sha16+" "+rec.Note); ok {
				a.studio.appendEnvelope(threadID, runID, voteEnv)
				sse.send("envelope", voteEnv)
			}
		}()
	}
	voteWG.Wait()
	allExecOK := true
	for _, f := range execFailed {
		if f {
			allExecOK = false
			break
		}
	}
	return votes, allExecOK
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
	if cons := ensureLeadFirstConsolidated(validTarget); len(cons) >= 2 {
		return target, cons
	}
	latestByRole := map[string]threadSeatTurn{}
	for idx := 0; idx <= targetIdx; idx++ {
		turn := th.Turns[idx]
		turnWT := turn.Worktree
		if turnWT == "" {
			turnWT = th.Worktree
		}
		if normTargetWT != "" && turnWT != "" && normalizeWorktreeLockKey(turnWT) != normTargetWT {
			continue
		}
		for _, st := range turn.Seats {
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
	preTarget, preDrafts := collectThreadMultiSeatDrafts(th, in.RunID)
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
	target, draftSeats := collectThreadMultiSeatDrafts(freshTh, preTarget.RunID)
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
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	sse := &sseWriter{w: w, flush: flush}
	convOK, convSaveErr := a.runCrossExamAndVerdict(r.Context(), sse, th.ID, target.RunID, locale, a.studio.resolveSafeWorktree(th.Worktree), draftSeats, byRoute, cxOwner)
	if !convOK && target.Grade == "cross_vendor_independent" {
		a.studio.setTurnGrade(th.ID, target.RunID, "assisted_review")
	}
	sse.send("done", map[string]any{"ok": convOK, "complete": convOK, "persisted": convSaveErr == nil, "thread_id": th.ID, "run_id": target.RunID})
}
