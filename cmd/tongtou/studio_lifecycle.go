package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	leadEffectiveWindowTokens = 1000000
	leadAutoCompactThreshold  = 60 // post-slice Lead compaction watermark
	claudeCacheTTLSec         = 300
	claudeCacheWarnSec        = 200
)

type taskStepItem struct {
	Index     int    `json:"index"`
	Title     string `json:"title"`
	Objective string `json:"objective"`
	Status    string `json:"status"` // "pending" | "active" | "done"
	SHA25616  string `json:"sha256_16,omitempty"`
}

// The *_clear_due_3x fields preserve external advisory state for compatibility.
// The public build has no built-in private cache reset threshold policy.
type threadLifecycle struct {
	LeadTokens           int               `json:"lead_tokens"`
	LeadWindow           int               `json:"lead_window"`
	LeadPct              int               `json:"lead_pct"`
	LeadUsageSource      string            `json:"lead_usage_source"`
	LeadCompactions      int               `json:"lead_compactions"`
	CompactedBrief       string            `json:"compacted_brief,omitempty"`
	CompactedSHA16       string            `json:"compacted_sha256_16,omitempty"`
	DeputyABase          int               `json:"deputy_a_base"`
	DeputyATokens        int               `json:"deputy_a_tokens"`
	DeputyACachedBase    int               `json:"deputy_a_cached_base,omitempty"`
	DeputyACached        int               `json:"deputy_a_cached,omitempty"`
	DeputyAMult          float64           `json:"deputy_a_mult"`
	DeputyAUsageSource   string            `json:"deputy_a_usage_source"`
	DeputyAClears        int               `json:"deputy_a_clears"`
	DeputyAClearDue3x    bool              `json:"deputy_a_clear_due_3x"`
	DeputyBBase          int               `json:"deputy_b_base"`
	DeputyBTokens        int               `json:"deputy_b_tokens"`
	DeputyBCachedBase    int               `json:"deputy_b_cached_base,omitempty"`
	DeputyBCached        int               `json:"deputy_b_cached,omitempty"`
	DeputyBMult          float64           `json:"deputy_b_mult"`
	DeputyBUsageSource   string            `json:"deputy_b_usage_source"`
	DeputyBClears        int               `json:"deputy_b_clears"`
	DeputyBClearDue3x    bool              `json:"deputy_b_clear_due_3x"`
	BladeBase            int               `json:"blade_base,omitempty"`
	BladeTokens          int               `json:"blade_tokens,omitempty"`
	BladeCachedBase      int               `json:"blade_cached_base,omitempty"`
	BladeCached          int               `json:"blade_cached,omitempty"`
	BladeMult            float64           `json:"blade_mult,omitempty"`
	BladeUsageSource     string            `json:"blade_usage_source"`
	BladeClears          int               `json:"blade_clears,omitempty"`
	BladeClearDue3x      bool              `json:"blade_clear_due_3x"`
	UsageSources         map[string]string `json:"usage_sources,omitempty"`
	ClaudeLastActive     map[string]int64  `json:"claude_last_active,omitempty"`
	ClaudeLastActiveUnix int64             `json:"claude_last_active_unix,omitempty"`
	ClaudeCacheTTLSec    int               `json:"claude_cache_ttl_sec"`
	ClaudeCacheWarnSec   int               `json:"claude_cache_warn_sec"`
	SlicesClosed         int               `json:"slices_closed"`
	CloseClearSeq        map[string]uint64 `json:"close_clear_seq,omitempty"`
	LastClosedRunID      string            `json:"last_closed_run_id,omitempty"`
	LastResetRoles       []string          `json:"last_reset_roles,omitempty"`
	LastResetTurnIdx     int               `json:"last_reset_turn_idx,omitempty"`
	LatestHandoffBrief   string            `json:"latest_handoff_brief,omitempty"`
	LatestHandoffSHA16   string            `json:"latest_handoff_sha256_16,omitempty"`
	HandoffTurnIdx       int               `json:"handoff_turn_idx,omitempty"`
	HandoffCleared       map[string]bool   `json:"handoff_cleared,omitempty"`
	Steps                []taskStepItem    `json:"steps,omitempty"`
	ActiveStep           int               `json:"active_step,omitempty"`
	LastEvent            string            `json:"last_event,omitempty"`
}

func newDefaultLifecycle() *threadLifecycle {
	lc := &threadLifecycle{
		LeadWindow:         leadEffectiveWindowTokens,
		DeputyAMult:        1.0,
		DeputyBMult:        1.0,
		BladeMult:          1.0,
		ClaudeCacheTTLSec:  claudeCacheTTLSec,
		ClaudeCacheWarnSec: claudeCacheWarnSec,
	}
	syncLifecycleUsageSources(lc)
	return lc
}

func ensureLifecycleDefaults(lc *threadLifecycle) {
	if lc == nil {
		return
	}
	if lc.LeadWindow <= 0 {
		lc.LeadWindow = leadEffectiveWindowTokens
	}
	if lc.ClaudeCacheTTLSec <= 0 {
		lc.ClaudeCacheTTLSec = claudeCacheTTLSec
	}
	if lc.ClaudeCacheWarnSec <= 0 {
		lc.ClaudeCacheWarnSec = claudeCacheWarnSec
	}
	if lc.DeputyAMult <= 0 {
		lc.DeputyAMult = 1.0
	}
	if lc.DeputyBMult <= 0 {
		lc.DeputyBMult = 1.0
	}
	if lc.BladeMult <= 0 {
		lc.BladeMult = 1.0
	}
	syncLifecycleUsageSources(lc)
}

func cloneLifecycle(lc *threadLifecycle) *threadLifecycle {
	if lc == nil {
		return nil
	}
	cp := *lc
	ensureLifecycleDefaults(&cp)
	if lc.Steps != nil {
		cp.Steps = make([]taskStepItem, len(lc.Steps))
		copy(cp.Steps, lc.Steps)
	}
	cp.CloseClearSeq = maps.Clone(lc.CloseClearSeq)
	cp.HandoffCleared = maps.Clone(lc.HandoffCleared)
	cp.ClaudeLastActive = maps.Clone(lc.ClaudeLastActive)
	cp.UsageSources = maps.Clone(cp.UsageSources)
	if lc.LastResetRoles != nil {
		cp.LastResetRoles = make([]string, len(lc.LastResetRoles))
		copy(cp.LastResetRoles, lc.LastResetRoles)
	}
	return &cp
}

// seatEffectivePermission enforces single-writer safety matching terminal 3-pane discipline:
// when running multiple seats concurrently in "workspace" mode, only Lead (or seat 0) receives
// write access while concurrent reviewers inspect files and diffs in read_only mode.
// Single-seat targeted dispatch (@deputy_b or point-to-point handoff) grants full workspace write.
func seatEffectivePermission(reqPerm string, totalSeats, seatIdx int, role string) string {
	if reqPerm != "workspace" {
		return "read_only"
	}
	if totalSeats <= 1 {
		return "workspace"
	}
	if seatIdx == 0 && (role == "lead" || !validSeatRoleSet[role]) {
		return "workspace"
	}
	return "read_only"
}

func clearRoleSessionsLocked(th *studioThread, rolePrefix string) []string {
	if th == nil || th.CLISessions == nil {
		return nil
	}
	var cleared []string
	prefix := rolePrefix + "|"
	for k, sid := range th.CLISessions {
		if strings.HasPrefix(k, prefix) || strings.HasPrefix(k, rolePrefix+"#peer|") {
			if sid != "" {
				cleared = append(cleared, sid)
			}
			delete(th.CLISessions, k)
		}
	}
	return cleared
}

func prependLifecycleContext(th *studioThread, role, prompt string) string {
	if th == nil || th.Lifecycle == nil {
		return prompt
	}
	lc := th.Lifecycle
	clearCut := 0
	if th.ClearedTurnIdx != nil {
		clearCut = th.ClearedTurnIdx[role]
	}
	var pre strings.Builder
	if role == "lead" && lc.CompactedBrief != "" && clearCut < len(th.Turns) {
		pre.WriteString("[Compacted Lead Checkpoint sha256_16=" + lc.CompactedSHA16 + "]\n")
		pre.WriteString(lc.CompactedBrief + "\n\n")
	}
	if lc.LatestHandoffBrief != "" && !lc.HandoffCleared[role] && clearCut <= lc.HandoffTurnIdx {
		pre.WriteString("[Previous Closed Step Sealed Handoff sha256_16=" + lc.LatestHandoffSHA16 + "]\n")
		pre.WriteString(lc.LatestHandoffBrief + "\n\n")
	}
	if pre.Len() == 0 {
		return prompt
	}
	return pre.String() + prompt
}

func (s *studioState) recordTurnLifecycle(threadID, prompt, pipeline string, results []threadSeatTurn) threadLifecycle {
	lc, _ := s.tryRecordTurnLifecycle(threadID, prompt, pipeline, results)
	return lc
}

func (s *studioState) tryRecordTurnLifecycle(threadID, prompt, pipeline string, results []threadSeatTurn) (threadLifecycle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, th := range s.threads {
		if th.ID == threadID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return *newDefaultLifecycle(), errTargetNotFound
	}
	orig := s.threads[idx]
	thCopy := *orig
	thCopy.Lifecycle = cloneLifecycle(orig.Lifecycle)
	if thCopy.Lifecycle == nil {
		thCopy.Lifecycle = newDefaultLifecycle()
	}
	lc := thCopy.Lifecycle
	ensureLifecycleDefaults(lc)
	nowUnix := time.Now().Unix()

	for _, sr := range results {
		if sr.Status != "done" {
			continue
		}
		if isClaudeSeat(sr.Route, sr.Model) {
			if lc.ClaudeLastActive == nil {
				lc.ClaudeLastActive = make(map[string]int64)
			}
			lc.ClaudeLastActive[sr.Role] = nowUnix
			lc.ClaudeLastActiveUnix = maxClaudeActiveUnix(lc.ClaudeLastActive)
		}
		effPrompt := sr.Prompt
		if effPrompt == "" {
			effPrompt = prompt
		}
		switch sr.Role {
		case "lead":
			lc.LeadWindow = leadContextWindowTokens(sr.Route, sr.Model)
			explicitSrc := strings.ToLower(strings.TrimSpace(sr.UsageSource))
			switch {
			case explicitSrc == usageSourceUnknown && sr.Tokens <= 0:
				lc.LeadUsageSource = usageSourceUnknown
			case sr.Tokens > 0:
				lc.LeadTokens = sr.Tokens
				if explicitSrc == usageSourceEstimated {
					lc.LeadUsageSource = usageSourceEstimated
				} else {
					lc.LeadUsageSource = usageSourceMeasured
				}
			case strings.TrimSpace(effPrompt) != "" || strings.TrimSpace(sr.Output) != "" || strings.TrimSpace(sr.Reasoning) != "":
				lc.LeadTokens += estimateTurnTokens(effPrompt, sr.Output, sr.Reasoning, lc.LeadTokens == 0)
				lc.LeadUsageSource = usageSourceEstimated
			}
			lc.LeadPct = min(100, (lc.LeadTokens*100)/lc.LeadWindow)
		case "deputy_a":
			updateSeatNeutralUsage(sr, effPrompt, &lc.DeputyABase, &lc.DeputyATokens, &lc.DeputyACachedBase, &lc.DeputyACached, &lc.DeputyAMult, &lc.DeputyAUsageSource)
		case "deputy_b":
			updateSeatNeutralUsage(sr, effPrompt, &lc.DeputyBBase, &lc.DeputyBTokens, &lc.DeputyBCachedBase, &lc.DeputyBCached, &lc.DeputyBMult, &lc.DeputyBUsageSource)
		case "blade":
			updateSeatNeutralUsage(sr, effPrompt, &lc.BladeBase, &lc.BladeTokens, &lc.BladeCachedBase, &lc.BladeCached, &lc.BladeMult, &lc.BladeUsageSource)
		}
	}
	syncLifecycleUsageSources(lc)
	next := append([]*studioThread(nil), s.threads...)
	next[idx] = &thCopy
	if err := s.saveThreadsCandidateLockedWithTarget(next, orig.ID, ""); err != nil {
		return *newDefaultLifecycle(), err
	}
	return *cloneLifecycle(lc), nil
}

func backgroundCompactAGY(dir string, sessionIDs []string) {
	if len(sessionIDs) == 0 {
		return
	}
	bin, err := adapter.ResolveCLI("agy")
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		for _, sid := range sessionIDs {
			if cliSessionIDRe.MatchString(sid) {
				e := b02Effect{Dir: dir, Session: sid, Entry: "compact", Target: "agy", Payload: []string{bin.Path, "conversations", "compact", "--yes", sid}}
				_ = b02Dispatch(e, func() (b02Result, error) {
					cmd := bin.CommandContext(ctx, "conversations", "compact", "--yes", sid)
					cmd.Env = adapter.MergeCLIEnv(filteredCLIEnv("agy"))
					return b02Result{}, runOwned(ctx, cmd, bin.Name)
				})
			}
		}
	}()
}

// closeSliceGovernance executes post-slice context hygiene once a step reaches verdict/seal (idle):
// 1. Seals a self-contained Caliber-A sha256_16 handoff brief for the next step.
// 2. Resets Deputy A, Deputy B, and 4th Blade seat contexts (scrollback kept) to prevent token snowballing.
// 3. Marks the current decomposed step done and advances ActiveStep.
// 4. Compacts Lead context automatically if LeadPct >= 60% (or when forceCompactLead is requested).
func (s *studioState) closeSliceGovernance(threadID, synthesis, sha16 string, forceCompactLead bool) threadLifecycle {
	lc, _ := s.tryCloseSliceGovernance(threadID, synthesis, sha16, forceCompactLead)
	return lc
}

func (s *studioState) tryCloseSliceGovernance(threadID, synthesis, sha16 string, forceCompactLead bool) (threadLifecycle, error) {
	lc, _, _, err := s.tryCloseSliceGovernanceGuarded(threadID, synthesis, sha16, forceCompactLead, nil)
	return lc, err
}

func (s *studioState) tryCloseSliceGovernanceGuarded(threadID, synthesis, sha16 string, forceCompactLead bool, expectedSlicesClosed *int) (threadLifecycle, []string, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.threadsUnavailable {
		return *newDefaultLifecycle(), nil, 0, errLedgerBlocked
	}
	if s.isThreadAnySeatBusy(threadID) {
		return *newDefaultLifecycle(), nil, 0, errThreadBusy
	}
	for i, orig := range s.threads {
		if orig.ID == threadID {
			curClosed := 0
			if orig.Lifecycle != nil {
				curClosed = orig.Lifecycle.SlicesClosed
			}
			if expectedSlicesClosed != nil && *expectedSlicesClosed != curClosed {
				return *newDefaultLifecycle(), nil, 0, errStaleCloseStep
			}
			thCopy := *orig
			thCopy.CLISessions = maps.Clone(orig.CLISessions)
			thCopy.ClearedTurnIdx = maps.Clone(orig.ClearedTurnIdx)
			thCopy.ResetMarkers = cloneResetMarkers(orig.ResetMarkers)
			thCopy.ClearSeq = maps.Clone(orig.ClearSeq)
			s.syncThreadClearSeqLocked(&thCopy)
			thCopy.Lifecycle = cloneLifecycle(orig.Lifecycle)
			resetRoles := []string{"deputy_a", "deputy_b", "blade"}
			oldLeadSIDs, lc, closeErr := applyCloseSliceOnThread(&thCopy, synthesis, sha16, forceCompactLead, resetRoles, "")
			if closeErr != nil {
				return *newDefaultLifecycle(), nil, 0, closeErr
			}
			if err := s.markLedgerClosed(&thCopy); err != nil {
				return *newDefaultLifecycle(), nil, 0, err
			}
			next := promoteThreadToFront(s.threads, i, &thCopy)
			if err := s.saveThreadsCandidateLockedWithTarget(next, orig.ID, ""); err != nil {
				return *newDefaultLifecycle(), nil, 0, err
			}
			s.publishClearSeqLocked(&thCopy)
			actualLC, actualIdx := s.committedCloseResultLocked(orig.ID, len(thCopy.Turns), lc)
			backgroundCompactAGY(s.stateDir, oldLeadSIDs)
			return actualLC, resetRoles, actualIdx, nil
		}
	}
	return *newDefaultLifecycle(), nil, 0, errTargetNotFound
}

func applyCloseSliceOnThread(target *studioThread, synthesis, sha16 string, forceCompactLead bool, resetRoles []string, runID string) ([]string, threadLifecycle, error) {
	if err := ledgerCloseError(target); err != nil {
		return nil, *newDefaultLifecycle(), err
	}
	if target.Lifecycle == nil {
		target.Lifecycle = newDefaultLifecycle()
	}
	lc := target.Lifecycle
	ensureLifecycleDefaults(lc)

	briefSource := strings.TrimSpace(synthesis)
	if briefSource == "" && len(target.Turns) > 0 {
		last := target.Turns[len(target.Turns)-1]
		if last.Synthesis != "" {
			briefSource = last.Synthesis
			if sha16 == "" {
				sha16 = last.SynthesisSHA16
			}
		} else if len(last.Seats) > 0 {
			briefSource = last.Seats[0].Output
		}
	}
	redactedBrief := strings.TrimSpace(redact.RedactCrashText(briefSource))
	handoffSHA := sha16
	if len(redactedBrief) > maxHandoffBriefBytes {
		markerSHA := handoffSHA
		if markerSHA == "" {
			markerSHA = wholeFileSHA16(redactedBrief)
		}
		redactedBrief = capHandoffBrief(redactedBrief, markerSHA, maxHandoffBriefBytes)
	}
	if redactedBrief != "" && handoffSHA == "" {
		got, _, serr := sealCaliberASynthesis("slice-"+rand.Text()[:8], redactedBrief)
		if serr != nil || got == "" {
			return nil, *cloneLifecycle(lc), evidenceGapErr("caliber seal failed")
		}
		handoffSHA = got
	}
	handoffBrief, handoffDigest := lc.LatestHandoffBrief, lc.LatestHandoffSHA16
	if redactedBrief != "" {
		handoffBrief = capHandoffBrief(redactedBrief, handoffSHA, maxHandoffBriefBytes)
		handoffDigest = handoffSHA
	}
	needCompact := (lc.LeadPct >= leadAutoCompactThreshold && meshIncludesLead(target, runID)) || forceCompactLead
	var compText, cSha string
	if needCompact {
		var digest strings.Builder
		digest.WriteString(fmt.Sprintf("Slices completed: %d. Latest sealed synthesis (sha256_16=%s):\n%s",
			lc.SlicesClosed+1, handoffDigest, capHandoffBrief(handoffBrief, handoffDigest, maxHandoffBriefBytes)))
		compText = digest.String()
		var serr error
		cSha, _, serr = sealCaliberASynthesis("compact-"+rand.Text()[:8], compText)
		if serr != nil || cSha == "" {
			return nil, *cloneLifecycle(lc), evidenceGapErr("caliber seal failed")
		}
	}
	if redactedBrief != "" {
		if sha16 == "" {
			sha16 = handoffSHA
		}
		lc.LatestHandoffBrief = handoffBrief
		lc.LatestHandoffSHA16 = handoffDigest
		lc.HandoffTurnIdx = len(target.Turns)
		lc.HandoffCleared = nil
	}

	// Reset only the targeted non-lead roles (participating seats on auto-converge, or all deputies when idle)
	resetClosedRolesLocked(target, lc, resetRoles)
	for _, r := range resetRoles {
		setLifecycleSeatUsageSource(lc, r, usageSourceUnknown)
	}
	lc.LastResetRoles = append([]string(nil), resetRoles...)
	lc.LastResetTurnIdx = len(target.Turns)
	if runID != "" {
		lc.LastClosedRunID = runID
		lc.CloseClearSeq = maps.Clone(target.ClearSeq)
	}
	lc.SlicesClosed++

	if len(lc.Steps) > 0 {
		advanced := false
		for i := range lc.Steps {
			if lc.Steps[i].Status == "active" || (!advanced && lc.Steps[i].Status == "pending" && lc.ActiveStep == lc.Steps[i].Index) {
				lc.Steps[i].Status = "done"
				lc.Steps[i].SHA25616 = sha16
				advanced = true
				if i+1 < len(lc.Steps) {
					lc.Steps[i+1].Status = "active"
					lc.ActiveStep = lc.Steps[i+1].Index
				} else {
					lc.ActiveStep = 0
				}
				break
			}
		}
	}

	var oldLeadSIDs []string
	eventMsg := fmt.Sprintf("slice #%d closed (sha256_16=%s): deputy single-seat soft-clear applied (scrollback kept)", lc.SlicesClosed, sha16)
	if needCompact {
		lc.CompactedBrief = compText
		lc.CompactedSHA16 = cSha
		oldLeadSIDs = clearRoleSessionsLocked(target, "lead")
		if lc.ClaudeLastActive != nil {
			delete(lc.ClaudeLastActive, "lead")
		}
		lc.LeadCompactions++
		lc.LeadTokens = max(1200, (len(compText)+3)/4)
		lc.LeadUsageSource = usageSourceEstimated
		lc.LeadPct = min(100, (lc.LeadTokens*100)/lc.LeadWindow)
		eventMsg += fmt.Sprintf("; lead compacted on slice close (ctx -> %d%%)", lc.LeadPct)
	}
	syncLifecycleUsageSources(lc)
	lc.ClaudeLastActiveUnix = maxClaudeActiveUnix(lc.ClaudeLastActive)
	lc.LastEvent = eventMsg
	return oldLeadSIDs, *cloneLifecycle(lc), nil
}
