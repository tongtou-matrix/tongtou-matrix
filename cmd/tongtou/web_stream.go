package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type streamSeatReq struct {
	Role   string `json:"role"`
	Route  string `json:"route"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

type streamRequest struct {
	ExpectedClearEpoch *uint64 `json:"expected_clear_epoch,omitempty"`

	PureCollab      bool            `json:"pure_collab,omitempty"`
	CommandID       string          `json:"command_id,omitempty"`
	OllamaPage      string          `json:"ollama_page,omitempty"`
	ConfiguredRoles []string        `json:"configured_roles,omitempty"`
	ThreadID        string          `json:"thread_id,omitempty"`
	Worktree        string          `json:"worktree,omitempty"`
	Prompt          string          `json:"prompt"`
	Mode            string          `json:"mode"`               // "solo" | "dual" | "trio" | "quad"
	Pipeline        string          `json:"pipeline,omitempty"` // "blind" | "converge"
	Permission      string          `json:"permission,omitempty"`
	Redact          *bool           `json:"redact,omitempty"`
	AttachDiff      bool            `json:"attach_diff,omitempty"`
	Files           []string        `json:"files,omitempty"`
	Locale          string          `json:"locale,omitempty"`
	Seats           []streamSeatReq `json:"seats"`
	PeerSeats       []streamSeatReq `json:"peer_seats,omitempty"`
}

func (a *webApp) serveStream(w http.ResponseWriter, r *http.Request) {
	var in streamRequest
	if !readJSON(w, r, &in) {
		return
	}
	rawPrompt := in.Prompt
	if strings.TrimSpace(rawPrompt) == "" {
		http.Error(w, "prompt required", 400)
		return
	}
	if !a.validateStreamInput(w, &in) {
		return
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

	doRedact := in.Redact == nil || *in.Redact
	localOnly := allSeatsLocalRoute(in.Seats)
	cleanPrompt := rawPrompt
	redactedChanged := false
	secretCount, pathCount := 0, 0
	if doRedact {
		if !localOnly && (redact.HasCrashForbiddenP3Marker([]string{rawPrompt}) || redact.HasCoreP3Marker([]byte(rawPrompt))) {
			http.Error(w, "ERR_EVIDENCE_GAP: P3 secret material forbidden in outbound prompt", http.StatusUnprocessableEntity)
			return
		}
		if localOnly {
			cleanPrompt = a.studio.scrubLocalText(rawPrompt)
		} else {
			scrubbed := a.studio.scrubText(rawPrompt)
			cleaned, err := cleanWebLog(scrubbed)
			if err != nil || verifyBytesWithRedactFinal([]byte(cleaned)) != nil {
				http.Error(w, "ERR_EVIDENCE_GAP: redaction verification failed", http.StatusUnprocessableEntity)
				return
			}
			cleanPrompt = cleaned
		}
		redactedChanged = cleanPrompt != rawPrompt
		secretCount = max(0, strings.Count(cleanPrompt, "[REDACTED]")-strings.Count(rawPrompt, "[REDACTED]"))
		pathCount = max(0, strings.Count(cleanPrompt, "[PATH]")-strings.Count(rawPrompt, "[PATH]"))
	}

	workDir, wCode, wErr := a.studio.resolveRequestWorktree(in.Worktree, in.ThreadID, in.Permission == "workspace")
	if wErr != nil {
		http.Error(w, wErr.Error(), wCode)
		return
	}
	outboundPrompt := cleanPrompt
	diffCut := in.AttachDiff && workDir == ""
	var attachedFiles, skippedFiles []string
	if len(in.Files) > 0 {
		for _, rel := range in.Files {
			if len(attachedFiles) >= 4 {
				skippedFiles = append(skippedFiles, rel)
				continue
			}
			if workDir != "" {
				if content, ferr := readSafeWorkspaceFile(workDir, a.state.dir, rel); ferr == nil {
					attachedFiles = append(attachedFiles, rel)
					outboundPrompt += "\n\n[Attached File: " + rel + "]\n```\n" + content + "\n```"
					continue
				}
			}
			skippedFiles = append(skippedFiles, rel)
		}
	}
	if in.AttachDiff && workDir != "" {
		gitInfo := inspectWorkspaceGit(r.Context(), workDir)
		diff, available := gitInfo["diff"].(string)
		// The workspace response also carries an empty diff on a failed Git
		// read. Only a successful read sets the completeness flag.
		upstream, read := gitInfo["diff_incomplete"].(bool)
		diffCut = !available || !read || upstream
		if strings.TrimSpace(diff) != "" {
			shown, cut := takePreview(diff, maxLosslessPreviewBytes)
			diffCut = diffCut || cut
			outboundPrompt += "\n\n[Workspace Git Diff]\n```diff\n" + shown + "\n```"
		}
	}

	models := a.studio.models()
	byRoute := map[string]studioModel{}
	for _, m := range models {
		byRoute[m.Route] = m
	}
	for _, st := range in.Seats {
		if _, ok := byRoute[st.Route]; !ok {
			http.Error(w, fmt.Sprintf("unknown model route %q", st.Route), 400)
			return
		}
	}
	for _, st := range in.PeerSeats {
		if _, ok := byRoute[st.Route]; !ok {
			http.Error(w, fmt.Sprintf("unknown peer model route %q", st.Route), 400)
			return
		}
	}

	trimmedTID := strings.TrimSpace(in.ThreadID)
	runID := "run-" + rand.Text()[:16]
	threadID := trimmedTID
	if threadID == "" || len(threadID) > 40 || !strings.HasPrefix(threadID, "th-") || !cliSessionIDRe.MatchString(threadID) {
		threadID = "th-" + rand.Text()[:12]
	}
	var acquiredRoles []string
	for _, st := range in.Seats {
		if !a.studio.tryAcquireSeatRun(threadID, st.Role, runID) {
			for _, rName := range acquiredRoles {
				a.studio.releaseSeatRun(threadID, rName, runID)
			}
			http.Error(w, fmt.Sprintf("seat %s is already busy in this session", st.Role), http.StatusConflict)
			return
		}
		acquiredRoles = append(acquiredRoles, st.Role)
	}
	defer func() {
		for _, rName := range acquiredRoles {
			a.studio.releaseSeatRun(threadID, rName, runID)
		}
	}()
	// Read epochs and history only after all directly addressed seats are reserved.
	startClearSeq := a.studio.snapshotClearSeqs(threadID)
	// A queued follow-up belongs to the original turn's epoch, even if another tab cleared it.
	if e := in.ExpectedClearEpoch; e != nil && (len(in.Seats) != 1 || threadID != trimmedTID || startClearSeq[in.Seats[0].Role] != *e) {
		http.Error(w, "seat clear epoch changed", http.StatusConflict)
		return
	}
	normWorkDir := ""
	if workDir != "" {
		normWorkDir = normalizeWorktreeLockKey(workDir)
	}
	// Build prior thread history per role (respecting /clear watermarks, worktree isolation & per-seat prompts)
	var existingTh *studioThread
	priorByRole := map[string][]chatMessage{}
	if threadID != "" {
		if th := a.studio.getThread(threadID); th != nil {
			existingTh = th
			for idx, turn := range th.Turns {
				turnWT := turn.Worktree
				if turnWT == "" {
					turnWT = th.Worktree
				}
				if normWorkDir != "" && turnWT != "" && normalizeWorktreeLockKey(turnWT) != normWorkDir {
					continue
				}
				for _, st := range turn.Seats {
					if st.Status != "done" || st.Output == "" {
						continue
					}
					if st.ClearEpoch != startClearSeq[st.Role] {
						continue
					}
					clearCut := 0
					if th.ClearedTurnIdx != nil {
						clearCut = th.ClearedTurnIdx[st.Role]
					}
					if idx < max(clearCut, len(th.Turns)-4) {
						continue
					}
					uPrompt := st.Prompt
					if uPrompt == "" {
						uPrompt = turn.Prompt
					}
					key := historyRole(st)
					priorByRole[key] = append(priorByRole[key],
						chatMessage{Role: "user", Content: uPrompt},
						chatMessage{Role: "assistant", Content: st.Output},
					)
				}
			}
		}
	}

	reqPerm := in.Permission
	permDowngraded := false
	if reqPerm == "workspace" && len(in.Seats) == 1 && !strings.HasPrefix(in.Seats[0].Route, "cli:") {
		reqPerm = "read_only"
	}
	if reqPerm == "workspace" && workDir != "" {
		if a.studio.tryAcquireWorktreeWrite(workDir, runID) {
			defer a.studio.releaseWorktreeWrite(workDir, runID)
		} else {
			reqPerm = "read_only"
			permDowngraded = true
		}
	}
	a.studio.markThreadRun(threadID, 1)
	defer a.studio.markThreadRun(threadID, -1)
	flagshipTrio := isDefaultFlagshipTrio(in.Seats)
	mode := resolvedStreamMode(in, existingThreadMode(existingTh))
	locale := in.Locale
	if locale == "" {
		locale = a.locale
	}
	grade := evaluateProvenanceGrade(models, in.Seats)

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	sse := &sseWriter{w: w, flush: flush, pureCollab: in.PureCollab, request: r}

	var initEnvelopes []protocol.Envelope
	if briefEnv, ok := mintBusEnvelope(runID, "brief", "user", "*", "brief", cleanPrompt); ok {
		initEnvelopes = append(initEnvelopes, briefEnv)
	}

	runCtx, endRun := a.controls.beginRun(r.Context(), runID)
	defer endRun()
	seatCtxs, seatCancels, seatExecIDs := a.beginDrafts(runCtx, runID, in.Seats)
	metaSeats := make([]map[string]string, len(in.Seats))
	for i, st := range in.Seats {
		m := byRoute[st.Route]
		mdl := normalizeModelChoice(st.Model, m.ActiveModel)
		eff := normalizeModelChoice(st.Effort, m.DefaultEffort)
		strength := streamEffort(st.Route, mdl, eff)
		metaSeats[i] = map[string]string{
			"exec_id": seatExecIDs[i], "role": st.Role, "route": st.Route, "label": m.Label, "provider": m.Provider, "model": mdl, "effort": eff, "requested_effort": strength.RequestedEffort, "effective_effort": strength.EffectiveEffort, "effort_note": strength.EffortNote,
		}
		if mode := collabMode(st.Route, in.PureCollab, len(in.Seats) > 1); mode != "" {
			metaSeats[i]["pure_collab_mode"] = mode
		}
	}
	sse.send("meta", map[string]any{
		"clear_seq":             startClearSeq,
		"pure_collab":           in.PureCollab,
		"thread_id":             threadID,
		"run_id":                runID,
		"mode":                  mode,
		"pipeline":              in.Pipeline,
		"files":                 attachedFiles,
		"skipped_files":         skippedFiles,
		"permission_downgraded": permDowngraded,
		"redacted":              redactedChanged,
		"redacted_prompt":       cleanPrompt,
		"redaction_counts":      map[string]int{"secrets": secretCount, "paths": pathCount},
		"independence_grade":    grade,
		"seats":                 metaSeats,
	})
	sse.send("phase", map[string]any{"phase": "draft", "step": 1})
	for _, env := range initEnvelopes {
		sse.send("envelope", env)
	}

	peerBridge := a.maybeOpenLeadPeerBridge(seatCtxs[0], sse, threadID, runID, locale, workDir, in, byRoute, priorByRole, startClearSeq)
	if peerBridge != nil {
		defer a.closeLeadPeerBridge(peerBridge)
	}
	results := make([]threadSeatTurn, len(in.Seats))
	specs := a.streamSpecs(in, streamInputs{
		threadID: threadID, workDir: workDir, normWorkDir: normWorkDir, permission: reqPerm, mode: mode, locale: locale,
		prompt: outboundPrompt, flagship: flagshipTrio, thread: existingTh, history: priorByRole, models: byRoute, bridge: peerBridge,
	})
	batchErr := a.preparePeerDrafts(runCtx, specs, runID, startClearSeq)
	callerDraftEnvs := make([]*protocol.Envelope, len(in.Seats))
	var wg sync.WaitGroup
	for i, seat := range in.Seats {
		i, seat := i, seat
		seatCtx := b02Request(seatCtxs[i], "stream", trimmedTID, in.CommandID, in)
		execID := seatExecIDs[i]
		m := byRoute[seat.Route]
		mdl, eff := specs[i].Model, specs[i].Effort
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer seatCancels[i]()
			started := time.Now()
			execSpec := specs[i]
			var continuations int
			execSpec.peerContinuations = &continuations
			effPerm := execSpec.Permission
			strength := streamEffort(seat.Route, mdl, eff)
			execSpec.Process = sse.startSeat(a.studio, execSpec.peerRound != nil, map[string]any{"role": seat.Role, "route": seat.Route, "model": mdl, "effort": eff, "requested_effort": strength.RequestedEffort, "effective_effort": strength.EffectiveEffort, "effort_note": strength.EffortNote, "permission": effPerm, "exec_id": execID})
			var outBuf, reasonBuf strings.Builder
			var bufMu sync.Mutex
			const maxSeatBytes = 2 << 20
			if i == 0 && peerBridge != nil {
				peerBridge.setCallerTrace(execID, func(chunk string) { appendBoundedLocked(&bufMu, &reasonBuf, chunk, maxSeatBytes) })
			}
			reportedTokens, reportedCached, reportedHasCached := 0, 0, false
			execSpec.OnUsage = func(u seatUsage) {
				applySeatUsage(&reportedTokens, &reportedCached, &reportedHasCached, u)
			}
			peerBridge.augmentLeadSpec(a.listenAddr, &execSpec)
			execSpec.confirmOllama = a.ollamaPrompt(in, sse, execID)
			err := batchErr
			if err == nil {
				err = a.execMeshStream(seatCtx, execSpec, peerBridge, func(chunk string, reasoning bool) {
					if reasoning {
						appendBoundedLocked(&bufMu, &reasonBuf, chunk, maxSeatBytes)
					} else {
						appendBoundedLocked(&bufMu, &outBuf, chunk, maxSeatBytes)
					}
					sse.send("delta", map[string]any{"role": seat.Role, "chunk": chunk, "reasoning": reasoning, "exec_id": execID})
				})
			}
			timedOut := errors.Is(err, context.DeadlineExceeded) || errors.Is(seatCtx.Err(), context.DeadlineExceeded)
			if i == 0 && peerBridge != nil {
				if seatCtx.Err() != nil {
					seatCancels[i]()
				}
				a.closeLeadPeerBridge(peerBridge)
			}
			seatStopped := !a.endSeat(seatCtx, err) || errors.Is(seatCtx.Err(), context.Canceled)
			elapsed := time.Since(started).Milliseconds()
			status, errMsg := "done", ""
			if timedOut {
				status, errMsg = "error", peerTimeoutErrorMessage(locale)
			} else if seatStopped {
				status = "stopped"
			} else if err != nil {
				status, errMsg = "error", redact.RedactCrashText(err.Error())
				if peerBridge != nil {
					errMsg = peerBridge.scrubMeshText(errMsg)
				}
			}
			bufMu.Lock()
			finalReason, finalOut := reasonBuf.String(), outBuf.String()
			bufMu.Unlock()
			results[i] = threadSeatTurn{effortReceipt: strength,
				PeerContinuations: continuations,
				Role:              seat.Role, Route: seat.Route, Label: m.Label, Model: mdl, Effort: eff, Provider: effectiveSeatProvider(m, mdl),
				Status: status, Reasoning: finalReason, Output: finalOut, Error: errMsg, ElapsedMS: elapsed,
				Tokens: reportedTokens, CachedTokens: reportedCached, HasCachedTokens: reportedHasCached, ClearEpoch: startClearSeq[seat.Role],
			}
			if status == "done" && len(finalOut) > 0 {
				if pEnv, ok := mintBusEnvelope(runID, "draft", seat.Role, "*", "proposal", finalOut); ok {
					envCopy := pEnv
					callerDraftEnvs[i] = &envCopy
					sse.send("envelope", pEnv)
				}
			}
			sse.seatDone(seatCtx, map[string]any{"requested_effort": strength.RequestedEffort, "effective_effort": strength.EffectiveEffort, "effort_note": strength.EffortNote,
				"role":       seat.Role,
				"status":     status,
				"elapsed_ms": elapsed,
				"error":      errMsg,
				"error_code": ollamaCode(err),
				"exec_id":    execID,
			})
		}()
	}
	wg.Wait()
	if peerBridge != nil {
		a.closeLeadPeerBridge(peerBridge)
	}
	for _, ce := range callerDraftEnvs {
		if ce != nil {
			initEnvelopes = append(initEnvelopes, *ce)
		}
	}
	results, initEnvelopes = peerBridge.mergeIntoTurn(results, initEnvelopes)

	complete := runCtx.Err() == nil
	seenSeat := map[string]bool{}
	var doneSeats []streamSeatReq
	for _, sr := range results {
		if sr.Status != "done" || strings.TrimSpace(sr.Output) == "" {
			complete = false
			continue
		}
		if !seenSeat[sr.Role] && sr.Route != "" {
			seenSeat[sr.Role] = true
			doneSeats = append(doneSeats, streamSeatReq{Role: sr.Role, Route: sr.Route, Model: sr.Model, Effort: sr.Effort})
		}
	}
	if len(doneSeats) > 1 {
		grade = evaluateProvenanceGrade(models, doneSeats)
	}
	if !complete && grade == "cross_vendor_independent" {
		grade = "assisted_review"
	}
	turn := threadTurn{
		ID:        "turn-" + rand.Text()[:10],
		RunID:     runID,
		Worktree:  workDir,
		Prompt:    a.studio.scrubLocalText(cleanPrompt),
		Files:     attachedFiles,
		Redacted:  redactedChanged,
		Mode:      mode,
		Pipeline:  effectiveTurnPipeline(in.Pipeline, peerBridge),
		Grade:     grade,
		CreatedAt: time.Now().UTC(),
		Seats:     results,
		Envelopes: initEnvelopes,
	}
	turn.InputSHA256 = wholeFileDigest(outboundPrompt)
	turn.Gaps.Attachments = len(skippedFiles) > 0
	turn.Gaps.Diff = diffCut
	stampReviewGaps(&turn.Gaps, cleanPrompt, "", "", results, nil)
	turn.Truncated = turn.Gaps.blocksAccept()
	freezeStreamQuorum(peerBridge, in, &turn, specs[0].peerRound)
	th, saveErr := a.studio.tryUpsertTurnWithClearSnapshot(threadID, mode, workDir, turn, startClearSeq)
	allPersisted := saveErr == nil
	lc := *newDefaultLifecycle()
	if saveErr != nil {
		complete = false
		sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(saveErr.Error())})
	} else {
		var lcErr error
		lc, lcErr = a.studio.tryRecordTurnLifecycle(th.ID, cleanPrompt, turn.Pipeline, results)
		if lcErr != nil {
			allPersisted = false
			complete = false
			if cur := a.studio.getThread(th.ID); cur != nil && cur.Lifecycle != nil {
				lc = *cur.Lifecycle
			}
			sse.send("error", map[string]string{"message": "lifecycle persistence failed: " + redact.RedactCrashText(lcErr.Error())})
		}
	}
	if allPersisted && turn.Pipeline == "converge" {
		drafts := turn.Quorum.drafts(results)
		if !complete || len(drafts) < 2 || runCtx.Err() != nil {
			sse.send("error", map[string]string{"message": "quorum_incomplete"})
			complete = false
		} else {
			convOK, convSaveErr := a.runCrossExamAndVerdict(runCtx, sse, th.ID, runID, locale, workDir, drafts, byRoute, runID, turn.Quorum.ChairRole, turn.Quorum.Topic)
			if convSaveErr != nil {
				allPersisted = false
			}
			if !convOK {
				complete = false
				if grade == "cross_vendor_independent" {
					grade = "assisted_review"
					a.studio.setTurnGrade(th.ID, runID, grade)
				}
			}
			if updated := a.studio.getThread(th.ID); updated != nil && updated.Lifecycle != nil {
				lc = *updated.Lifecycle
			}
		}
	}
	a.recordStreamAuditAndSeal(runID, cleanPrompt, grade, complete, results)
	a.saveEncryptedWebTranscript(runID, cleanPrompt, results, complete)

	sse.send("done", map[string]any{
		"thread_id":          th.ID,
		"thread_title":       th.Title,
		"run_id":             runID,
		"independence_grade": grade,
		"complete":           complete,
		"persisted":          allPersisted,
		"sealable":           allPersisted && ledgerCloseError(a.studio.getThread(th.ID)) == nil,
		"lifecycle":          lc,
	})
}
