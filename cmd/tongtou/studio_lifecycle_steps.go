package main

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var (
	numberedStepRe    = regexp.MustCompile(`^(?:Step\s*\d+|第\s*\d+\s*[步刀]|\d+[\.\)、])\s*[:：\-]?\s*(.+)$`)
	errStaleCloseStep = errors.New("step already closed or lifecycle version changed")
)

func (s *studioState) isThreadAnySeatBusy(threadID string) bool {
	if threadID == "" {
		return false
	}
	prefix := threadID + "|"
	s.runMu.RLock()
	defer s.runMu.RUnlock()
	if s.activeThreadRuns[threadID] > 0 {
		return true
	}
	for k, owner := range s.busySeats {
		if owner != "" && strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func cloneStudioThread(th *studioThread) *studioThread {
	if th == nil {
		return nil
	}
	cp := *th
	cp.Ledger = th.Ledger.Clone()
	cp.CLISessions = maps.Clone(th.CLISessions)
	cp.ClearedTurnIdx = maps.Clone(th.ClearedTurnIdx)
	cp.ResetMarkers = cloneResetMarkers(th.ResetMarkers)
	cp.ClearSeq = maps.Clone(th.ClearSeq)
	cp.Lifecycle = cloneLifecycle(th.Lifecycle)
	if th.Turns != nil {
		cp.Turns = make([]threadTurn, len(th.Turns))
		for i, t := range th.Turns {
			if t.Seats != nil {
				t.Seats = append([]threadSeatTurn{}, t.Seats...)
			}
			if t.ConvergeSeats != nil {
				t.ConvergeSeats = append([]threadSeatTurn{}, t.ConvergeSeats...)
			}
			if t.Critiques != nil {
				t.Critiques = append([]threadSeatTurn{}, t.Critiques...)
			}
			if t.Votes != nil {
				t.Votes = append([]seatVoteRecord{}, t.Votes...)
			}
			if t.Envelopes != nil {
				t.Envelopes = append([]protocol.Envelope{}, t.Envelopes...)
			}
			if t.Files != nil {
				t.Files = append([]string{}, t.Files...)
			}
			cp.Turns[i] = t
		}
	}
	return &cp
}

func cloneResetMarkers(src map[string][]int) map[string][]int {
	if src == nil {
		return nil
	}
	out := make(map[string][]int, len(src))
	for k, v := range src {
		if v != nil {
			cp := make([]int, len(v))
			copy(cp, v)
			out[k] = cp
		}
	}
	return out
}

func appendResetMarker(th *studioThread, role string, turnIdx int) {
	if th == nil || role == "" || turnIdx <= 0 {
		return
	}
	if th.ResetMarkers == nil {
		th.ResetMarkers = make(map[string][]int)
	}
	arr := th.ResetMarkers[role]
	if len(arr) == 0 && th.ClearedTurnIdx != nil {
		if legacyCut := th.ClearedTurnIdx[role]; legacyCut > 0 && legacyCut < turnIdx {
			arr = []int{legacyCut}
		}
	}
	if len(arr) > 0 && arr[len(arr)-1] == turnIdx {
		th.ResetMarkers[role] = arr
		return
	}
	th.ResetMarkers[role] = append(arr, turnIdx)
}

func shiftResetMarkersOnEvict(src map[string][]int, evictedIdx int) map[string][]int {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string][]int, len(src))
	for role, arr := range src {
		var kept []int
		for _, m := range arr {
			if m > evictedIdx {
				m--
			}
			if m > 0 && (len(kept) == 0 || kept[len(kept)-1] != m) {
				kept = append(kept, m)
			}
		}
		if len(kept) > 0 {
			out[role] = kept
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func promoteThreadToFront(threads []*studioThread, idx int, updated *studioThread) []*studioThread {
	next := make([]*studioThread, len(threads))
	next[0] = updated
	copy(next[1:idx+1], threads[0:idx])
	copy(next[idx+1:], threads[idx+1:])
	return next
}

func evictOldestOtherThread(candidate []*studioThread, keepThreadID string) ([]*studioThread, bool) {
	for j := len(candidate) - 1; j >= 0; j-- {
		if (keepThreadID == "" || candidate[j].ID != keepThreadID) && ledgerCloseError(candidate[j]) == nil {
			out := make([]*studioThread, 0, len(candidate)-1)
			out = append(out, candidate[:j]...)
			out = append(out, candidate[j+1:]...)
			return out, true
		}
	}
	return candidate, false
}

func evictOldestOtherTurn(th *studioThread, keepRunID string) (*studioThread, bool) {
	for k := 0; k < len(th.Turns); k++ {
		if keepRunID == "" || th.Turns[k].RunID != keepRunID {
			thCopy := *th
			thCopy.Turns = make([]threadTurn, 0, len(th.Turns)-1)
			thCopy.Turns = append(thCopy.Turns, th.Turns[:k]...)
			thCopy.Turns = append(thCopy.Turns, th.Turns[k+1:]...)
			thCopy.ClearedTurnIdx = maps.Clone(th.ClearedTurnIdx)
			for rName, cut := range thCopy.ClearedTurnIdx {
				if cut > k {
					thCopy.ClearedTurnIdx[rName] = cut - 1
				}
			}
			thCopy.ResetMarkers = shiftResetMarkersOnEvict(th.ResetMarkers, k)
			thCopy.Lifecycle = cloneLifecycle(th.Lifecycle)
			if thCopy.Lifecycle != nil {
				if thCopy.Lifecycle.HandoffTurnIdx > k {
					thCopy.Lifecycle.HandoffTurnIdx--
				}
				if thCopy.Lifecycle.LastResetTurnIdx > k {
					thCopy.Lifecycle.LastResetTurnIdx--
				}
			}
			return &thCopy, true
		}
	}
	return nil, false
}

func verifyTargetRetainedInThreads(threads []*studioThread, keepThreadID, keepRunID string) bool {
	if keepThreadID == "" {
		return true
	}
	for _, th := range threads {
		if th.ID != keepThreadID {
			continue
		}
		if keepRunID == "" {
			return true
		}
		for _, t := range th.Turns {
			if t.RunID == keepRunID {
				return true
			}
		}
		return false
	}
	return false
}

func (s *studioState) findThreadLocked(id string) *studioThread {
	for _, th := range s.threads {
		if th.ID == id {
			return th
		}
	}
	return nil
}

func (s *studioState) committedClearResultLocked(id, role string, fallbackIdx int, fallbackLC threadLifecycle) (threadLifecycle, int) {
	committed := s.findThreadLocked(id)
	if committed == nil {
		return fallbackLC, fallbackIdx
	}
	actualLC := fallbackLC
	if committed.Lifecycle != nil {
		actualLC = *cloneLifecycle(committed.Lifecycle)
	}
	actualIdx := len(committed.Turns)
	if arr := committed.ResetMarkers[role]; len(arr) > 0 {
		actualIdx = arr[len(arr)-1]
	}
	return actualLC, actualIdx
}

func (s *studioState) committedCloseResultLocked(id string, fallbackIdx int, fallbackLC threadLifecycle) (threadLifecycle, int) {
	committed := s.findThreadLocked(id)
	if committed == nil {
		return fallbackLC, fallbackIdx
	}
	actualLC := fallbackLC
	actualIdx := len(committed.Turns)
	if committed.Lifecycle != nil {
		actualLC = *cloneLifecycle(committed.Lifecycle)
		if actualLC.LastResetTurnIdx > 0 || actualIdx == 0 {
			actualIdx = actualLC.LastResetTurnIdx
		}
	}
	return actualLC, actualIdx
}

func maxClaudeActiveUnix(m map[string]int64) int64 {
	var mx int64
	for _, ts := range m {
		if ts > mx {
			mx = ts
		}
	}
	return mx
}

func participatingDeputyRoles(seats []threadSeatTurn) []string {
	seen := make(map[string]bool, 3)
	var out []string
	for _, st := range seats {
		switch st.Role {
		case "deputy_a", "deputy_b", "blade":
			if !seen[st.Role] {
				seen[st.Role] = true
				out = append(out, st.Role)
			}
		}
	}
	return out
}

// Only a slice close advances epochs here. Manual /clear sets its own
// epoch before calling resetRoleOnCloseLocked.
func resetClosedRolesLocked(target *studioThread, lc *threadLifecycle, roles []string) {
	if target.ClearSeq == nil {
		target.ClearSeq = make(map[string]uint64)
	}
	for _, role := range roles {
		target.ClearSeq[role]++
		resetRoleOnCloseLocked(target, lc, role)
	}
}

// Publish only after a successful save so a failed close leaves both views untouched.
func (s *studioState) publishClearSeqLocked(th *studioThread) {
	if s.threadClearSeq == nil {
		s.threadClearSeq = make(map[string]map[string]uint64)
	}
	s.threadClearSeq[th.ID] = maps.Clone(th.ClearSeq)
}

func resetRoleOnCloseLocked(target *studioThread, lc *threadLifecycle, role string) {
	clearRoleSessionsLocked(target, role)
	if len(target.Turns) > 0 {
		appendResetMarker(target, role, len(target.Turns))
		if target.ClearedTurnIdx == nil {
			target.ClearedTurnIdx = make(map[string]int)
		}
		target.ClearedTurnIdx[role] = len(target.Turns)
	}
	if lc.ClaudeLastActive != nil {
		delete(lc.ClaudeLastActive, role)
	}
	switch role {
	case "deputy_a":
		lc.DeputyABase = 0
		lc.DeputyATokens = 0
		lc.DeputyACachedBase = 0
		lc.DeputyACached = 0
		lc.DeputyAMult = 1.0
		lc.DeputyAClearDue3x = false
		lc.DeputyAClears++
	case "deputy_b":
		lc.DeputyBBase = 0
		lc.DeputyBTokens = 0
		lc.DeputyBCachedBase = 0
		lc.DeputyBCached = 0
		lc.DeputyBMult = 1.0
		lc.DeputyBClearDue3x = false
		lc.DeputyBClears++
	case "blade":
		lc.BladeBase = 0
		lc.BladeTokens = 0
		lc.BladeCachedBase = 0
		lc.BladeCached = 0
		lc.BladeMult = 1.0
		lc.BladeClearDue3x = false
		lc.BladeClears++
	}
}

func parseDecomposedSteps(raw, fallbackPrompt string) []taskStepItem {
	var items []taskStepItem
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*• "))
		if m := numberedStepRe.FindStringSubmatch(t); len(m) == 2 {
			body := strings.TrimSpace(m[1])
			if body == "" {
				continue
			}
			title := body
			obj := body
			if parts := strings.SplitN(body, "—", 2); len(parts) == 2 {
				title, obj = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			} else if parts := strings.SplitN(body, "：", 2); len(parts) == 2 {
				title, obj = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			} else if parts := strings.SplitN(body, ":", 2); len(parts) == 2 && len(parts[0]) < 48 {
				title, obj = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			}
			items = append(items, taskStepItem{
				Index:     len(items) + 1,
				Title:     truncateUTF8(strings.Trim(title, "*` "), 56),
				Objective: truncateUTF8(obj, 260),
				Status:    "pending",
			})
			if len(items) >= 6 {
				break
			}
		}
	}
	if len(items) < 2 {
		base := truncateUTF8(strings.TrimSpace(fallbackPrompt), 120)
		items = []taskStepItem{
			{Index: 1, Title: "架构边界与接口契约摸底", Objective: "摸清涉及模块、数据结构与安全边界：" + base, Status: "pending"},
			{Index: 2, Title: "核心功能实现与跨厂互审", Objective: "落盘核心代码逻辑并由双审席核查边界漏洞：" + base, Status: "pending"},
			{Index: 3, Title: "回归验真与防篡改封存收口", Objective: "执行单测回归、全席 ACCEPT 表决并封存证据包：" + base, Status: "pending"},
		}
	}
	items[0].Status = "active"
	return items
}

func (a *webApp) serveCloseStep(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID             string `json:"thread_id"`
		ForceCompact         bool   `json:"force_compact,omitempty"`
		ExpectedSlicesClosed *int   `json:"expected_slices_closed,omitempty"`
	}
	if !readJSON(w, r, &in) || in.ThreadID == "" {
		http.Error(w, "thread_id required", http.StatusBadRequest)
		return
	}
	if in.ExpectedSlicesClosed == nil || *in.ExpectedSlicesClosed < 0 {
		http.Error(w, "expected_slices_closed is required", http.StatusBadRequest)
		return
	}
	lc, resetRoles, resetTurnIdx, err := a.studio.tryCloseSliceGovernanceGuarded(in.ThreadID, "", "", in.ForceCompact, in.ExpectedSlicesClosed)
	if err != nil {
		if errors.Is(err, errTargetNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if errors.Is(err, errThreadBusy) || errors.Is(err, errStaleCloseStep) || errors.Is(err, errLedgerBlocked) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, "failed to persist slice closure: "+redact.RedactCrashText(err.Error()), http.StatusInternalServerError)
		return
	}
	jsonReply(w, map[string]any{
		"ok":             true,
		"thread_id":      in.ThreadID,
		"lifecycle":      lc,
		"reset_roles":    resetRoles,
		"reset_turn_idx": resetTurnIdx,
	})
}

func (a *webApp) serveDecompose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PureCollab bool   `json:"pure_collab,omitempty"`
		ThreadID   string `json:"thread_id,omitempty"`
		Prompt     string `json:"prompt"`
		Route      string `json:"route"`
		Model      string `json:"model,omitempty"`
		Effort     string `json:"effort,omitempty"`
		Worktree   string `json:"worktree,omitempty"`
		Locale     string `json:"locale,omitempty"`
	}
	if !readJSON(w, r, &in) || strings.TrimSpace(in.Prompt) == "" {
		http.Error(w, "prompt required", 400)
		return
	}
	workDir, wCode, wErr := a.studio.resolveRequestWorktree(in.Worktree, in.ThreadID, false)
	if wErr != nil {
		http.Error(w, wErr.Error(), wCode)
		return
	}
	cleanPrompt := redact.RedactCrashText(strings.TrimSpace(in.Prompt))
	route := in.Route
	if route == "" {
		route = "sim:offline"
	}
	var rawBuf strings.Builder
	if route != "sim:offline" {
		sys := "Decompose the user's large engineering goal into 3 to 5 high-cohesion, independently verifiable sequential steps."
		ask := "请将以下大任务拆解为 3 到 5 个按序推进、高内聚低耦合、每步可独立验收收口的子步骤。严格每行输出一条，格式为 `1. 步骤短标题：本步具体交付物与验收标准`（不要输出多余寒暄）：\n\n" + cleanPrompt
		if in.Locale == "en" {
			ask = "Break the following large task into 3 to 5 sequential, independently verifiable steps. Output strictly one numbered line per step as `1. Short Title: Concrete deliverable & verification criteria`:\n\n" + cleanPrompt
		}
		ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
		ctx = b02Request(ctx, "decompose", in.ThreadID, r.Header.Get("Idempotency-Key"), in)
		dispatchErr := a.execSeatStream(ctx, seatExecSpec{
			Role: "lead", Route: route, Model: in.Model, Effort: "low", PureCollab: in.PureCollab,
			System: sys, Prompt: ask, Permission: "read_only",
			WorkDir: workDir, Locale: in.Locale,
		}, func(chunk string, reasoning bool) {
			if !reasoning && rawBuf.Len() < 8192 {
				rawBuf.WriteString(chunk)
			}
		})
		cancel()
		if errors.Is(dispatchErr, context.Canceled) || r.Context().Err() != nil {
			worktreeError(w, 409, "decompose_cancelled")
			return
		}
		if dispatchErr != nil {
			worktreeError(w, http.StatusBadGateway, "decompose_dispatch_failed")
			return
		}
	}
	steps := parseDecomposedSteps(rawBuf.String(), cleanPrompt)
	th, lc, saveErr := a.studio.tryInitThreadSteps(in.ThreadID, workDir, cleanPrompt, steps)
	if saveErr != nil {
		http.Error(w, "failed to persist decomposed steps: "+redact.RedactCrashText(saveErr.Error()), http.StatusInternalServerError)
		return
	}
	reply := map[string]any{"ok": true, "thread_id": th.ID, "thread_title": th.Title, "steps": steps, "lifecycle": lc}
	if mode := collabMode(route, in.PureCollab, false); mode != "" {
		reply["pure_collab_mode"] = mode
	}
	jsonReply(w, reply)
}
