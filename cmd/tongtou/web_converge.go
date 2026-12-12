package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func crossExamPrompt(locale, task string, seats []threadSeatTurn, selfRole string) string {
	var b strings.Builder
	if locale == "zh-CN" {
		b.WriteString("进入【第二阶·多向交叉挑刺】。你刚完成了独立盲写，现在请阅读其他席位的一轮草案，直击分歧与盲区（严禁客套附和）：\n")
		b.WriteString("1. **已确认共识**：1-2 条各方一致成立的核心结论；\n")
		b.WriteString("2. **抓出的漏洞/分歧**：明确指出主写席或其他审席遗漏的边界、风险或错误假设；\n")
		b.WriteString("3. **必改修正建议**：给出可直接合入最终定盘稿的具体修改项。\n\n")
		b.WriteString("【原始任务】\n")
	} else {
		b.WriteString("Enter [Phase 2 · Cross-Examination]. Review the other seats' independent Round-1 drafts and challenge blind spots directly:\n")
		b.WriteString("1. **Confirmed Consensus**: 1-2 core points that hold up across seats;\n")
		b.WriteString("2. **Conflicts & Gaps Caught**: Specific flaws, missed edge cases, or risky assumptions in peer drafts;\n")
		b.WriteString("3. **Must-Fix Deltas**: Concrete adjustments for the final converged plan.\n\n")
		b.WriteString("[Original Task]\n")
	}
	b.WriteString(task + "\n\n")
	for _, s := range seats {
		if s.Output == "" {
			continue
		}
		tag := s.Role + " (" + s.Label + ")"
		if s.Role == selfRole {
			tag += " [Your Round-1 Draft]"
		}
		b.WriteString("### " + tag + "\n")
		out := s.Output
		if len(out) > 2600 {
			out = out[:2600] + "\n…"
		}
		b.WriteString(out + "\n\n")
	}
	return b.String()
}

func verdictPrompt(locale, task string, seats []threadSeatTurn, critiques []threadSeatTurn) string {
	var b strings.Builder
	if locale == "zh-CN" {
		b.WriteString("进入【第三阶·主席归零定盘】。请综合第一阶全部独立盲写与第二阶交叉挑刺意见，消解所有分歧，输出一份结构清晰、可直接落地执行的《多席一致定盘决议》：\n")
		b.WriteString("- **一、最终一致决议（Verdict）**\n- **二、已消解的关键分歧与采纳修正**\n- **三、按序执行与验证清单（Checklist）**\n\n")
		b.WriteString("【原始任务】\n")
	} else {
		b.WriteString("Enter [Phase 3 · Final Convergence Verdict]. Merge Round-1 independent drafts and Round-2 cross-examinations, resolve every conflict, and produce a decisive Consensus Verdict:\n")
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
		if len(out) > 2200 {
			out = out[:2200] + "\n…"
		}
		b.WriteString(out + "\n\n")
	}
	for _, c := range critiques {
		if c.Output == "" {
			continue
		}
		b.WriteString("### [Round 2 Cross-Exam] " + c.Role + " (" + c.Label + ")\n")
		out := c.Output
		if len(out) > 2200 {
			out = out[:2200] + "\n…"
		}
		b.WriteString(out + "\n\n")
	}
	return b.String()
}

// runCrossExamAndVerdict executes Phase 2 (parallel reviewer cross-exam) + Phase 3 (Lead final verdict).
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
	// Phase 2: reviewers cross-examine in parallel
	sse.send("phase", map[string]any{"phase": "cross_exam", "step": 2})
	reviewers := draftSeats[1:]
	critiques := make([]threadSeatTurn, len(reviewers))
	var wg sync.WaitGroup
	for i, rev := range reviewers {
		i, rev := i, rev
		m := byRoute[rev.Route]
		wg.Add(1)
		go func() {
			defer wg.Done()
			started := time.Now()
			sse.send("seat_start", map[string]any{"role": rev.Role, "route": rev.Route, "model": rev.Model, "phase": "cross_exam"})
			var outBuf, reasonBuf strings.Builder
			err := a.execSeatStream(ctx, seatExecSpec{
				Role:       rev.Role,
				Route:      rev.Route,
				Model:      rev.Model,
				System:     "You are an independent cross-examiner. Challenge peer blind spots concisely and constructively.",
				Prompt:     crossExamPrompt(locale, a.findTurnPrompt(threadID, runID), draftSeats, rev.Role),
				Permission: "read_only",
				WorkDir:    workDir,
				Locale:     locale,
			}, func(chunk string, reasoning bool) {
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
				sse.send("delta", map[string]any{"role": rev.Role, "chunk": chunk, "reasoning": reasoning, "phase": "cross_exam"})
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
				Role: rev.Role, Route: rev.Route, Label: m.Label, Model: rev.Model,
				Provider: m.Provider, Status: status, Reasoning: reasonBuf.String(),
				Output: outBuf.String(), Error: errMsg, ElapsedMS: elapsed,
			}
			sse.send("seat_done", map[string]any{"role": rev.Role, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "cross_exam"})
		}()
	}
	wg.Wait()
	a.studio.setCritiques(threadID, runID, critiques)
	if ctx.Err() != nil {
		return
	}

	// Phase 3: Lead seat streams final converged verdict
	lead := draftSeats[0]
	sse.send("phase", map[string]any{"phase": "verdict", "step": 3})
	sse.send("seat_start", map[string]any{"role": "lead", "route": lead.Route, "model": lead.Model, "phase": "verdict"})
	started := time.Now()
	var synthBuf strings.Builder
	err := a.execSeatStream(ctx, seatExecSpec{
		Role:       "lead",
		Route:      lead.Route,
		Model:      lead.Model,
		System:     "You are the Lead chair producing the final zero-conflict Consensus Verdict.",
		Prompt:     verdictPrompt(locale, a.findTurnPrompt(threadID, runID), draftSeats, critiques),
		Permission: "read_only",
		WorkDir:    workDir,
		Locale:     locale,
	}, func(chunk string, reasoning bool) {
		if !reasoning {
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
	sse.send("seat_done", map[string]any{"role": "lead", "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "verdict"})
	if synthBuf.Len() > 0 {
		a.studio.setSynthesis(threadID, runID, synthBuf.String())
	}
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
	var target *threadTurn
	for i := len(th.Turns) - 1; i >= 0; i-- {
		if in.RunID == "" || th.Turns[i].RunID == in.RunID {
			target = &th.Turns[i]
			break
		}
	}
	if target == nil || len(target.Seats) < 2 {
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
	a.runCrossExamAndVerdict(r.Context(), sse, th.ID, target.RunID, locale, a.studio.getWorkspace(), target.Seats, byRoute)
	sse.send("done", map[string]any{"ok": true, "thread_id": th.ID, "run_id": target.RunID})
}
