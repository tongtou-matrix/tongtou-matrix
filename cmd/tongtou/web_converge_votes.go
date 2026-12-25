package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

var declaredVoteDigest = regexp.MustCompile("(?i)sha256_16[ \t]*[:=：][ \t]*[`'\"]?([a-z0-9_-]+)")

func mismatchedVoteDigest(raw, expected string) bool {
	for _, m := range declaredVoteDigest.FindAllStringSubmatch(raw, -1) {
		if !strings.EqualFold(m[1], expected) {
			return true
		}
	}
	return false
}

func chairVerdictLabel(locale string, converged bool, votes []seatVoteRecord) string {
	if !converged || len(votes) < 2 {
		return formatConvergenceVerdictLabel(locale, false, false, false)
	}
	if votes[0].Role == "lead" && len(votes) == 3 && (votes[1].Role == "deputy_a" || votes[2].Role == "deputy_a") && (votes[1].Role == "deputy_b" || votes[2].Role == "deputy_b") {
		return convergenceVerdictLabelFromVotes(locale, true, votes)
	}
	if locale == "zh-CN" {
		return fmt.Sprintf("%s 主持，%d 席全票通过", votes[0].Role, len(votes))
	}
	return fmt.Sprintf("%s chaired, %d unanimous votes", votes[0].Role, len(votes))
}

func (a *webApp) pollSignOffVotes(
	ctx context.Context,
	ledger *convergenceLedger,
	sse *sseWriter,
	threadID, runID, locale, workDir, sha16, synthesis string,
	draftSeats []threadSeatTurn,
	byRoute map[string]studioModel,
) ([]seatVoteRecord, bool) {
	const maxSignOffSynthesisBytes = 64 << 10
	chair := draftSeats[0]
	sse.send("phase", map[string]any{"phase": "vote", "step": 4, "sha256_16": sha16})
	votes := make([]seatVoteRecord, len(draftSeats))
	if len(synthesis) > maxSignOffSynthesisBytes {
		note := "EVIDENCE_GAP: truncated preview cannot ACCEPT"
		if _, spill, spillErr := stageOversizeText(a.studio.stateDir, synthesis, maxSignOffSynthesisBytes); spillErr != nil {
			note = "EVIDENCE_GAP: " + spillErr.Error()
		} else if spill.OriginalSHA256 != "" {
			note = "EVIDENCE_GAP: full synthesis spilled sha256=" + spill.OriginalSHA256
		}
		if err := rejectAcceptOnPreview(true, "ACCEPT"); err != nil && !strings.Contains(note, "EVIDENCE_GAP") {
			note = err.Error()
		}
		for i, st := range draftSeats {
			votes[i] = seatVoteRecord{Role: st.Role, Label: st.Label, Provider: st.Provider, Verdict: "CONTEST", Blockers: 1, SHA25616: sha16, Note: note}
		}
		return votes, false
	}
	execFailed := make([]bool, len(draftSeats))
	votes[0] = seatVoteRecord{Role: chair.Role, Label: chair.Label, Provider: chair.Provider, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha16, Note: "Chair synthesis sealed"}
	if lVote, ok := mintBusEnvelope(runID, "vote", chair.Role, chair.Role, "vote", "ACCEPT blockers=0 sha256_16="+sha16); ok {
		ledger.append(a.studio, threadID, runID, lVote)
		sse.send("envelope", lVote)
	}
	var voteWG sync.WaitGroup
	for i := 1; i < len(draftSeats); i++ {
		i, rev := i, draftSeats[i]
		m := byRoute[rev.Route]
		voteWG.Add(1)
		go func() {
			defer voteWG.Done()
			const maxVoteReplyBytes = 16384
			var vBuf strings.Builder
			voteOverflow := false
			execID := runID + ":vote:" + rand.Text()[:8]
			vCtx, cancel := a.beginSeat(ctx, runID, execID, rev.Role, rev.Route)
			vErr := ledger.exec(vCtx, a, seatExecSpec{
				ThreadID: threadID, Role: rev.Role, Route: rev.Route, Model: rev.Model,
				Effort: "low", System: "Cast an explicit sign-off vote on the full Caliber-A sealed synthesis.\n" + singlePassReviewRule(locale),
				Prompt: votePrompt(locale, sha16, synthesis), Permission: "read_only",
				WorkDir: workDir, Locale: locale,
			}, func(chunk string, reasoning bool) {
				if !reasoning {
					if vBuf.Len()+len(chunk) > maxVoteReplyBytes {
						voteOverflow = true
					} else {
						vBuf.WriteString(chunk)
					}
				}
			})
			stopped := !a.endSeat(vCtx, vErr) || vCtx.Err() != nil
			cancel()
			raw := a.studio.scrubText(vBuf.String())
			if vErr != nil || stopped || voteOverflow || strings.TrimSpace(raw) == "" || mismatchedVoteDigest(raw, sha16) {
				execFailed[i] = true
				note := "missing, oversized or wrong-digest vote"
				if stopped {
					note = "vote canceled"
				} else if vErr != nil {
					note = a.studio.scrubText(vErr.Error())
				}
				votes[i] = seatVoteRecord{Role: rev.Role, Label: m.Label, Provider: m.Provider, Verdict: "CONTEST", Blockers: 1, SHA25616: sha16, Note: note}
				return
			}
			rec := parseVoteOutput(rev.Role, m.Label, m.Provider, sha16, raw)
			votes[i] = rec
			if voteEnv, ok := mintBusEnvelope(runID, "vote", rev.Role, chair.Role, "vote", rec.Verdict+" sha256_16="+sha16+" "+rec.Note); ok {
				ledger.append(a.studio, threadID, runID, voteEnv)
				sse.send("envelope", voteEnv)
			}
		}()
	}
	voteWG.Wait()
	allExecOK := true
	for _, f := range execFailed {
		if f {
			allExecOK = false
			break
		}
	}
	return votes, allExecOK
}
