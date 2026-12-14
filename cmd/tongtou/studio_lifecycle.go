package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"math"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	leadEffectiveWindowTokens = 200000
	leadAutoCompactThreshold  = 60 // 60% post-slice auto-compact threshold
	deputyBaselineMultLimit   = 3.0
	deputyAbsoluteTokenLimit  = 300000
)

type taskStepItem struct {
	Index     int    `json:"index"`
	Title     string `json:"title"`
	Objective string `json:"objective"`
	Status    string `json:"status"` // "pending" | "active" | "done"
	SHA25616  string `json:"sha256_16,omitempty"`
}

type threadLifecycle struct {
	LeadTokens         int            `json:"lead_tokens"`
	LeadWindow         int            `json:"lead_window"`
	LeadPct            int            `json:"lead_pct"`
	LeadCompactions    int            `json:"lead_compactions"`
	CompactedBrief     string         `json:"compacted_brief,omitempty"`
	CompactedSHA16     string         `json:"compacted_sha256_16,omitempty"`
	DeputyABase        int            `json:"deputy_a_base"`
	DeputyATokens      int            `json:"deputy_a_tokens"`
	DeputyAMult        float64        `json:"deputy_a_mult"`
	DeputyAClears      int            `json:"deputy_a_clears"`
	DeputyBBase        int            `json:"deputy_b_base"`
	DeputyBTokens      int            `json:"deputy_b_tokens"`
	DeputyBMult        float64        `json:"deputy_b_mult"`
	DeputyBClears      int            `json:"deputy_b_clears"`
	SlicesClosed       int            `json:"slices_closed"`
	LatestHandoffBrief string         `json:"latest_handoff_brief,omitempty"`
	LatestHandoffSHA16 string         `json:"latest_handoff_sha256_16,omitempty"`
	Steps              []taskStepItem `json:"steps,omitempty"`
	ActiveStep         int            `json:"active_step,omitempty"`
	LastEvent          string         `json:"last_event,omitempty"`
}

func newDefaultLifecycle() *threadLifecycle {
	return &threadLifecycle{
		LeadWindow:  leadEffectiveWindowTokens,
		DeputyAMult: 1.0,
		DeputyBMult: 1.0,
	}
}

func cloneLifecycle(lc *threadLifecycle) *threadLifecycle {
	if lc == nil {
		return nil
	}
	cp := *lc
	if len(lc.Steps) > 0 {
		cp.Steps = append([]taskStepItem(nil), lc.Steps...)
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
	if role == "lead" || (seatIdx == 0 && role != "deputy_a" && role != "deputy_b" && role != "blade") {
		return "workspace"
	}
	return "read_only"
}

func estimateTurnTokens(prompt, output, reasoning string, freshSession bool) int {
	chars := len(prompt) + len(output) + len(reasoning)
	toks := (chars + 3) / 4
	if freshSession {
		toks += 1800
	} else {
		toks += 250
	}
	return toks
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func clearRoleSessionsLocked(th *studioThread, rolePrefix string) []string {
	if th == nil || th.CLISessions == nil {
		return nil
	}
	var cleared []string
	prefix := rolePrefix + "|"
	for k, sid := range th.CLISessions {
		if strings.HasPrefix(k, prefix) {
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
	var pre strings.Builder
	if role == "lead" && lc.CompactedBrief != "" {
		pre.WriteString("[Compacted Lead Checkpoint sha256_16=" + lc.CompactedSHA16 + "]\n")
		pre.WriteString(lc.CompactedBrief + "\n\n")
	}
	if lc.LatestHandoffBrief != "" {
		pre.WriteString("[Previous Closed Step Sealed Handoff sha256_16=" + lc.LatestHandoffSHA16 + "]\n")
		pre.WriteString(lc.LatestHandoffBrief + "\n\n")
	}
	if pre.Len() == 0 {
		return prompt
	}
	return pre.String() + prompt
}

func (s *studioState) recordTurnLifecycle(threadID, prompt, pipeline string, results []threadSeatTurn) threadLifecycle {
	s.mu.Lock()
	defer s.mu.Unlock()
	var target *studioThread
	for _, th := range s.threads {
		if th.ID == threadID {
			target = th
			break
		}
	}
	if target == nil {
		return *newDefaultLifecycle()
	}
	if target.Lifecycle == nil {
		target.Lifecycle = newDefaultLifecycle()
	}
	lc := target.Lifecycle
	if lc.LeadWindow <= 0 {
		lc.LeadWindow = leadEffectiveWindowTokens
	}

	for _, sr := range results {
		if sr.Status != "done" {
			continue
		}
		switch sr.Role {
		case "lead":
			if sr.Tokens > 0 {
				lc.LeadTokens = max(lc.LeadTokens, sr.Tokens)
			} else {
				lc.LeadTokens += estimateTurnTokens(prompt, sr.Output, sr.Reasoning, lc.LeadTokens == 0)
			}
			lc.LeadPct = min(100, (lc.LeadTokens*100)/lc.LeadWindow)
		case "deputy_a":
			toks := sr.Tokens
			if toks <= 0 {
				toks = estimateTurnTokens(prompt, sr.Output, sr.Reasoning, lc.DeputyATokens == 0)
			}
			if lc.DeputyABase <= 0 {
				lc.DeputyABase = max(1800, toks)
			}
			if sr.Tokens > 0 {
				lc.DeputyATokens = max(lc.DeputyATokens, toks)
			} else {
				lc.DeputyATokens += toks
			}
			lc.DeputyAMult = round1(float64(lc.DeputyATokens) / float64(lc.DeputyABase))
		case "deputy_b":
			toks := sr.Tokens
			if toks <= 0 {
				toks = estimateTurnTokens(prompt, sr.Output, sr.Reasoning, lc.DeputyBTokens == 0)
			}
			if lc.DeputyBBase <= 0 {
				lc.DeputyBBase = max(1800, toks)
			}
			if sr.Tokens > 0 {
				lc.DeputyBTokens = max(lc.DeputyBTokens, toks)
			} else {
				lc.DeputyBTokens += toks
			}
			lc.DeputyBMult = round1(float64(lc.DeputyBTokens) / float64(lc.DeputyBBase))
		}
	}

	// Never clear mid-flight when a converge pipeline is about to run critique & vote.
	// On idle single-turn completion, protect deputies if they exceed 3x baseline or 300k tokens.
	if pipeline != "converge" {
		var notes []string
		if lc.DeputyBMult >= deputyBaselineMultLimit {
			clearRoleSessionsLocked(target, "deputy_b")
			lc.DeputyBTokens = 0
			lc.DeputyBMult = 1.0
			lc.DeputyBClears++
			notes = append(notes, "deputy_b >=3x reset (/new)")
		}
		if lc.DeputyATokens >= deputyAbsoluteTokenLimit || lc.DeputyAMult >= deputyBaselineMultLimit {
			clearRoleSessionsLocked(target, "deputy_a")
			lc.DeputyATokens = 0
			lc.DeputyAMult = 1.0
			lc.DeputyAClears++
			notes = append(notes, "deputy_a watermark reset (/new)")
		}
		if len(notes) > 0 {
			lc.LastEvent = strings.Join(notes, "; ")
		}
	}
	s.saveThreadsLocked()
	return *cloneLifecycle(lc)
}

func backgroundCompactAGY(sessionIDs []string) {
	if len(sessionIDs) == 0 {
		return
	}
	bin, err := exec.LookPath("agy")
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		for _, sid := range sessionIDs {
			if cliSessionIDRe.MatchString(sid) {
				_ = exec.CommandContext(ctx, bin, "conversations", "compact", "--yes", sid).Run()
			}
		}
	}()
}

// closeSliceGovernance executes post-slice context hygiene once a step reaches verdict/seal (idle):
// 1. Seals a self-contained Caliber-A sha256_16 handoff brief for the next step.
// 2. Resets Deputy A, Deputy B, and 4th Blade sessions (/new equivalent) to prevent token snowballing.
// 3. Marks the current decomposed step done and advances ActiveStep.
// 4. Compacts Lead context automatically if LeadPct >= 60% (or when forceCompactLead is requested).
func (s *studioState) closeSliceGovernance(threadID, synthesis, sha16 string, forceCompactLead bool) threadLifecycle {
	s.mu.Lock()
	defer s.mu.Unlock()
	var target *studioThread
	for _, th := range s.threads {
		if th.ID == threadID {
			target = th
			break
		}
	}
	if target == nil {
		return *newDefaultLifecycle()
	}
	if target.Lifecycle == nil {
		target.Lifecycle = newDefaultLifecycle()
	}
	lc := target.Lifecycle
	if lc.LeadWindow <= 0 {
		lc.LeadWindow = leadEffectiveWindowTokens
	}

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
	briefSource = redact.RedactCrashText(truncateUTF8(briefSource, 2200))
	if briefSource != "" {
		if sha16 == "" {
			sha16, _ = sealCaliberASynthesis("slice-"+rand.Text()[:8], briefSource)
		}
		lc.LatestHandoffBrief = briefSource
		lc.LatestHandoffSHA16 = sha16
	}

	// Mandatory post-slice /new clear for deputies & 4th blade
	clearRoleSessionsLocked(target, "deputy_a")
	clearRoleSessionsLocked(target, "deputy_b")
	clearRoleSessionsLocked(target, "blade")
	lc.DeputyATokens = 0
	lc.DeputyBTokens = 0
	lc.DeputyAMult = 1.0
	lc.DeputyBMult = 1.0
	lc.DeputyAClears++
	lc.DeputyBClears++
	lc.SlicesClosed++

	// Advance decomposed multi-step tracker if active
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

	eventMsg := fmt.Sprintf("slice #%d closed (sha256_16=%s): deputies reset (/new)", lc.SlicesClosed, sha16)
	if lc.LeadPct >= leadAutoCompactThreshold || forceCompactLead {
		var digest strings.Builder
		digest.WriteString(fmt.Sprintf("Slices completed: %d. Latest sealed synthesis (sha256_16=%s):\n%s", lc.SlicesClosed, lc.LatestHandoffSHA16, truncateUTF8(lc.LatestHandoffBrief, 1600)))
		compText := digest.String()
		cSha, _ := sealCaliberASynthesis("compact-"+rand.Text()[:8], compText)
		lc.CompactedBrief = compText
		lc.CompactedSHA16 = cSha
		oldLeadSIDs := clearRoleSessionsLocked(target, "lead")
		backgroundCompactAGY(oldLeadSIDs)
		lc.LeadCompactions++
		lc.LeadTokens = max(1200, (len(compText)+3)/4)
		lc.LeadPct = min(100, (lc.LeadTokens*100)/lc.LeadWindow)
		eventMsg += fmt.Sprintf("; lead compacted (>=60%% -> %d%%)", lc.LeadPct)
	}
	lc.LastEvent = eventMsg
	s.saveThreadsLocked()
	return *cloneLifecycle(lc)
}

var numberedStepRe = regexp.MustCompile(`^(?:Step\s*\d+|第\s*\d+\s*[步刀]|\d+[\.\)、])\s*[:：\-]?\s*(.+)$`)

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
		ThreadID     string `json:"thread_id"`
		ForceCompact bool   `json:"force_compact,omitempty"`
	}
	if !readJSON(w, r, &in) || in.ThreadID == "" {
		http.Error(w, "thread_id required", 400)
		return
	}
	lc := a.studio.closeSliceGovernance(in.ThreadID, "", "", in.ForceCompact)
	jsonReply(w, map[string]any{"ok": true, "thread_id": in.ThreadID, "lifecycle": lc})
}

func (a *webApp) serveDecompose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID string `json:"thread_id,omitempty"`
		Prompt   string `json:"prompt"`
		Route    string `json:"route"`
		Model    string `json:"model,omitempty"`
		Effort   string `json:"effort,omitempty"`
		Worktree string `json:"worktree,omitempty"`
		Locale   string `json:"locale,omitempty"`
	}
	if !readJSON(w, r, &in) || strings.TrimSpace(in.Prompt) == "" {
		http.Error(w, "prompt required", 400)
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
		_ = a.execSeatStream(ctx, seatExecSpec{
			Role: "lead", Route: route, Model: in.Model, Effort: "low",
			System: sys, Prompt: ask, Permission: "read_only",
			WorkDir: a.studio.resolveSafeWorktree(in.Worktree), Locale: in.Locale,
		}, func(chunk string, reasoning bool) {
			if !reasoning && rawBuf.Len() < 8192 {
				rawBuf.WriteString(chunk)
			}
		})
		cancel()
	}
	steps := parseDecomposedSteps(rawBuf.String(), cleanPrompt)
	th, lc := a.studio.initThreadSteps(in.ThreadID, cleanPrompt, steps)
	jsonReply(w, map[string]any{"ok": true, "thread_id": th.ID, "thread_title": th.Title, "steps": steps, "lifecycle": lc})
}

func (s *studioState) initThreadSteps(threadID, prompt string, steps []taskStepItem) (*studioThread, threadLifecycle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for _, th := range s.threads {
		if th.ID == threadID {
			if th.Lifecycle == nil {
				th.Lifecycle = newDefaultLifecycle()
			}
			th.Lifecycle.Steps = steps
			th.Lifecycle.ActiveStep = 1
			th.Lifecycle.LastEvent = fmt.Sprintf("decomposed into %d sequential steps", len(steps))
			th.UpdatedAt = now
			s.saveThreadsLocked()
			cp := *th
			cp.CLISessions = maps.Clone(th.CLISessions)
			return &cp, *cloneLifecycle(th.Lifecycle)
		}
	}
	id := threadID
	if id == "" {
		id = "th-" + rand.Text()[:12]
	}
	lc := newDefaultLifecycle()
	lc.Steps = steps
	lc.ActiveStep = 1
	lc.LastEvent = fmt.Sprintf("decomposed into %d sequential steps", len(steps))
	th := &studioThread{
		ID:          id,
		Title:       truncateTitle(prompt),
		Mode:        "trio",
		UpdatedAt:   now,
		CLISessions: make(map[string]string),
		Lifecycle:   lc,
		Turns:       []threadTurn{},
	}
	s.threads = append([]*studioThread{th}, s.threads...)
	if len(s.threads) > 50 {
		s.threads = s.threads[:50]
	}
	s.saveThreadsLocked()
	cp := *th
	cp.CLISessions = maps.Clone(th.CLISessions)
	return &cp, *cloneLifecycle(lc)
}
