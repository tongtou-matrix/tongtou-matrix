package main

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const maxRenegotiateRounds = 3

func validateLosslessReviewItem(label, text string, maxBytes int) error {
	if !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return evidenceGapErr(label + " is empty, missing, or invalid UTF-8")
	}
	if maxBytes > 0 && len(text) > maxBytes {
		return evidenceGapErr(fmt.Sprintf("%s (%d bytes) exceeds %d byte lossless review limit", label, len(text), maxBytes))
	}
	return nil
}

func truncatePreviewWithMarker(text string, capBytes int) string {
	if capBytes <= 0 || len(text) <= capBytes {
		return text
	}
	cut := truncateUTF8(text, capBytes)
	return fmt.Sprintf("%s\n[TRUNCATED bytes=%d/%d full_sha256_16=%s]", cut, len(cut), len(text), digestHex([]byte(text))[:16])
}

type convergeRoundState struct {
	synthesis string
	sha16     string
	evasions  []string
	votes     []seatVoteRecord
	votesOK   bool
	issues    *IssueMatrix
	critiques []threadSeatTurn
}

func validateConvergenceTurnPayloads(task string, seats, critiques []threadSeatTurn, synthesis string, votes []seatVoteRecord) error {
	if !utf8.ValidString(task) || len(task) > maxLosslessReviewItemBytes {
		return evidenceGapErr("convergence task prompt invalid UTF-8 or exceeds 128 KiB lossless review limit")
	}
	if len(seats) < 2 {
		return evidenceGapErr("quorum requires at least 2 active seat proposals")
	}
	for _, s := range seats {
		if err := validateLosslessReviewItem("round-1 proposal "+s.Role, s.Output, maxLosslessReviewItemBytes); err != nil {
			return err
		}
		if strings.Contains(s.Output, "ERR_EVIDENCE_GAP") {
			return evidenceGapErr("round-1 proposal " + s.Role + " flagged ERR_EVIDENCE_GAP")
		}
	}
	for _, c := range critiques {
		if err := validateLosslessReviewItem("round-2 critique "+c.Role, c.Output, maxLosslessReviewItemBytes); err != nil {
			return err
		}
		if strings.Contains(c.Output, "ERR_EVIDENCE_GAP") {
			return evidenceGapErr("round-2 critique " + c.Role + " flagged ERR_EVIDENCE_GAP")
		}
	}
	if synthesis != "" {
		if err := validateLosslessReviewItem("synthesis", synthesis, maxLosslessReviewItemBytes); err != nil {
			return err
		}
		if strings.Contains(synthesis, "ERR_EVIDENCE_GAP") {
			return evidenceGapErr("synthesis flagged ERR_EVIDENCE_GAP")
		}
	}
	for _, v := range votes {
		if !utf8.ValidString(v.Note) || len(v.Note) > maxLosslessReviewItemBytes {
			return evidenceGapErr("vote blocker explanation for " + v.Role + " invalid UTF-8 or exceeds 128 KiB limit")
		}
		if strings.Contains(v.Note, "ERR_EVIDENCE_GAP") {
			return evidenceGapErr("vote " + v.Role + " flagged ERR_EVIDENCE_GAP")
		}
	}
	return nil
}

func markEvidenceGapVotes(draftSeats []threadSeatTurn, sha16 string, gapErr error) []seatVoteRecord {
	out := make([]seatVoteRecord, len(draftSeats))
	msg := gapErr.Error()
	for i, st := range draftSeats {
		out[i] = seatVoteRecord{
			Role: st.Role, Label: st.Label, Provider: st.Provider,
			Verdict: "CONTEST", Blockers: 1, SHA25616: sha16, Note: msg,
		}
	}
	return out
}

func summarizeRoundBlockers(round int, votes []seatVoteRecord, evasions []string) string {
	var parts []string
	for _, v := range votes {
		if v.Verdict != "ACCEPT" || v.Blockers > 0 {
			note := strings.TrimSpace(v.Note)
			if note == "" {
				note = "contested"
			} else if !utf8.ValidString(note) || len(note) > maxLosslessReviewItemBytes {
				note = "ERR_EVIDENCE_GAP: blocker explanation invalid UTF-8 or exceeds 128 KiB limit"
			}
			parts = append(parts, fmt.Sprintf("%s(%s, blockers=%d): %s", v.Role, v.Verdict, v.Blockers, note))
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
			if !utf8.ValidString(v.Note) || len(v.Note) > maxLosslessReviewItemBytes {
				b.WriteString("- " + v.Role + " (" + v.Verdict + "): ERR_EVIDENCE_GAP: blocker note exceeds 128 KiB lossless review limit\n")
			} else {
				b.WriteString("- " + v.Role + " (" + v.Verdict + "): " + v.Note + "\n")
			}
		}
	}
	if len(evasions) > 0 {
		b.WriteString("- Semantic evasion lint caught: " + strings.Join(evasions, ", ") + "\n")
	}
	if err := validateLosslessReviewItem("prior synthesis", prevSynth, maxLosslessReviewItemBytes); err != nil {
		b.WriteString("\n【上一版综合稿】\n" + err.Error())
		return b.String()
	}
	b.WriteString("\n【上一版综合稿】\n" + prevSynth)
	return b.String()
}

// runBoundedRenegotiation iterates up to maxRenegotiateRounds carrying forward prior round blockers
// until all seats unanimously sign ACCEPT (BLOCKERS: 0) on matching Caliber-A sha256_16 with zero evasions.
func (a *webApp) runBoundedRenegotiation(
	ctx context.Context,
	ledger *convergenceLedger,
	sse *sseWriter,
	threadID, runID, instID, locale, workDir string,
	draftSeats []threadSeatTurn,
	byRoute map[string]studioModel,
	st convergeRoundState,
) (convergeRoundState, bool, error) {
	var task string
	var critiques []threadSeatTurn
	if th := a.studio.getThread(threadID); th != nil {
		for i := len(th.Turns) - 1; i >= 0; i-- {
			if th.Turns[i].RunID == runID {
				task = th.Turns[i].Prompt
				critiques = th.Turns[i].Critiques
				break
			}
		}
	}
	if gapErr := validateConvergenceTurnPayloads(task, draftSeats, critiques, st.synthesis, st.votes); gapErr != nil {
		st.votes = markEvidenceGapVotes(draftSeats, st.sha16, gapErr)
		st.votesOK = false
		sse.send("error", map[string]string{"message": gapErr.Error()})
		return st, false, nil
	}

	chair := draftSeats[0]
	var priorRounds []string
	st.critiques = critiques
	if err := trackConvergenceMatrix(a.studio.stateDir, runID, 0, &st); err != nil {
		st.votesOK = false
		sse.send("error", map[string]string{"message": err.Error()})
		return st, false, nil
	}

	for round := 1; round <= maxRenegotiateRounds; round++ {
		if !st.votesOK || ledger.saveErr != nil || allVotesMatchDigest(st.votes, draftSeats, st.sha16, st.evasions) || ctx.Err() != nil {
			break
		}
		execID := fmt.Sprintf("%s:verdict-r%d:%s", instID, round, chair.Role)
		rCtx, cancelR := a.beginSeat(ctx, runID, execID, chair.Role, chair.Route)
		sse.send("phase", map[string]any{
			"phase":       "verdict",
			"step":        3,
			"renegotiate": true,
			"round":       round,
			"max_rounds":  maxRenegotiateRounds,
		})
		sse.send("seat_start", map[string]any{
			"role":    chair.Role,
			"route":   chair.Route,
			"model":   chair.Model,
			"phase":   "verdict",
			"round":   round,
			"exec_id": execID,
		})
		rStarted := time.Now()
		var revBuf strings.Builder
		rErr := ledger.exec(rCtx, a, seatExecSpec{
			ThreadID:   threadID,
			Role:       chair.Role,
			Route:      chair.Route,
			Model:      chair.Model,
			Effort:     chair.Effort,
			System:     "Resolve every contested blocker from root cause in one consolidated pass without punting choices and produce a zero-conflict Verdict.\n" + singlePassReviewRule(locale),
			Prompt:     renegotiatePromptWithHistory(locale, round, maxRoundsOrDefault(maxRenegotiateRounds), st.synthesis, st.votes, st.evasions, priorRounds),
			Permission: "read_only",
			WorkDir:    workDir,
			Locale:     locale,
		}, func(chunk string, reasoning bool) {
			if !reasoning && revBuf.Len() < 2<<20 {
				revBuf.WriteString(chunk)
			}
			sse.send("delta", map[string]any{"role": chair.Role, "chunk": a.studio.scrubLocalText(chunk), "reasoning": reasoning, "phase": "verdict", "exec_id": execID})
		})
		rStopped := !a.endSeat(rCtx, rErr) || rCtx.Err() != nil || ctx.Err() != nil
		cancelR()

		if rStopped || rErr != nil || strings.TrimSpace(revBuf.String()) == "" {
			rStatus, rMsg := "error", ""
			if rStopped {
				rStatus = "stopped"
			} else if rErr != nil {
				rMsg = a.studio.scrubText(rErr.Error())
			}
			sse.send("seat_done", map[string]any{
				"role":       chair.Role,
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
		rawRevision := revBuf.String()
		if serr := screenSynthesisBeforeTransform(rawRevision); serr != nil {
			sse.send("error", map[string]string{"message": serr.Error()})
			return st, true, serr
		}
		st.synthesis = a.studio.scrubText(rawRevision)
		if gapErr := validateLosslessReviewItem("revised synthesis", st.synthesis, maxLosslessReviewItemBytes); gapErr != nil {
			st.votes = markEvidenceGapVotes(draftSeats, st.sha16, gapErr)
			st.votesOK = false
			sse.send("error", map[string]string{"message": gapErr.Error()})
			return st, false, nil
		}
		sealed, evs, serr := sealCaliberASynthesis(runID, st.synthesis)
		if serr != nil || sealed == "" {
			st.votesOK = false
			sse.send("error", map[string]string{"message": "caliber seal failed"})
			return st, true, evidenceGapErr("caliber seal failed")
		}
		st.sha16, st.evasions = wholeFileSHA16(st.synthesis), evs
		sse.send("seat_done", map[string]any{
			"role":       chair.Role,
			"status":     "done",
			"elapsed_ms": time.Since(rStarted).Milliseconds(),
			"phase":      "verdict",
			"round":      round,
			"sha256_16":  st.sha16,
			"evasions":   st.evasions,
			"exec_id":    execID,
		})
		if serr := a.studio.setSynthesis(threadID, runID, rawRevision); serr != nil {
			sse.send("error", map[string]string{"message": "session persistence failed: " + redact.RedactCrashText(serr.Error())})
			return st, true, serr
		}
		if vEnv, ok := mintBusEnvelope(runID, fmt.Sprintf("verdict-rev%d", round+1), chair.Role, "*", "verdict", "sha256_16="+st.sha16+" "+st.synthesis); ok {
			ledger.append(a.studio, threadID, runID, vEnv)
			sse.send("envelope", vEnv)
		}
		st.votes, st.votesOK = a.pollSignOffVotes(ctx, ledger, sse, threadID, runID, locale, workDir, st.sha16, st.synthesis, draftSeats, byRoute)
		if gapErr := validateConvergenceTurnPayloads(task, draftSeats, critiques, st.synthesis, st.votes); gapErr != nil {
			st.votes = markEvidenceGapVotes(draftSeats, st.sha16, gapErr)
			st.votesOK = false
			sse.send("error", map[string]string{"message": gapErr.Error()})
			return st, false, nil
		}
		if err := trackConvergenceMatrix(a.studio.stateDir, runID, round, &st); err != nil {
			st.votesOK = false
			sse.send("error", map[string]string{"message": err.Error()})
			return st, false, nil
		}
	}
	return st, false, nil
}

func maxRoundsOrDefault(n int) int { return max(1, n) }

func verdictPromptChecked(locale, task string, seats []threadSeatTurn, critiques []threadSeatTurn) (string, error) {
	if err := validateConvergenceTurnPayloads(task, seats, critiques, "", nil); err != nil {
		return "", err
	}
	if len(critiques) < len(seats) {
		return "", evidenceGapErr("incomplete round-2 critiques for verdict synthesis")
	}
	return verdictPrompt(locale, task, seats, critiques), nil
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
		b.WriteString("### [Round 1] " + s.Role + " (" + s.Label + ")\n")
		if err := validateLosslessReviewItem("round-1 proposal "+s.Role, s.Output, maxLosslessReviewItemBytes); err != nil {
			b.WriteString(err.Error() + "\n\n")
			continue
		}
		b.WriteString(s.Output + "\n\n")
	}
	for _, c := range critiques {
		b.WriteString("### [Round 2 Multi-Seat Critique] " + c.Role + " (" + c.Label + ")\n")
		if err := validateLosslessReviewItem("round-2 critique "+c.Role, c.Output, maxLosslessReviewItemBytes); err != nil {
			b.WriteString(err.Error() + "\n\n")
			continue
		}
		b.WriteString(c.Output + "\n\n")
	}
	return b.String()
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
