package main

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var blockersRe = regexp.MustCompile(`(?i)blockers?\s*[:=]\s*(\d+)`)

func crossExamPrompt(locale, task string, seats []threadSeatTurn, selfRole string) string {
	var b strings.Builder
	if locale == "zh-CN" {
		b.WriteString("进入【第二阶·全员多向交叉质询】。所有席位已完成独立盲写并完整附在下方（无需重复全仓扫描，直接聚焦对比挑刺；严禁客套附和，严禁求同存异）：\n")
		b.WriteString("1. **已确认共识**：1-2 条各方一致成立的核心结论；\n")
		b.WriteString("2. **多向质询与抓出的漏洞**：明确点名指出其他席位草案中遗漏的边界、冲突或错误假设；\n")
		b.WriteString("3. **分歧消解修正项**：给出可直接合入最终综合定盘稿的具体修改方案。\n\n")
		b.WriteString("【原始任务】\n")
	} else {
		b.WriteString("Enter [Phase 2 · All-to-All Multi-Directional Cross-Examination]. Inspect every peer seat's Round-1 proposal and challenge blind spots directly:\n")
		b.WriteString("1. **Confirmed Consensus**: 1-2 core points verified across seats;\n")
		b.WriteString("2. **Peer Challenges & Gaps Caught**: Specific flaws, conflicts, or missed edge cases in named peer drafts;\n")
		b.WriteString("3. **Conflict-Resolving Fixes**: Concrete adjustments to converge on zero blockers.\n\n")
		b.WriteString("[Original Task]\n")
	}
	b.WriteString(task + "\n\n")
	for _, s := range seats {
		if s.Output == "" {
			continue
		}
		tag := s.Role + " (" + s.Label + ")"
		if s.Role == selfRole {
			tag += " [Your Round-1 Proposal]"
		}
		b.WriteString("### " + tag + "\n")
		out := s.Output
		if len(out) > 2400 {
			out = out[:2400] + "\n…"
		}
		b.WriteString(out + "\n\n")
	}
	return b.String()
}

func verdictPrompt(locale, task string, seats []threadSeatTurn, critiques []threadSeatTurn) string {
	var b strings.Builder
	if locale == "zh-CN" {
		b.WriteString("进入【第三阶·主席无异议综合定盘】。各席一轮草案与二轮多向质询已在下方完整附上（无需重复调用工具扫全仓），请彻底消解所有分歧（严禁抛选择题或写“求同存异”），直接输出结构清晰、可直接落地执行的《多席一致定盘综合稿》：\n")
		b.WriteString("- **一、最终一致决议（Verdict）**\n- **二、已消解的分歧与采纳修正**\n- **三、可执行与验证清单（Checklist）**\n\n")
		b.WriteString("【原始任务】\n")
	} else {
		b.WriteString("Enter [Phase 3 · Zero-Conflict Converged Synthesis]. Merge all Round-1 proposals and Round-2 multi-directional critiques, resolve every conflict without punting choices back to the user, and produce the unified Consensus Verdict:\n")
		b.WriteString("- **1. Final Converged Decision**\n- **2. Resolved Conflicts & Adopted Fixes**\n- **3. Step-by-Step Execution & Verification Checklist**\n\n")
		b.WriteString("[Original Task]\n")
	}
	b.WriteString(task + "\n\n")
	for _, s := range seats {
		if s.Output == "" {
			continue
		}
		b.WriteString("### [Round 1] " + s.Role + " (" + s.Label + ")\n")
		out := s.Output
		if len(out) > 2000 {
			out = out[:2000] + "\n…"
		}
		b.WriteString(out + "\n\n")
	}
	for _, c := range critiques {
		if c.Output == "" {
			continue
		}
		b.WriteString("### [Round 2 Multi-Seat Critique] " + c.Role + " (" + c.Label + ")\n")
		out := c.Output
		if len(out) > 2000 {
			out = out[:2000] + "\n…"
		}
		b.WriteString(out + "\n\n")
	}
	return b.String()
}

func votePrompt(locale, sha16, synthesis string) string {
	if locale == "zh-CN" {
		return "进入【第四阶·口径 A 指纹表决签批】（无需调用任何工具，直接审阅下方定盘稿文本作答）。以下综合定盘稿已封算口径 A 指纹 `sha256_16: " + sha16 + "`。\n" +
			"请严格核查你此前指出的关键漏洞与分歧是否均已消解。必须按以下三行固定格式直接作答（若无致命阻塞填 `BLOCKERS: 0` 与 `VERDICT: ACCEPT`）：\n" +
			"VERDICT: ACCEPT 或 CONTEST\nBLOCKERS: 0\nNOTE: 一句话签批意见\n\n【待表决综合定盘稿 (sha256_16=" + sha16 + ")】\n" + synthesis
	}
	return "Enter [Phase 4 · Caliber-A sha256_16 Sign-Off Vote]. The synthesis below has Caliber-A digest `sha256_16: " + sha16 + "`.\n" +
		"Verify all prior blockers are resolved and reply in exact 3-line format:\n" +
		"VERDICT: ACCEPT or CONTEST\nBLOCKERS: 0\nNOTE: one-line sign-off reason\n\n[Synthesis Draft (sha256_16=" + sha16 + ")]\n" + synthesis
}

func parseVoteOutput(role, label, provider, sha16, raw string) seatVoteRecord {
	rec := seatVoteRecord{Role: role, Label: label, Provider: provider, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha16}
	upper := strings.ToUpper(raw)
	if strings.Contains(upper, "CONTEST") || strings.Contains(upper, "REJECT") {
		rec.Verdict = "CONTEST"
		rec.Blockers = 1
	}
	if m := blockersRe.FindStringSubmatch(raw); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			rec.Blockers = n
			if n > 0 {
				rec.Verdict = "CONTEST"
			}
		}
	}
	for _, ln := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(strings.ToUpper(trimmed), "NOTE:") {
			rec.Note = strings.TrimSpace(trimmed[5:])
			break
		}
	}
	if rec.Note == "" {
		rec.Note = truncateTitle(strings.TrimSpace(raw))
	}
	return rec
}

// runCrossExamAndVerdict executes Phase 2 (all-to-all cross-exam) + Phase 3 (Lead sha256_16 synthesis) + Phase 4 (all-seat ACCEPT/blockers=0 vote).
func (a *webApp) runCrossExamAndVerdict(
	ctx context.Context,
	sse *sseWriter,
	threadID, runID, locale, workDir string,
	draftSeats []threadSeatTurn,
	byRoute map[string]studioModel,
) {
	if len(draftSeats) < 2 || ctx.Err() != nil {
		return
	}
	task := a.findTurnPrompt(threadID, runID)

	// Phase 2: ALL active seats (Lead + Deputy A + Deputy B + optional Blade) cross-examine peers in parallel!
	sse.send("phase", map[string]any{"phase": "cross_exam", "step": 2})
	critiques := make([]threadSeatTurn, len(draftSeats))
	var wg sync.WaitGroup
	for i, seat := range draftSeats {
		i, seat := i, seat
		m := byRoute[seat.Route]
		wg.Add(1)
		go func() {
			defer wg.Done()
			started := time.Now()
			sse.send("seat_start", map[string]any{"role": seat.Role, "route": seat.Route, "model": seat.Model, "phase": "cross_exam"})
			var outBuf, reasonBuf strings.Builder
			err := a.execSeatStream(ctx, seatExecSpec{
				ThreadID:   threadID,
				Role:       seat.Role,
				Route:      seat.Route,
				Model:      seat.Model,
				Effort:     seat.Effort,
				System:     "You are participating in multi-directional cross-examination across all seats. Challenge peer blind spots concisely.",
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
				sse.send("delta", map[string]any{"role": seat.Role, "chunk": chunk, "reasoning": reasoning, "phase": "cross_exam"})
			})
			elapsed := time.Since(started).Milliseconds()
			status, errMsg := "done", ""
			if err != nil {
				if ctx.Err() != nil {
					status = "stopped"
				} else {
					status, errMsg = "error", redact.RedactCrashText(err.Error())
				}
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
			sse.send("seat_done", map[string]any{"role": seat.Role, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "cross_exam"})
		}()
	}
	wg.Wait()
	a.studio.setCritiques(threadID, runID, critiques)
	if ctx.Err() != nil {
		return
	}

	// Phase 3: Lead seat produces converged synthesis + Caliber-A sha256_16
	lead := draftSeats[0]
	sse.send("phase", map[string]any{"phase": "verdict", "step": 3})
	sse.send("seat_start", map[string]any{"role": "lead", "route": lead.Route, "model": lead.Model, "phase": "verdict"})
	started := time.Now()
	var synthBuf strings.Builder
	err := a.execSeatStream(ctx, seatExecSpec{
		ThreadID:   threadID,
		Role:       "lead",
		Route:      lead.Route,
		Model:      lead.Model,
		Effort:     lead.Effort,
		System:     "You are the Lead chair producing the zero-conflict Consensus Verdict.",
		Prompt:     verdictPrompt(locale, task, draftSeats, critiques),
		Permission: "read_only",
		WorkDir:    workDir,
		Locale:     locale,
	}, func(chunk string, reasoning bool) {
		if !reasoning && synthBuf.Len() < 2<<20 {
			synthBuf.WriteString(chunk)
		}
		sse.send("delta", map[string]any{"role": "lead", "chunk": chunk, "reasoning": reasoning, "phase": "verdict"})
	})
	elapsed := time.Since(started).Milliseconds()
	status, errMsg := "done", ""
	if err != nil {
		if ctx.Err() != nil {
			status = "stopped"
		} else {
			status, errMsg = "error", redact.RedactCrashText(err.Error())
		}
	}
	synthesis := synthBuf.String()
	sha16, evasions := sealCaliberASynthesis(runID, synthesis)
	sse.send("seat_done", map[string]any{"role": "lead", "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "verdict", "sha256_16": sha16, "evasions": evasions})
	if synthesis == "" || ctx.Err() != nil {
		return
	}
	a.studio.setSynthesis(threadID, runID, synthesis)
	if vEnv, ok := mintBusEnvelope(runID, "verdict", "lead", "*", "verdict", "sha256_16="+sha16+" "+synthesis); ok {
		a.studio.appendEnvelope(threadID, runID, vEnv)
		sse.send("envelope", vEnv)
	}

	votes := a.pollSignOffVotes(ctx, sse, threadID, runID, locale, workDir, sha16, synthesis, draftSeats, byRoute)
	if !allVotesZeroBlocker(votes, evasions) && ctx.Err() == nil {
		// Same-turn re-negotiation round to eliminate remaining blockers / semantic evasions
		sse.send("phase", map[string]any{"phase": "verdict", "step": 3, "renegotiate": true})
		sse.send("seat_start", map[string]any{"role": "lead", "route": lead.Route, "model": lead.Model, "phase": "verdict"})
		rStarted := time.Now()
		var revBuf strings.Builder
		rErr := a.execSeatStream(ctx, seatExecSpec{
			ThreadID: threadID, Role: "lead", Route: lead.Route, Model: lead.Model, Effort: lead.Effort,
			System: "Resolve every contested blocker without punting choices and produce a zero-conflict Verdict.",
			Prompt: renegotiatePrompt(locale, synthesis, votes, evasions), Permission: "read_only",
			WorkDir: workDir, Locale: locale,
		}, func(chunk string, reasoning bool) {
			if !reasoning && revBuf.Len() < 2<<20 {
				revBuf.WriteString(chunk)
			}
			sse.send("delta", map[string]any{"role": "lead", "chunk": chunk, "reasoning": reasoning, "phase": "verdict"})
		})
		if rErr == nil && revBuf.Len() > 0 {
			synthesis = revBuf.String()
			sha16, evasions = sealCaliberASynthesis(runID, synthesis)
			sse.send("seat_done", map[string]any{"role": "lead", "status": "done", "elapsed_ms": time.Since(rStarted).Milliseconds(), "phase": "verdict", "sha256_16": sha16, "evasions": evasions})
			a.studio.setSynthesis(threadID, runID, synthesis)
			if vEnv2, ok := mintBusEnvelope(runID, "verdict-rev2", "lead", "*", "verdict", "sha256_16="+sha16+" "+synthesis); ok {
				a.studio.appendEnvelope(threadID, runID, vEnv2)
				sse.send("envelope", vEnv2)
			}
			votes = a.pollSignOffVotes(ctx, sse, threadID, runID, locale, workDir, sha16, synthesis, draftSeats, byRoute)
		}
	}
	a.studio.setVotes(threadID, runID, votes)
	sse.send("votes", map[string]any{"sha256_16": sha16, "votes": votes, "evasions": evasions})
	if allVotesZeroBlocker(votes, evasions) {
		lc := a.studio.closeSliceGovernance(threadID, synthesis, sha16, false)
		sse.send("lifecycle", lc)
	}
}

func allVotesZeroBlocker(votes []seatVoteRecord, evasions []string) bool {
	if len(votes) == 0 || len(evasions) > 0 {
		return false
	}
	for _, v := range votes {
		if v.Verdict != "ACCEPT" || v.Blockers > 0 {
			return false
		}
	}
	return true
}

func renegotiatePrompt(locale, prevSynth string, votes []seatVoteRecord, evasions []string) string {
	var b strings.Builder
	if locale == "zh-CN" {
		b.WriteString("进入【同轮续商归零修正】。上一版综合稿未获全席 0 异议通过，请逐条彻底消解以下阻塞异议与禁止模糊词（严禁写“求同存异/各有利弊/交用户选择”），输出修正后的最终无异议综合定盘稿：\n\n【待消解阻塞项】\n")
	} else {
		b.WriteString("Enter [Same-Turn Zero-Blocker Re-Negotiation]. Resolve every contested blocker and banned evasion phrase below without punting choices, and output the revised Consensus Verdict:\n\n[Open Blockers]\n")
	}
	for _, v := range votes {
		if v.Verdict != "ACCEPT" || v.Blockers > 0 {
			b.WriteString("- " + v.Role + " (" + v.Verdict + "): " + v.Note + "\n")
		}
	}
	if len(evasions) > 0 {
		b.WriteString("- Semantic evasion lint caught: " + strings.Join(evasions, ", ") + "\n")
	}
	b.WriteString("\n【上一版综合稿】\n" + truncateUTF8(prevSynth, 5000))
	return b.String()
}

func (a *webApp) pollSignOffVotes(
	ctx context.Context,
	sse *sseWriter,
	threadID, runID, locale, workDir, sha16, synthesis string,
	draftSeats []threadSeatTurn,
	byRoute map[string]studioModel,
) []seatVoteRecord {
	lead := draftSeats[0]
	sse.send("phase", map[string]any{"phase": "vote", "step": 4, "sha256_16": sha16})
	votes := make([]seatVoteRecord, len(draftSeats))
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
			var vBuf strings.Builder
			vErr := a.execSeatStream(ctx, seatExecSpec{
				ThreadID: threadID, Role: rev.Role, Route: rev.Route, Model: rev.Model,
				Effort: "low", System: "Cast an explicit sign-off vote on the Caliber-A sealed synthesis.",
				Prompt: votePrompt(locale, sha16, truncateUTF8(synthesis, 6000)), Permission: "read_only",
				WorkDir: workDir, Locale: locale,
			}, func(chunk string, reasoning bool) {
				if !reasoning && vBuf.Len() < 8192 {
					vBuf.WriteString(chunk)
				}
			})
			if vErr != nil {
				votes[i] = seatVoteRecord{Role: rev.Role, Label: m.Label, Provider: m.Provider, Verdict: "CONTEST", Blockers: 1, SHA25616: sha16, Note: redact.RedactCrashText(vErr.Error())}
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
	return votes
}

// collectThreadMultiSeatDrafts supports converging BOTH simultaneous multi-seat turns
// AND separate per-pane async chats / point-to-point handoffs within the same thread.
func collectThreadMultiSeatDrafts(th *studioThread, runID string) (*threadTurn, []threadSeatTurn) {
	if th == nil || len(th.Turns) == 0 {
		return nil, nil
	}
	var target *threadTurn
	for i := len(th.Turns) - 1; i >= 0; i-- {
		if runID == "" || th.Turns[i].RunID == runID {
			target = &th.Turns[i]
			break
		}
	}
	if target == nil {
		target = &th.Turns[len(th.Turns)-1]
	}
	if len(target.Seats) >= 2 {
		return target, target.Seats
	}
	latestByRole := map[string]threadSeatTurn{}
	for _, turn := range th.Turns {
		for _, st := range turn.Seats {
			if st.Status == "done" && strings.TrimSpace(st.Output) != "" {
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
	return target, merged
}

func (a *webApp) findTurnPrompt(threadID, runID string) string {
	th := a.studio.getThread(threadID)
	if th == nil {
		return ""
	}
	for _, turn := range th.Turns {
		if turn.RunID == runID {
			return turn.Prompt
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
	target, draftSeats := collectThreadMultiSeatDrafts(th, in.RunID)
	if target == nil || len(draftSeats) < 2 {
		http.Error(w, "multi-seat turn required for cross-examination", 400)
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
	a.runCrossExamAndVerdict(r.Context(), sse, th.ID, target.RunID, locale, a.studio.resolveSafeWorktree(th.Worktree), draftSeats, byRoute)
	sse.send("done", map[string]any{"ok": true, "thread_id": th.ID, "run_id": target.RunID})
}
