package main

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type seatSwapRequest struct {
	ThreadID   string          `json:"thread_id"`
	Role       string          `json:"role"`
	FromRoute  string          `json:"from_route"`
	FromModel  string          `json:"from_model"`
	ToRoute    string          `json:"to_route"`
	ToModel    string          `json:"to_model"`
	ToEffort   string          `json:"to_effort"`
	Permission string          `json:"permission"`
	Seats      []streamSeatReq `json:"seats"`
}

type swapResult struct {
	kind, digest string
	lifecycle    *threadLifecycle
	envelope     *protocol.Envelope
}

func (a *webApp) applySeatSwap(w http.ResponseWriter, in seatSwapRequest) {
	in.ThreadID = strings.TrimSpace(in.ThreadID)
	models := a.studio.models()
	byRoute := make(map[string]studioModel, len(models))
	for _, m := range models {
		byRoute[m.Route] = m
	}
	from, to := byRoute[in.FromRoute], byRoute[in.ToRoute]
	if !validSeatRoleSet[in.Role] || to.Route == "" || (in.ToModel != "" && !modelName.MatchString(in.ToModel)) {
		http.Error(w, "invalid seat, model or target route", http.StatusBadRequest)
		return
	}
	result, err := a.studio.commitSeatSwap(in, from, to)
	if rep, conflict := isSeatSwapConflict(err); conflict {
		writeHeterogeneityConflict(w, rep)
		return
	}
	if errors.Is(err, errTargetNotFound) {
		http.Error(w, "thread not found", http.StatusNotFound)
		return
	}
	if errors.Is(err, errThreadBusy) {
		http.Error(w, "任务运行中，请先停止当前回合 / Active run in progress; stop the running turn before switching models", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "seat swap checkpoint could not be saved", http.StatusInternalServerError)
		return
	}
	reply := result.response(in, from, to, models)
	if result.digest != "" && a.state != nil && a.state.audit != nil {
		rec := observe.TaskRecord{TaskID: in.ThreadID, StageID: "seat_swap", State: "swapped", LeadSeat: "lead"}
		summary := fmt.Sprintf("role=%s %s->%s sha256_16=%s", in.Role, from.Route, to.Route, result.digest)
		if _, err := a.state.audit.Append(rec, "studio.seat_swap", "tongtou", summary); err != nil {
			reply["warning_zh"] = fmt.Sprint(reply["warning_zh"], " 切换已保存，审计写入失败。")
			reply["warning_en"] = fmt.Sprint(reply["warning_en"], " Swap saved, audit write failed.")
		}
	}
	jsonReply(w, reply)
}

func (r swapResult) response(in seatSwapRequest, from, to studioModel, models []studioModel) map[string]any {
	index := 0
	for i, st := range in.Seats {
		if st.Role == in.Role {
			index = i
			break
		}
	}
	perm := capabilityAwarePermission(in.Permission, to.Route, len(in.Seats), index, in.Role)
	zh, en := "", ""
	if in.Role == "lead" && in.Permission == "workspace" && !to.HasLocalTools {
		zh = "当前主写席为纯对话模式（只读规划/综合，写盘由本地 CLI 席位或编辑器执行）"
		en = "Chat-only lead for planning and synthesis. Use a local CLI seat or editor to write files."
	}
	if noReadOnlyCLI(strings.TrimPrefix(to.Route, "cli:")) {
		zh = "unverified_cli_no_sandbox · 此 CLI 缺少已验证的只读沙箱，无法参与只读收敛，请改用 API。"
		en = "unverified_cli_no_sandbox · Read-only convergence requires a verified CLI or API route."
		if perm == "read_only" {
			perm = "denied"
		}
	}
	msgZH, msgEN := "席位已切换至 "+to.Label, "Seat switched to "+to.Label
	if r.digest != "" {
		msgZH = fmt.Sprintf("席位切换完成 %s → %s · 交接封印 sha256_16=%s", from.Label, to.Label, r.digest)
		msgEN = fmt.Sprintf("Seat switched %s → %s · handoff sha256_16=%s", from.Label, to.Label, r.digest)
	}
	return map[string]any{
		"ok": true, "swap_kind": r.kind, "swap_state": r.kind, "session_preserved": r.kind == "same_vendor_tier" && from.Route == to.Route,
		"handoff_sha16": r.digest, "handoff_sha256_16": r.digest, "envelope": r.envelope, "lifecycle": r.lifecycle,
		"effective_permission": perm, "has_local_tools": to.HasLocalTools, "independence_grade": evaluateProvenanceGrade(models, in.Seats),
		"permission_notice": zh, "warning_zh": zh, "warning_en": en, "message_zh": msgZH, "message_en": msgEN,
	}
}

// Pending maps are immutable once published. Copy before mutation or returning a snapshot.
func cloneSwapThread(src *studioThread) *studioThread {
	th := cloneStudioThread(src)
	if th != nil {
		th.PendingSwapBriefs = maps.Clone(src.PendingSwapBriefs)
		th.PendingSwapSHA16 = maps.Clone(src.PendingSwapSHA16)
		th.PendingSeats = maps.Clone(src.PendingSeats)
		if src.PendingLead != nil {
			lead := *src.PendingLead
			th.PendingLead = &lead
		}
	}
	return th
}

func dropPendingSwap(th *studioThread, role string) {
	th.PendingSwapBriefs = maps.Clone(th.PendingSwapBriefs)
	th.PendingSwapSHA16 = maps.Clone(th.PendingSwapSHA16)
	delete(th.PendingSwapBriefs, role)
	delete(th.PendingSwapSHA16, role)
}

func acknowledgeSwaps(th *studioThread, turn threadTurn) {
	for _, seat := range turn.Seats {
		if seat.Prompt != "" || seat.ClearEpoch < th.ClearSeq[seat.Role] {
			continue
		}
		if seat.Role == "lead" && seat.Route != "" {
			th.PendingLead = nil
		}
		if seat.Route != "" && len(th.PendingSeats) > 0 {
			if _, ok := th.PendingSeats[seat.Role]; ok {
				th.PendingSeats = maps.Clone(th.PendingSeats)
				delete(th.PendingSeats, seat.Role)
			}
		}
		if seat.Status == "done" && strings.TrimSpace(seat.Output) != "" && th.PendingSwapBriefs[seat.Role] != "" {
			dropPendingSwap(th, seat.Role)
		}
	}
}

// A failed call or interrupted stream must not spend the handoff. Acknowledge
// it in the same transaction that persists a successful seat reply.
func (s *studioState) consumeSwapBrief(threadID, role string) string {
	return s.pendingSwapContext(threadID, role, true)
}

func (s *studioState) pendingSwapContext(threadID, role string, includesLifecycle bool) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	th := s.findThreadLocked(threadID)
	if th == nil {
		return ""
	}
	brief, sha := th.PendingSwapBriefs[role], th.PendingSwapSHA16[role]
	if brief == "" {
		return ""
	}
	// After any intervening turn prependLifecycleContext already adds this checkpoint.
	if includesLifecycle && role == "lead" && th.Lifecycle != nil && th.Lifecycle.CompactedBrief == brief && th.ClearedTurnIdx[role] < len(th.Turns) {
		return ""
	}
	return "[Seat Swap Context sha256_16=" + sha + "]\n" + brief + "\n"
}

func (s *studioState) commitSeatSwap(in seatSwapRequest, from, to studioModel) (swapResult, error) {
	models := s.models()
	result := swapResult{kind: "cross_vendor_handoff"}
	if prov := effectiveSeatProvider(from, in.FromModel); prov != "" && prov == effectiveSeatProvider(to, in.ToModel) {
		result.kind = "same_vendor_tier"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isThreadAnySeatBusy(in.ThreadID) || (in.ThreadID == "" && s.hasActiveRun("")) {
		return result, errThreadBusy
	}
	for i, orig := range s.threads {
		if orig.ID != in.ThreadID {
			continue
		}
		if rep, ok := validateSeatSwapHeterogeneityLocked(models, orig, in); !ok {
			return result, seatSwapConflictError{report: rep}
		}
		th := cloneSwapThread(orig)
		if th.Lifecycle == nil {
			th.Lifecycle = newDefaultLifecycle()
		}
		result.lifecycle = th.Lifecycle
		if th.PendingSeats == nil {
			th.PendingSeats = map[string]streamSeatReq{}
		}
		th.PendingSeats[in.Role] = streamSeatReq{Role: in.Role, Route: to.Route, Model: in.ToModel, Effort: validEffort(in.ToEffort)}
		if in.Role == "lead" {
			th.PendingLead = &streamSeatReq{Role: "lead", Route: to.Route, Model: in.ToModel, Effort: validEffort(in.ToEffort)}
		} else if result.kind == "same_vendor_tier" && from.Route == to.Route && in.FromModel == in.ToModel {
			s.invalidateSessionCallbacks(th.ID, in.Role)
			return result, nil
		}
		if result.kind == "cross_vendor_handoff" {
			s.syncThreadClearSeqLocked(th)
			if err := result.stage(th, in, from, to); err != nil {
				return result, err
			}
			clearRoleSessionsLocked(th, in.Role)
		}
		th.UpdatedAt = time.Now().UTC()
		next := promoteThreadToFront(s.threads, i, th)
		if err := s.saveThreadsCandidateLockedWithTarget(next, th.ID, ""); err != nil {
			return result, err
		}
		s.invalidateSessionCallbacks(th.ID, in.Role)
		if result.kind == "cross_vendor_handoff" {
			maps.DeleteFunc(s.pendingSessions, func(k, _ string) bool { return pendingRoleSession(k, th.ID, in.Role) })
		}
		committed := s.findThreadLocked(th.ID)
		result.lifecycle = cloneLifecycle(committed.Lifecycle)
		if in.Role == "lead" && result.digest != "" {
			s.publishClearSeqLocked(committed)
		}
		return result, nil
	}
	if in.ThreadID != "" {
		return result, errTargetNotFound
	}
	if rep, ok := validateSeatSwapHeterogeneityLocked(models, nil, in); !ok {
		return result, seatSwapConflictError{report: rep}
	}
	return result, nil
}

func (r *swapResult) stage(th *studioThread, in seatSwapRequest, from, to studioModel) error {
	role := in.Role
	var brief string
	if role == "lead" {
		if th.ClearSeq[role] == ^uint64(0) {
			return errStaleClearEpoch
		}
		brief = leadCheckpoint(th)
	} else if len(th.Turns) > 0 {
		brief = reviewerSwapBrief(th, role, from.Label, to.Label)
	}
	// Stored CLI output is already credential-scrubbed, but may include local
	// paths that must not be forwarded to a different vendor.
	brief = redact.RedactCrashText(brief)
	digest, _, serr := sealCaliberASynthesis("swap-"+th.ID, brief)
	if serr != nil || digest == "" {
		return evidenceGapErr("caliber seal failed")
	}
	r.digest = digest
	if th.PendingSwapBriefs == nil {
		th.PendingSwapBriefs = make(map[string]string)
	}
	if th.PendingSwapSHA16 == nil {
		th.PendingSwapSHA16 = make(map[string]string)
	}
	th.PendingSwapBriefs[role] = brief
	th.PendingSwapSHA16[role] = r.digest
	if role == "lead" {
		resetSwappedLead(th, in, brief, r.digest)
	}
	if n := len(th.Turns); n > 0 {
		last := &th.Turns[n-1]
		msg := fmt.Sprintf("SEAT_SWAP %s: %s -> %s (sha256_16=%s)", role, from.Label, to.Label, r.digest)
		if env, ok := mintBusEnvelope(last.RunID, "brief", "coordinator", role, "handoff", msg); ok {
			last.Envelopes = append(last.Envelopes, env)
			r.envelope = &env
		}
	}
	return nil
}

func resetSwappedLead(th *studioThread, in seatSwapRequest, brief, sha string) {
	lc := th.Lifecycle
	resetRoleOnCloseLocked(th, lc, "lead")
	if th.ClearSeq == nil {
		th.ClearSeq = make(map[string]uint64)
	}
	th.ClearSeq["lead"]++
	if th.ClearedTurnIdx == nil {
		th.ClearedTurnIdx = make(map[string]int)
	}
	th.ClearedTurnIdx["lead"] = len(th.Turns)
	lc.CompactedBrief, lc.CompactedSHA16 = brief, sha
	if lc.HandoffCleared == nil {
		lc.HandoffCleared = make(map[string]bool)
	}
	lc.HandoffCleared["lead"] = true // folded into this checkpoint, once
	lc.ClaudeLastActiveUnix = maxClaudeActiveUnix(lc.ClaudeLastActive)
	lc.LeadCompactions++
	lc.LeadWindow = leadContextWindowTokens(in.ToRoute, in.ToModel)
	lc.LeadTokens = (len(brief) + 3) / 4
	lc.LeadPct = min(100, lc.LeadTokens*100/lc.LeadWindow)
	lc.LastEvent = fmt.Sprintf("lead → %s · sha256_16=%s", in.ToRoute, sha)
}

// Keep the current checklist separate from prior notes so a second swap
// replaces stale step statuses instead of replaying multiple active steps.
const checkpointHeader = "[Lead handoff checkpoint]\n"

func leadCheckpoint(th *studioThread) string {
	lc := th.Lifecycle
	prior := lc.CompactedBrief
	if rest, ok := strings.CutPrefix(prior, checkpointHeader); ok {
		if _, notes, found := strings.Cut(rest, "\n\n"); found {
			prior = notes
		}
	}
	var steps strings.Builder
	fmt.Fprintf(&steps, "%sActiveStep: %d", checkpointHeader, lc.ActiveStep)
	for _, st := range lc.Steps {
		fmt.Fprintf(&steps, "\n%d. [%s] %s — %s %s", st.Index, st.Status, st.Title, st.Objective, st.SHA25616)
	}
	notes := []string{}
	add := func(section string) {
		if section != "" && !strings.Contains(prior, section) {
			notes = append(notes, section)
		}
	}
	if !lc.HandoffCleared["lead"] && lc.LatestHandoffBrief != "" {
		add("Latest handoff " + lc.LatestHandoffSHA16 + "\n" + lc.LatestHandoffBrief)
	}
	add(latestLeadConclusion(th))
	// Leave room for the new task and CLI preamble. A large turn remains in
	// scrollback. Bind abbreviated material to the original by its digest.
	fresh := strings.Join(notes, "\n\n")
	prior = checkpointExcerpt(prior, (88<<10)-len(fresh))
	if prior != "" {
		notes = append([]string{prior}, notes...)
	}
	return steps.String() + "\n\n" + strings.Join(notes, "\n\n")
}

func checkpointExcerpt(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	keep := (limit - 128) / 2
	if keep <= 0 {
		return "[omitted sha256=" + digestHex([]byte(text)) + "]"
	}
	end := len(text) - keep
	for !utf8.RuneStart(text[end]) {
		end++
	}
	return truncateUTF8(text, keep) + "\n[excerpt · full sha256=" + digestHex([]byte(text)) + "]\n" + text[end:]
}

func latestLeadConclusion(th *studioThread) string {
	var fallback string
	for i := len(th.Turns) - 1; i >= max(0, th.ClearedTurnIdx["lead"]); i-- {
		t := th.Turns[i]
		task := "Task: " + checkpointExcerpt(t.Prompt, 1024)
		if fallback == "" && t.Prompt != "" {
			fallback = task
		}
		if t.Synthesis != "" {
			if t.Synthesis == th.Lifecycle.LatestHandoffBrief && !th.Lifecycle.HandoffCleared["lead"] {
				return task
			}
			return task + "\nLatest synthesis " + t.SynthesisSHA16 + "\n" + checkpointExcerpt(t.Synthesis, 64<<10)
		}
		for _, seat := range t.Seats {
			if seat.Role == "lead" && seat.Output != "" && (seat.Status == "done" || seat.Status == "") && seat.ClearEpoch >= th.ClearSeq["lead"] {
				return task + "\nLatest lead conclusion:\n" + checkpointExcerpt(seat.Output, 64<<10)
			}
		}
	}
	return fallback
}

func reviewerSwapBrief(th *studioThread, role, from, to string) string {
	last := th.Turns[len(th.Turns)-1]
	var b strings.Builder
	fmt.Fprintf(&b, "[Mid-Task Seat Swap Handoff Brief · role=%s | %s -> %s]\n", role, from, to)
	if last.Synthesis != "" {
		fmt.Fprintf(&b, "Latest Converged Synthesis (sha256_16=%s):\n%s\n", last.SynthesisSHA16, truncatePreviewWithMarker(last.Synthesis, maxLosslessPreviewBytes))
	} else {
		fmt.Fprintf(&b, "Latest Task Prompt: %s\n", truncatePreviewWithMarker(last.Prompt, maxLosslessPreviewBytes))
		for _, st := range last.Seats {
			if st.Output != "" {
				fmt.Fprintf(&b, "- %s (%s): %s\n", st.Role, st.Label, truncatePreviewWithMarker(st.Output, maxLosslessPreviewBytes))
			}
		}
	}
	return b.String()
}

const noSandboxCode = "unverified_cli_no_sandbox"

func noReadOnlyCLI(name string) bool {
	return name == "gemini" || name == "qwen" || name == "kimi"
}

func readOnlyCLIRefusal(name string) error {
	return fmt.Errorf("%s: %s CLI lacks a verified read-only no-shell flag; use an API or AGY/Grok Build/Codex/Claude for read-only convergence", noSandboxCode, name)
}

// Cross-examination is mandatory before verdict and voting. Record the
// refusal when collecting seat results, before any failed phase can advance.
func (s *studioState) auditCLIRefusals(runID, phase string, seats []threadSeatTurn) error {
	for _, seat := range seats {
		name := strings.TrimPrefix(seat.Route, "cli:")
		if seat.Status != "error" || !noReadOnlyCLI(name) || !strings.HasPrefix(seat.Error, noSandboxCode+":") {
			continue
		}
		if s.stateDir == "" {
			continue
		}
		// Never intentionally bootstrap a missing ledger on a live server.
		if _, err := os.Lstat(filepath.Join(s.stateDir, "audit.jsonl")); err != nil {
			return errors.New("CLI refusal audit unavailable")
		}
		store, err := observe.NewFileStore(s.stateDir)
		if err != nil {
			return err
		}
		task := observe.TaskRecord{TaskID: runID, StageID: phase, State: "denied", LeadSeat: "lead"}
		if _, err = store.Append(task, "studio.cli_refused", "tongtou", noSandboxCode+" "+seat.Role+" "+seat.Route); err != nil {
			return err
		}
	}
	return nil
}
