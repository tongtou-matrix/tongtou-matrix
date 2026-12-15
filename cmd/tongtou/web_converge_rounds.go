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
		b.WriteString(fmt.Sprintf("进入【同轮续商归零修正 · 第 %d/%d 轮】。上一版综合稿未获全席 0 异议通过，请逐条彻底消解以下阻塞异议与禁止模糊词（严禁写“求同存异/各有利弊/交用户选择”），输出修正后的最终无异议综合定盘稿：\n\n", round, maxRounds))
		if len(priorRounds) > 0 {
			b.WriteString("【此前轮次阻塞回溯（严禁回退）】\n")
			for _, pr := range priorRounds {
				b.WriteString("- " + pr + "\n")
			}
			b.WriteString("\n")
		}
		b.WriteString("【本轮待消解阻塞项】\n")
	} else {
		b.WriteString(fmt.Sprintf("Enter [Same-Turn Zero-Blocker Re-Negotiation · Round %d/%d]. Resolve every contested blocker and banned evasion phrase below without punting choices, and output the revised Consensus Verdict:\n\n", round, maxRounds))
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
			System:     "Resolve every contested blocker without punting choices and produce a zero-conflict Verdict.",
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
		rCtxErr := rCtx.Err()
		cancelR()
		a.studio.clearSeatCancel(execID, "lead")

		if rErr != nil || strings.TrimSpace(revBuf.String()) == "" || ctx.Err() != nil {
			rStatus, rMsg := "error", ""
			if rCtxErr != nil || ctx.Err() != nil {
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
