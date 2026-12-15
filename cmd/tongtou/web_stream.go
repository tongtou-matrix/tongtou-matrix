package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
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
	ThreadID   string          `json:"thread_id,omitempty"`
	Worktree   string          `json:"worktree,omitempty"`
	Prompt     string          `json:"prompt"`
	Mode       string          `json:"mode"`               // "solo" | "trio" | "quad"
	Pipeline   string          `json:"pipeline,omitempty"` // "blind" | "converge"
	Permission string          `json:"permission,omitempty"`
	Redact     *bool           `json:"redact,omitempty"`
	AttachDiff bool            `json:"attach_diff,omitempty"`
	Files      []string        `json:"files,omitempty"`
	Locale     string          `json:"locale,omitempty"`
	Seats      []streamSeatReq `json:"seats"`
	PeerSeats  []streamSeatReq `json:"peer_seats,omitempty"`
}

type sseWriter struct {
	mu    sync.Mutex
	w     http.ResponseWriter
	flush http.Flusher
}

func (s *sseWriter) send(event string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, b)
	s.flush.Flush()
}

func (a *webApp) serveStream(w http.ResponseWriter, r *http.Request) {
	var in streamRequest
	if !readJSON(w, r, &in) {
		return
	}
	rawPrompt := strings.TrimSpace(in.Prompt)
	if rawPrompt == "" {
		http.Error(w, "prompt required", 400)
		return
	}
	if len(in.Seats) == 0 || len(in.Seats) > 4 {
		http.Error(w, "1 to 4 seats required", 400)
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
		var scrubbed string
		if localOnly {
			scrubbed = a.studio.scrubLocalText(rawPrompt)
		} else {
			scrubbed = a.studio.scrubText(rawPrompt)
		}
		if !localOnly {
			if cleaned, err := cleanWebLog(scrubbed); err == nil {
				cleanPrompt = cleaned
			} else {
				cleanPrompt = scrubbed
			}
		} else {
			cleanPrompt = scrubbed
		}
		redactedChanged = cleanPrompt != rawPrompt
		secretCount = max(0, strings.Count(cleanPrompt, "[REDACTED]")-strings.Count(rawPrompt, "[REDACTED]"))
		pathCount = max(0, strings.Count(cleanPrompt, "[PATH]")-strings.Count(rawPrompt, "[PATH]"))
	}

	workDir := a.studio.resolveSafeWorktree(in.Worktree)
	outboundPrompt := cleanPrompt
	var attachedFiles []string
	if workDir != "" && len(in.Files) > 0 {
		for _, rel := range in.Files {
			if len(attachedFiles) >= 4 {
				break
			}
			if content, ferr := readSafeWorkspaceFile(workDir, a.state.dir, rel); ferr == nil {
				attachedFiles = append(attachedFiles, rel)
				outboundPrompt += "\n\n[Attached File: " + rel + "]\n```\n" + content + "\n```"
			}
		}
	}
	if in.AttachDiff && workDir != "" {
		gitInfo := inspectWorkspaceGit(r.Context(), workDir)
		if diff, _ := gitInfo["diff"].(string); strings.TrimSpace(diff) != "" {
			if len(diff) > 12000 {
				diff = diff[:12000] + "\n... [diff truncated]"
			}
			outboundPrompt += "\n\n[Workspace Git Diff]\n```diff\n" + diff + "\n```"
		}
	}

	models := a.studio.models()
	byRoute := map[string]studioModel{}
	for _, m := range models {
		byRoute[m.Route] = m
	}

	// Build prior thread history per role for multi-turn continuity
	var existingTh *studioThread
	priorByRole := map[string][]chatMessage{}
	if in.ThreadID != "" {
		if th := a.studio.getThread(in.ThreadID); th != nil {
			existingTh = th
			start := max(0, len(th.Turns)-4)
			for _, turn := range th.Turns[start:] {
				for _, st := range turn.Seats {
					if st.Status == "done" && st.Output != "" {
						priorByRole[st.Role] = append(priorByRole[st.Role],
							chatMessage{Role: "user", Content: turn.Prompt},
							chatMessage{Role: "assistant", Content: st.Output},
						)
					}
				}
			}
		}
	}

	runID := "run-" + rand.Text()[:16]
	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" || len(threadID) > 40 || !strings.HasPrefix(threadID, "th-") || !cliSessionIDRe.MatchString(threadID) {
		threadID = "th-" + rand.Text()[:12]
	}
	a.studio.markThreadRun(threadID, 1)
	defer a.studio.markThreadRun(threadID, -1)
	flagshipTrio := isDefaultFlagshipTrio(in.Seats)
	mode := in.Mode
	if mode == "" {
		if len(in.Seats) == 1 {
			mode = "solo"
		} else if len(in.Seats) == 4 {
			mode = "quad"
		} else {
			mode = "trio"
		}
	}
	locale := in.Locale
	if locale == "" {
		locale = a.locale
	}
	grade := evaluateProvenanceGrade(models, in.Seats)

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	sse := &sseWriter{w: w, flush: flush}

	var initEnvelopes []protocol.Envelope
	if briefEnv, ok := mintBusEnvelope(runID, "brief", "user", "*", "brief", cleanPrompt); ok {
		initEnvelopes = append(initEnvelopes, briefEnv)
	}

	metaSeats := make([]map[string]string, len(in.Seats))
	for i, st := range in.Seats {
		m := byRoute[st.Route]
		mdl := normalizeModelChoice(st.Model, m.ActiveModel)
		eff := normalizeModelChoice(st.Effort, m.DefaultEffort)
		metaSeats[i] = map[string]string{
			"role": st.Role, "route": st.Route, "label": m.Label, "provider": m.Provider, "model": mdl, "effort": eff,
		}
	}
	sse.send("meta", map[string]any{
		"thread_id":          threadID,
		"run_id":             runID,
		"mode":               mode,
		"pipeline":           in.Pipeline,
		"files":              attachedFiles,
		"redacted":           redactedChanged,
		"redacted_prompt":    cleanPrompt,
		"redaction_counts":   map[string]int{"secrets": secretCount, "paths": pathCount},
		"independence_grade": grade,
		"seats":              metaSeats,
	})
	sse.send("phase", map[string]any{"phase": "draft", "step": 1})
	for _, env := range initEnvelopes {
		sse.send("envelope", env)
	}

	peerBridge := a.maybeOpenLeadPeerBridge(r.Context(), sse, threadID, runID, locale, workDir, in, byRoute, priorByRole)
	if peerBridge != nil {
		defer a.closeLeadPeerBridge(peerBridge)
	}
	results := make([]threadSeatTurn, len(in.Seats))
	var wg sync.WaitGroup
	for i, seat := range in.Seats {
		i, seat := i, seat
		m := byRoute[seat.Route]
		mdl := normalizeModelChoice(seat.Model, m.ActiveModel)
		eff := normalizeModelChoice(seat.Effort, m.DefaultEffort)
		wg.Add(1)
		go func() {
			defer wg.Done()
			seatCtx, cancelSeat := context.WithCancel(r.Context())
			a.studio.registerSeatCancel(runID, seat.Role, cancelSeat)
			defer func() {
				cancelSeat()
				a.studio.clearSeatCancel(runID, seat.Role)
			}()
			started := time.Now()
			effPerm := capabilityAwarePermission(in.Permission, seat.Route, len(in.Seats), i, seat.Role)
			seatPrompt := a.studio.consumeSwapBrief(threadID, seat.Role) + prependLifecycleContext(existingTh, seat.Role, outboundPrompt)
			sse.send("seat_start", map[string]any{"role": seat.Role, "route": seat.Route, "model": mdl, "effort": eff, "permission": effPerm})
			var outBuf, reasonBuf strings.Builder
			reportedTokens := 0
			execSpec := seatExecSpec{
				ThreadID: threadID, Role: seat.Role, Route: seat.Route, Model: mdl, Effort: eff,
				OnUsage:    func(inTok, outTok int) { reportedTokens = max(reportedTokens, inTok+outTok) },
				System:     roleSystemPromptForSeat(seat.Role, seat.Route, mode, effPerm, locale, flagshipTrio),
				Prompt:     seatPrompt, History: priorByRole[seat.Role], Permission: effPerm, WorkDir: workDir, Locale: locale,
			}
			peerBridge.augmentLeadSpec(a.listenAddr, &execSpec)
			err := a.execSeatStream(seatCtx, execSpec, func(chunk string, reasoning bool) {
				const maxSeatBytes = 2 << 20
				if reasoning {
					if reasonBuf.Len() < maxSeatBytes {
						reasonBuf.WriteString(chunk)
					}
				} else {
					if outBuf.Len() < maxSeatBytes {
						outBuf.WriteString(chunk)
					}
				}
				sse.send("delta", map[string]any{"role": seat.Role, "chunk": chunk, "reasoning": reasoning})
			})
			elapsed := time.Since(started).Milliseconds()
			status := "done"
			errMsg := ""
			if err != nil {
				if seatCtx.Err() != nil {
					status = "stopped"
				} else {
					status = "error"
					errMsg = redact.RedactCrashText(err.Error())
				}
			}
			results[i] = threadSeatTurn{
				Role: seat.Role, Route: seat.Route, Label: m.Label, Model: mdl, Effort: eff, Provider: m.Provider,
				Status: status, Reasoning: reasonBuf.String(), Output: outBuf.String(), Error: errMsg, ElapsedMS: elapsed, Tokens: reportedTokens,
			}
			if status == "done" && outBuf.Len() > 0 {
				if pEnv, ok := mintBusEnvelope(runID, "draft", seat.Role, "*", "proposal", outBuf.String()); ok {
					sse.send("envelope", pEnv)
				}
			}
			sse.send("seat_done", map[string]any{
				"role":       seat.Role,
				"status":     status,
				"elapsed_ms": elapsed,
				"error":      errMsg,
			})
		}()
	}
	wg.Wait()
	results, initEnvelopes = peerBridge.mergeIntoTurn(results, initEnvelopes)

	complete := true
	for _, sr := range results {
		if sr.Status != "done" {
			complete = false
		}
	}
	for _, sr := range results {
		if sr.Status == "done" && sr.Output != "" {
			if pEnv, ok := mintBusEnvelope(runID, "draft", sr.Role, "*", "proposal", sr.Output); ok {
				initEnvelopes = append(initEnvelopes, pEnv)
			}
		}
	}
	turn := threadTurn{
		ID:        "turn-" + rand.Text()[:10],
		RunID:     runID,
		Prompt:    cleanPrompt,
		Files:     attachedFiles,
		Redacted:  redactedChanged,
		Mode:      mode,
		Pipeline:  in.Pipeline,
		Grade:     grade,
		CreatedAt: time.Now().UTC(),
		Seats:     results,
		Envelopes: initEnvelopes,
	}
	th := a.studio.upsertTurnWithWorktree(threadID, mode, workDir, turn)
	lc := a.studio.recordTurnLifecycle(th.ID, cleanPrompt, in.Pipeline, results)
	if in.Pipeline == "converge" && len(results) > 1 && complete && r.Context().Err() == nil {
		a.runCrossExamAndVerdict(r.Context(), sse, th.ID, runID, locale, workDir, results, byRoute)
		if updated := a.studio.getThread(th.ID); updated != nil && updated.Lifecycle != nil {
			lc = *updated.Lifecycle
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
		"sealable":           true,
		"lifecycle":          lc,
	})
}

func (a *webApp) recordStreamAuditAndSeal(runID, cleanPrompt, grade string, complete bool, seats []threadSeatTurn) {
	summary := make([]map[string]string, len(seats))
	for i, s := range seats {
		summary[i] = map[string]string{
			"role":          s.Role,
			"route":         s.Route,
			"status":        s.Status,
			"prompt_sha256": digestHex([]byte(cleanPrompt)),
			"output_sha256": digestHex([]byte(s.Output)),
		}
	}
	if payload, err := json.Marshal(summary); err == nil {
		state := "complete"
		if !complete {
			state = "partial"
		}
		rec := observe.TaskRecord{TaskID: runID, StageID: "stream", State: state, LeadSeat: "lead"}
		_, _ = a.state.audit.Append(rec, "studio.stream", "tongtou", string(payload))
	}
	sealDoc := map[string]any{
		"run_id":             runID,
		"independence_grade": grade,
		"complete":           complete,
		"prompt_sha256":      digestHex([]byte(cleanPrompt)),
		"seats":              seats,
		"sealed_candidate":   true,
	}
	if raw, err := json.Marshal(sealDoc); err == nil {
		a.runs.mu.Lock()
		a.runs.expire(time.Now())
		a.runs.results[runID] = sealedCandidate{data: raw, expires: time.Now().Add(2 * time.Hour)}
		a.runs.mu.Unlock()
	}
}

func (a *webApp) serveSynthesize(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID string `json:"thread_id"`
		RunID    string `json:"run_id"`
		Route    string `json:"route"`
		Model    string `json:"model,omitempty"`
		Locale   string `json:"locale,omitempty"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	th := a.studio.getThread(in.ThreadID)
	if th == nil || len(th.Turns) == 0 {
		http.Error(w, "thread turn not found", 404)
		return
	}
	target, synthSeats := collectThreadMultiSeatDrafts(th, in.RunID)
	if target == nil {
		http.Error(w, "run not found", 404)
		return
	}
	if len(synthSeats) == 0 {
		synthSeats = target.Seats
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
		if s.Output == "" {
			continue
		}
		b.WriteString("### " + s.Role + " (" + s.Label + ")\n")
		out := s.Output
		if len(out) > 4000 {
			out = out[:4000] + "\n…"
		}
		b.WriteString(out + "\n\n")
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	sse := &sseWriter{w: w, flush: flush}
	var synth strings.Builder
	err := a.execSeatStream(r.Context(), seatExecSpec{
		Role:       "lead",
		Route:      route,
		Model:      in.Model,
		System:     "You are the Lead synthesizer. Merge all seats into one crisp, decisive Markdown conclusion.",
		Prompt:     b.String(),
		Permission: "read_only",
		WorkDir:    a.studio.resolveSafeWorktree(th.Worktree),
		Locale:     locale,
	}, func(chunk string, reasoning bool) {
		if !reasoning {
			synth.WriteString(chunk)
		}
		sse.send("delta", map[string]any{"chunk": chunk, "reasoning": reasoning})
	})
	if err != nil && r.Context().Err() == nil {
		sse.send("error", map[string]string{"message": redact.RedactCrashText(err.Error())})
		return
	}
	a.studio.setSynthesis(th.ID, target.RunID, synth.String())
	sse.send("done", map[string]any{"ok": true, "run_id": target.RunID})
}

func (a *webApp) serveStopSeat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RunID string `json:"run_id"`
		Role  string `json:"role"`
	}
	if !readJSON(w, r, &in) || in.RunID == "" || in.Role == "" {
		http.Error(w, "run_id and role required", 400)
		return
	}
	stopped := a.studio.cancelSeat(in.RunID, in.Role)
	jsonReply(w, map[string]any{"ok": true, "stopped": stopped})
}
