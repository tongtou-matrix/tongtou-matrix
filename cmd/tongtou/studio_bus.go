package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type seatVoteRecord struct {
	Role     string `json:"role"`
	Label    string `json:"label"`
	Provider string `json:"provider"`
	Verdict  string `json:"verdict"` // "ACCEPT" | "CONTEST"
	Blockers int    `json:"blockers"`
	SHA25616 string `json:"sha256_16"`
	Note     string `json:"note,omitempty"`
}

func sanitizeEnvelopeSummary(raw string) string {
	clean := redact.RedactCrashText(raw)
	var b strings.Builder
	for _, r := range clean {
		if unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	s := strings.TrimSpace(b.String())
	if s == "" {
		s = "(empty)"
	}
	return truncateUTF8(s, protocol.MaxSummaryBytes-64)
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	for i := range s {
		if i > maxBytes {
			return s[:prevRuneStart(s, i)]
		}
	}
	return s[:maxBytes]
}

func prevRuneStart(s string, idx int) int {
	for i := idx - 1; i >= 0; i-- {
		if (s[i] & 0xC0) != 0x80 {
			return i
		}
	}
	return 0
}

// mintBusEnvelope creates and strictly validates a #1 pkg/protocol.Envelope for cross-seat communication.
func mintBusEnvelope(taskID, stageID, fromSeat, toSeat, kind, body string) (protocol.Envelope, bool) {
	if taskID == "" {
		taskID = "task-local"
	}
	env := protocol.Envelope{
		SchemaVersion:  protocol.SchemaVersion,
		EnvelopeID:     "env-" + rand.Text()[:14],
		TaskID:         taskID,
		StageID:        stageID,
		FromSeat:       fromSeat,
		ToSeat:         toSeat,
		Kind:           kind,
		DataClass:      protocol.DataClassP2,
		Summary:        sanitizeEnvelopeSummary(body),
		ArtifactSHA256: digestHex([]byte(body)),
		CreatedAt:      time.Now().UTC(),
	}
	if err := env.Validate(); err != nil {
		return protocol.Envelope{}, false
	}
	return env, true
}

// sealCaliberASynthesis computes the canonical #2 internal/seal Caliber-A sha256_16 digest
// and runs semantic evasion lint on a converged synthesis draft.
func sealCaliberASynthesis(runID, synthesis string) (sha16 string, evasions []string) {
	norm := strings.ReplaceAll(synthesis, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	evasions = seal.FindEvasionPhrases(norm)
	// Filter out accidental footer anchor collisions if any line starts with path:/sha256_16:
	lines := strings.Split(norm, "\n")
	for i, ln := range lines {
		if strings.HasPrefix(ln, "path:") || strings.HasPrefix(ln, "path=") ||
			strings.HasPrefix(ln, "sha256_16:") || strings.HasPrefix(ln, "sha256_16=") {
			lines[i] = " " + ln
		}
	}
	_, res, err := seal.SealBytes([]byte(strings.Join(lines, "\n")), "/tongtou/verdict/"+runID+".md")
	if err != nil {
		return digestHex([]byte(norm))[:16], evasions
	}
	return res.SHA256_16, evasions
}

func effectiveSeatProvider(m studioModel, selectedModel string) string {
	mdl := strings.ToLower(strings.TrimSpace(selectedModel))
	if strings.HasPrefix(mdl, "claude") || mdl == "sonnet" || mdl == "opus" || mdl == "haiku" {
		return "anthropic"
	}
	if m.Custom || m.VendorFamily != "" {
		return adapter.InferVendorFamily(adapter.ProviderSpec{ID: m.Name, VendorFamily: m.VendorFamily}, selectedModel)
	}
	return m.Provider
}

// evaluateProvenanceGrade binds #4 internal/provenance directly to Web multi-seat configurations.
func evaluateProvenanceGrade(models []studioModel, seats []streamSeatReq) string {
	if len(seats) <= 1 {
		return "solo"
	}
	byRoute := map[string]studioModel{}
	for _, m := range models {
		byRoute[m.Route] = m
	}
	allSim := true
	for _, st := range seats {
		if byRoute[st.Route].Provider != "simulated" {
			allSim = false
		}
	}
	if allSim {
		return "simulated"
	}
	for _, st := range seats {
		if byRoute[st.Route].Provider == "simulated" {
			return "mixed_demo"
		}
	}
	leadM := byRoute[seats[0].Route]
	leadProv := effectiveSeatProvider(leadM, seats[0].Model)
	author := provenance.AuthorRecordV2{
		OriginSeat:      seats[0].Role,
		AuthorProviders: []string{leadProv},
		AuthorAccounts:  []string{leadM.Route + ":" + leadProv},
		NestedStatus:    provenance.NestedNone,
		ProviderTrust:   provenance.ProviderTrustOfficial,
		TransportKind:   "studio",
	}
	seenProv := map[string]bool{leadProv: true}
	distinctAll := true
	for _, rev := range seats[1:] {
		m := byRoute[rev.Route]
		revProv := effectiveSeatProvider(m, rev.Model)
		vote := provenance.ReviewVoteV2{
			SeatRole:      rev.Role,
			ProviderID:    revProv,
			AccountID:     m.Route + ":" + revProv,
			NestedStatus:  provenance.NestedNone,
			ProviderTrust: provenance.ProviderTrustOfficial,
			TransportKind: "studio",
		}
		if !provenance.EligibleReviewer(author, vote) {
			return "same_vendor_warning"
		}
		if seenProv[revProv] {
			distinctAll = false
		}
		seenProv[revProv] = true
	}
	if distinctAll {
		for _, st := range seats {
			if byRoute[st.Route].Custom {
				return "custom_gateway_independent"
			}
		}
		return "cross_vendor_independent"
	}
	return "assisted_review"
}

// saveEncryptedWebTranscript writes completed turns into #17 internal/transcript (0600 AEAD).
func (a *webApp) saveEncryptedWebTranscript(runID, cleanPrompt string, seats []threadSeatTurn, complete bool) {
	if a.state == nil || a.state.transcripts == nil {
		return
	}
	turn, err := a.state.transcripts.BeginTurn(transcript.ModeFull)
	if err != nil {
		return
	}
	data, err := json.Marshal(seats)
	if err != nil {
		return
	}
	_, _ = a.state.transcripts.Append(turn, transcript.AppendInput{
		SessionID:         runID,
		RawInput:          cleanPrompt,
		RawOutput:         string(data),
		DeclaredDataClass: protocol.DataClassP2,
		Incomplete:        !complete,
	})
}

// serveHandoff streams a point-to-point message from one seat directly to another seat (FromSeat -> ToSeat).
func (a *webApp) serveHandoff(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID   string `json:"thread_id"`
		RunID      string `json:"run_id"`
		FromRole   string `json:"from_role"`
		ToRole     string `json:"to_role"`
		ToRoute    string `json:"to_route"`
		ToModel    string `json:"to_model,omitempty"`
		ToEffort   string `json:"to_effort,omitempty"`
		Content    string `json:"content"`
		Note       string `json:"note,omitempty"`
		Worktree   string `json:"worktree,omitempty"`
		Permission string `json:"permission,omitempty"`
		Locale     string `json:"locale,omitempty"`
	}
	if !readJSON(w, r, &in) || !validSeatRoleSet[in.FromRole] || !validSeatRoleSet[in.ToRole] || in.ToRoute == "" || strings.TrimSpace(in.Content) == "" {
		http.Error(w, "invalid handoff parameters", 400)
		return
	}
	var mLabel, mProv string
	routeKnown := false
	for _, m := range a.studio.models() {
		if m.Route == in.ToRoute {
			mLabel, mProv = m.Label, m.Provider
			routeKnown = true
			break
		}
	}
	if !routeKnown {
		http.Error(w, "unknown target model route", 400)
		return
	}
	runID := "run-h-" + rand.Text()[:14]
	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" || len(threadID) > 40 || !strings.HasPrefix(threadID, "th-") || !cliSessionIDRe.MatchString(threadID) {
		threadID = "th-" + rand.Text()[:12]
	}
	workDir, wCode, wErr := a.studio.resolveRequestWorktree(in.Worktree, threadID, in.Permission == "workspace")
	if wErr != nil {
		http.Error(w, wErr.Error(), wCode)
		return
	}
	startClearSeq := a.studio.snapshotClearSeqs(threadID)
	execID := runID + ":handoff:" + in.ToRole
	if !a.studio.tryAcquireSeatRun(threadID, in.ToRole, execID) {
		http.Error(w, "seat "+in.ToRole+" is currently busy", http.StatusConflict)
		return
	}
	defer a.studio.releaseSeatRun(threadID, in.ToRole, execID)
	flush, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unavailable", 500)
		return
	}
	select {
	case a.studio.streamSem <- struct{}{}:
		defer func() { <-a.studio.streamSem }()
	default:
		http.Error(w, "too many concurrent streams", 429)
		return
	}
	a.studio.markThreadRun(threadID, 1)
	defer a.studio.markThreadRun(threadID, -1)

	locale := in.Locale
	if locale == "" {
		locale = a.locale
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	sse := &sseWriter{w: w, flush: flush}
	var envs []protocol.Envelope
	if env, ok := mintBusEnvelope(runID, "handoff", in.FromRole, in.ToRole, "handoff", in.Content); ok {
		envs = append(envs, env)
		sse.send("envelope", env)
	}

	var prompt strings.Builder
	if locale == "zh-CN" {
		prompt.WriteString("【点对点席间质询 / 转交】来自 `" + in.FromRole + "` 席位的方案/意见如下，请你（`" + in.ToRole + "`）直接针对性地回应、交叉质疑或完善：\n\n")
	} else {
		prompt.WriteString("[Direct Seat-to-Seat Handoff] Message from `" + in.FromRole + "` to `" + in.ToRole + "`. Respond, challenge, or refine directly:\n\n")
	}
	if strings.TrimSpace(in.Note) != "" {
		prompt.WriteString("附加追问：" + a.studio.scrubText(in.Note) + "\n\n")
	}
	body := a.studio.scrubText(in.Content)
	if len(body) > 6000 {
		body = truncateUTF8(body, 6000) + "\n…"
	}
	prompt.WriteString(body)

	perm := capabilityAwarePermission("read_only", in.ToRoute, 1, 0, in.ToRole)
	if in.Permission == "workspace" && workDir != "" {
		cand := capabilityAwarePermission("workspace", in.ToRoute, 1, 0, in.ToRole)
		if cand == "workspace" && a.studio.tryAcquireWorktreeWrite(workDir, execID) {
			perm = "workspace"
			defer a.studio.releaseWorktreeWrite(workDir, execID)
		}
	}
	hCtx, cancelHandoff := context.WithCancel(r.Context())
	a.studio.registerSeatCancel(execID, in.ToRole, cancelHandoff)
	defer func() {
		cancelHandoff()
		a.studio.clearSeatCancel(execID, in.ToRole)
	}()
	sse.send("seat_start", map[string]any{"role": in.ToRole, "route": in.ToRoute, "model": in.ToModel, "phase": "handoff", "from_role": in.FromRole, "permission": perm, "exec_id": execID})
	started := time.Now()
	var outBuf, reasonBuf strings.Builder
	reportedTokens, reportedCached, reportedHasCached := 0, 0, false
	err := a.execSeatStream(hCtx, seatExecSpec{
		ThreadID:   threadID,
		Role:       in.ToRole,
		Route:      in.ToRoute,
		Model:      in.ToModel,
		Effort:     in.ToEffort,
		OnUsage: func(u seatUsage) {
			applySeatUsage(&reportedTokens, &reportedCached, &reportedHasCached, u)
		},
		System:     roleSystemPrompt(in.ToRole, "trio", locale),
		Prompt:     prompt.String(),
		Permission: perm,
		WorkDir:    workDir,
		Locale:     locale,
	}, func(chunk string, reasoning bool) {
		const maxBytes = 2 << 20
		if reasoning {
			if reasonBuf.Len() < maxBytes {
				reasonBuf.WriteString(chunk)
			}
		} else if outBuf.Len() < maxBytes {
			outBuf.WriteString(chunk)
		}
		sse.send("delta", map[string]any{"role": in.ToRole, "chunk": chunk, "reasoning": reasoning, "phase": "handoff", "exec_id": execID})
	})
	hStopped := !a.studio.clearSeatCancel(execID, in.ToRole) || hCtx.Err() != nil
	elapsed := time.Since(started).Milliseconds()
	status, errMsg := "done", ""
	if hStopped {
		status = "stopped"
	} else if err != nil {
		status, errMsg = "error", redact.RedactCrashText(err.Error())
	}
	if outBuf.Len() > 0 {
		if replyEnv, ok := mintBusEnvelope(runID, "handoff-reply", in.ToRole, in.FromRole, "critique", outBuf.String()); ok {
			envs = append(envs, replyEnv)
			sse.send("envelope", replyEnv)
		}
	}
	seatRes := []threadSeatTurn{{
		Role: in.ToRole, Route: in.ToRoute, Label: mLabel, Model: in.ToModel, Effort: in.ToEffort,
		Provider: mProv, Status: status, Reasoning: reasonBuf.String(), Output: outBuf.String(),
		Error: errMsg, ElapsedMS: elapsed, Tokens: reportedTokens, CachedTokens: reportedCached, HasCachedTokens: reportedHasCached, ClearEpoch: startClearSeq[in.ToRole],
	}}
	handoffTitle := "[⇄ " + in.FromRole + " → " + in.ToRole + "] " + truncateTitle(body)
	complete := status == "done" && strings.TrimSpace(outBuf.String()) != ""
	th, saveErr := a.studio.tryUpsertTurnWithClearSnapshot(threadID, "trio", workDir, threadTurn{
		ID: "turn-" + rand.Text()[:10], RunID: runID, Worktree: workDir, Prompt: handoffTitle, Mode: "trio",
		Pipeline: "handoff", Grade: "assisted_review", CreatedAt: time.Now().UTC(),
		Seats: seatRes, Envelopes: envs,
	}, startClearSeq)
	allPersisted := saveErr == nil
	lc := *newDefaultLifecycle()
	if saveErr != nil {
		complete = false
		sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(saveErr.Error())})
	} else {
		var lcErr error
		lc, lcErr = a.studio.tryRecordTurnLifecycle(th.ID, body, "handoff", seatRes)
		if lcErr != nil {
			allPersisted = false
			complete = false
			if cur := a.studio.getThread(th.ID); cur != nil && cur.Lifecycle != nil {
				lc = *cur.Lifecycle
			}
			sse.send("error", map[string]string{"message": "lifecycle persistence failed: " + redact.RedactCrashText(lcErr.Error())})
		}
	}
	a.recordStreamAuditAndSeal(runID, handoffTitle, "assisted_review", complete, seatRes)
	a.saveEncryptedWebTranscript(runID, handoffTitle, seatRes, complete)

	sse.send("seat_done", map[string]any{"role": in.ToRole, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "handoff", "exec_id": execID})
	sse.send("lifecycle", lc)
	sse.send("done", map[string]any{"ok": complete, "complete": complete, "persisted": allPersisted, "thread_id": th.ID, "run_id": runID, "lifecycle": lc})
}

func existingWorktree(th *studioThread) string {
	if th == nil {
		return ""
	}
	return th.Worktree
}

func (s *studioState) markThreadRun(threadID string, delta int) {
	s.runMu.Lock()
	if s.activeThreadRuns == nil {
		s.activeThreadRuns = make(map[string]int)
	}
	next := s.activeThreadRuns[threadID] + delta
	if next <= 0 {
		delete(s.activeThreadRuns, threadID)
	} else {
		s.activeThreadRuns[threadID] = next
	}
	s.runMu.Unlock()
}

func (s *studioState) hasActiveRun(threadID string) bool {
	s.runMu.RLock()
	defer s.runMu.RUnlock()
	if threadID != "" {
		return s.activeThreadRuns[threadID] > 0
	}
	return len(s.seatCancels) > 0 || len(s.activeThreadRuns) > 0
}

func (s *studioState) consumeSwapBrief(threadID, role string) string {
	if threadID == "" || role == "" {
		return ""
	}
	key := threadID + "|" + role
	s.mu.Lock()
	brief := s.swapBriefs[key]
	delete(s.swapBriefs, key)
	s.mu.Unlock()
	return brief
}

func (s *studioState) recordCrossVendorSwap(threadID, role, fromLabel, toLabel, fromProv, toProv string) (string, string, *protocol.Envelope) {
	s.mu.Lock()
	var th *studioThread
	for _, item := range s.threads {
		if item.ID == threadID {
			th = item
			break
		}
	}
	if th == nil || len(th.Turns) == 0 {
		s.mu.Unlock()
		return "", "", nil
	}
	var sb strings.Builder
	sb.WriteString("[Mid-Task Seat Swap Handoff Brief · role=" + role + " | " + fromLabel + " (" + fromProv + ") -> " + toLabel + " (" + toProv + ")]\n")
	last := th.Turns[len(th.Turns)-1]
	if last.Synthesis != "" {
		sb.WriteString("Latest Converged Synthesis (sha256_16=" + last.SynthesisSHA16 + "):\n" + truncateUTF8(last.Synthesis, 1400) + "\n")
	} else {
		sb.WriteString("Latest Task Prompt: " + truncateUTF8(last.Prompt, 360) + "\n")
		for _, st := range last.Seats {
			if st.Output != "" {
				sb.WriteString("- " + st.Role + " (" + st.Label + "): " + truncateUTF8(st.Output, 420) + "\n")
			}
		}
	}
	brief := sb.String()
	sha16, _ := sealCaliberASynthesis("swap-"+threadID, brief)
	if s.swapBriefs == nil {
		s.swapBriefs = make(map[string]string)
	}
	s.swapBriefs[threadID+"|"+role] = "[Seat Swap Context sha256_16=" + sha16 + "]\n" + brief + "\n"
	var envPtr *protocol.Envelope
	summary := "SEAT_SWAP " + role + ": " + fromLabel + " -> " + toLabel + " (sha256_16=" + sha16 + ")"
	if env, ok := mintBusEnvelope(last.RunID, "brief", "coordinator", role, "handoff", summary); ok {
		th.Turns[len(th.Turns)-1].Envelopes = append(th.Turns[len(th.Turns)-1].Envelopes, env)
		envPtr = &env
	}
	s.saveThreadsLocked()
	s.mu.Unlock()
	return brief, sha16, envPtr
}
