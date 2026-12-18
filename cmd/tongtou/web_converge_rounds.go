package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const maxRenegotiateRounds = 3

type convergeRoundState struct {
	synthesis string
	sha16     string
	evasions  []string
	votes     []seatVoteRecord
	votesOK   bool
}

func summarizeRoundBlockers(round int, votes []seatVoteRecord, evasions []string) string {
	var parts []string
	for _, v := range votes {
		if v.Verdict != "ACCEPT" || v.Blockers > 0 {
			note := strings.TrimSpace(v.Note)
			if note == "" {
				note = "contested"
			}
			parts = append(parts, fmt.Sprintf("%s(%s, blockers=%d): %s", v.Role, v.Verdict, v.Blockers, truncateUTF8(note, 240)))
		}
	}
	if len(evasions) > 0 {
		parts = append(parts, "evasions="+strings.Join(evasions, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("[Round %d] %s", round, strings.Join(parts, " | "))
}

func renegotiatePromptWithHistory(locale string, round, maxRounds int, prevSynth string, votes []seatVoteRecord, evasions []string, priorRounds []string) string {
	var b strings.Builder
	if locale == "zh-CN" {
		b.WriteString(fmt.Sprintf("进入【同轮续商归零修正 · 第 %d/%d 轮】。上一版综合稿未获全席 0 异议通过，请逐条集中从根因修平以下阻塞异议与禁止模糊词（严禁写“求同存异/各有利弊/交用户选择”），输出修正后的最终无异议综合定盘稿：\n%s\n\n", round, maxRounds, singlePassReviewRuleZH))
		if len(priorRounds) > 0 {
			b.WriteString("【此前轮次阻塞回溯（严禁回退）】\n")
			for _, pr := range priorRounds {
				b.WriteString("- " + pr + "\n")
			}
			b.WriteString("\n")
		}
		b.WriteString("【本轮待消解阻塞项】\n")
	} else {
		b.WriteString(fmt.Sprintf("Enter [Same-Turn Zero-Blocker Re-Negotiation · Round %d/%d]. Fix every contested blocker from root cause in one consolidated pass and clear banned evasion phrases without punting choices, then output the revised Consensus Verdict:\n%s\n\n", round, maxRounds, singlePassReviewRuleEN))
		if len(priorRounds) > 0 {
			b.WriteString("[Prior Round Blockers (Do Not Regress)]\n")
			for _, pr := range priorRounds {
				b.WriteString("- " + pr + "\n")
			}
			b.WriteString("\n")
		}
		b.WriteString("[Current Open Blockers]\n")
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

// runBoundedRenegotiation iterates up to maxRenegotiateRounds carrying forward prior round blockers
// until all seats unanimously sign ACCEPT (BLOCKERS: 0) on matching Caliber-A sha256_16 with zero evasions.
func (a *webApp) runBoundedRenegotiation(
	ctx context.Context,
	sse *sseWriter,
	threadID, runID, instID, locale, workDir string,
	draftSeats []threadSeatTurn,
	byRoute map[string]studioModel,
	st convergeRoundState,
) (convergeRoundState, bool, error) {
	lead := draftSeats[0]
	var priorRounds []string

	for round := 1; round <= maxRenegotiateRounds; round++ {
		if (st.votesOK && allVotesMatchDigest(st.votes, draftSeats, st.sha16, st.evasions)) || ctx.Err() != nil {
			break
		}
		execID := fmt.Sprintf("%s:verdict-r%d:lead", instID, round)
		rCtx, cancelR := context.WithCancel(ctx)
		a.studio.registerSeatCancel(execID, "lead", cancelR)
		sse.send("phase", map[string]any{
			"phase":       "verdict",
			"step":        3,
			"renegotiate": true,
			"round":       round,
			"max_rounds":  maxRenegotiateRounds,
		})
		sse.send("seat_start", map[string]any{
			"role":    "lead",
			"route":   lead.Route,
			"model":   lead.Model,
			"phase":   "verdict",
			"round":   round,
			"exec_id": execID,
		})
		rStarted := time.Now()
		var revBuf strings.Builder
		rErr := a.execSeatStream(rCtx, seatExecSpec{
			ThreadID:   threadID,
			Role:       "lead",
			Route:      lead.Route,
			Model:      lead.Model,
			Effort:     lead.Effort,
			System:     "Resolve every contested blocker from root cause in one consolidated pass without punting choices and produce a zero-conflict Verdict.\n" + singlePassReviewRule(locale),
			Prompt:     renegotiatePromptWithHistory(locale, round, maxRenegotiateRounds, st.synthesis, st.votes, st.evasions, priorRounds),
			Permission: "read_only",
			WorkDir:    workDir,
			Locale:     locale,
		}, func(chunk string, reasoning bool) {
			if !reasoning && revBuf.Len() < 2<<20 {
				revBuf.WriteString(chunk)
			}
			sse.send("delta", map[string]any{"role": "lead", "chunk": chunk, "reasoning": reasoning, "phase": "verdict", "exec_id": execID})
		})
		rStopped := !a.studio.clearSeatCancel(execID, "lead") || rCtx.Err() != nil || ctx.Err() != nil
		cancelR()

		if rStopped || rErr != nil || strings.TrimSpace(revBuf.String()) == "" {
			rStatus, rMsg := "error", ""
			if rStopped {
				rStatus = "stopped"
			} else if rErr != nil {
				rMsg = redact.RedactCrashText(rErr.Error())
			}
			sse.send("seat_done", map[string]any{
				"role":       "lead",
				"status":     rStatus,
				"elapsed_ms": time.Since(rStarted).Milliseconds(),
				"error":      rMsg,
				"phase":      "verdict",
				"round":      round,
				"exec_id":    execID,
			})
			return st, true, nil
		}

		if summary := summarizeRoundBlockers(round, st.votes, st.evasions); summary != "" {
			priorRounds = append(priorRounds, summary)
		}
		st.synthesis = a.studio.scrubText(revBuf.String())
		st.sha16, st.evasions = sealCaliberASynthesis(runID, st.synthesis)
		sse.send("seat_done", map[string]any{
			"role":       "lead",
			"status":     "done",
			"elapsed_ms": time.Since(rStarted).Milliseconds(),
			"phase":      "verdict",
			"round":      round,
			"sha256_16":  st.sha16,
			"evasions":   st.evasions,
			"exec_id":    execID,
		})
		if serr := a.studio.setSynthesis(threadID, runID, st.synthesis); serr != nil {
			sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(serr.Error())})
			return st, true, serr
		}
		if vEnv, ok := mintBusEnvelope(runID, fmt.Sprintf("verdict-rev%d", round+1), "lead", "*", "verdict", "sha256_16="+st.sha16+" "+st.synthesis); ok {
			a.studio.appendEnvelope(threadID, runID, vEnv)
			sse.send("envelope", vEnv)
		}
		st.votes, st.votesOK = a.pollSignOffVotes(ctx, sse, threadID, runID, locale, workDir, st.sha16, st.synthesis, draftSeats, byRoute)
	}
	return st, false, nil
}

func verdictPrompt(locale, task string, seats []threadSeatTurn, critiques []threadSeatTurn) string {
	var b strings.Builder
	if locale == "zh-CN" {
		b.WriteString("进入【第三阶·主席无异议综合定盘】。各席一轮草案与二轮多向质询已在下方完整附上（无需重复调用工具扫全仓），请集中从根因彻底消解所有分歧（严禁抛选择题或写“求同存异”），直接输出结构清晰、可直接落地执行的《多席一致定盘综合稿》：\n" + singlePassReviewRuleZH + "\n")
		b.WriteString("- **一、最终一致决议（Verdict）**\n- **二、已消解的分歧与采纳修正**\n- **三、可执行与验证清单（Checklist）**\n\n")
		b.WriteString("【原始任务】\n")
	} else {
		b.WriteString("Enter [Phase 3 · Zero-Conflict Converged Synthesis]. Merge all Round-1 proposals and Round-2 multi-directional critiques, fix root causes in one consolidated pass without punting choices back to the user, and produce the unified Consensus Verdict:\n" + singlePassReviewRuleEN + "\n")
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
			out = truncateUTF8(out, 2000) + "\n…"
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
			out = truncateUTF8(out, 2000) + "\n…"
		}
		b.WriteString(out + "\n\n")
	}
	return b.String()
}

func convergenceVerdictLabelForSeats(locale string, leadAdopted bool, draftSeats []threadSeatTurn, votes []seatVoteRecord) string {
	expected := make(map[string]bool)
	for _, st := range draftSeats {
		if st.Role != "" && st.Role != "lead" {
			expected[st.Role] = true
		}
	}
	if len(expected) == 0 || !leadAdopted {
		return formatConvergenceVerdictLabel(locale, false, false, false)
	}
	accepted := make(map[string]bool)
	for _, v := range votes {
		if expected[v.Role] && strings.EqualFold(strings.TrimSpace(v.Verdict), "ACCEPT") && v.Blockers == 0 {
			accepted[v.Role] = true
		}
	}
	if len(accepted) != len(expected) {
		return formatConvergenceVerdictLabel(locale, false, false, false)
	}
	n := len(expected)
	if n == 2 && expected["deputy_a"] && expected["deputy_b"] {
		return formatConvergenceVerdictLabel(locale, true, true, true)
	}
	if locale == "zh-CN" {
		return fmt.Sprintf("主写采纳 + %d 席复核", n)
	}
	return fmt.Sprintf("Lead Adopted + %d-Seat Review", n)
}

func convergenceVerdictLabelFromVotes(locale string, leadAdopted bool, votes []seatVoteRecord) string {
	var deputyAOK, deputyBOK bool
	for _, v := range votes {
		if strings.EqualFold(strings.TrimSpace(v.Verdict), "ACCEPT") && v.Blockers == 0 {
			if v.Role == "deputy_a" {
				deputyAOK = true
			} else if v.Role == "deputy_b" {
				deputyBOK = true
			}
		}
	}
	return formatConvergenceVerdictLabel(locale, leadAdopted, deputyAOK, deputyBOK)
}
