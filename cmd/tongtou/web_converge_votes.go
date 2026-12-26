package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

var anchoredVoteDigest = regexp.MustCompile(`(?m)^sha256_16:[ \t]*([0-9a-fA-F]{16})[ \t]*$`)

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
	if note, allow := gateVoteMaterial(a.studio.stateDir, synthesis); !allow {
		for i, st := range draftSeats {
			res := provenance.ResolveSeatVendorFamilies(provenance.LineupSeat{Role: st.Role, Route: st.Route, Provider: st.Provider, Model: st.Model})
			votes[i] = seatVoteRecord{Role: st.Role, Label: st.Label, Provider: st.Provider, Route: st.Route, Model: st.Model, VendorFamilies: res.Families, CatalogVersion: res.CatalogVersion, Verdict: "CONTEST", Blockers: 1, SHA25616: "", Note: note}
		}
		return votes, false
	}
	execFailed := make([]bool, len(draftSeats))
	chairModel := byRoute[chair.Route]
	chairRes := provenance.ResolveSeatVendorFamilies(provenance.LineupSeat{Role: chair.Role, Route: chair.Route, Provider: firstNonEmpty(chair.Provider, chairModel.Provider), Model: chair.Model})
	votes[0] = seatVoteRecord{Role: chair.Role, Label: firstNonEmpty(chair.Label, chairModel.Label), Provider: firstNonEmpty(chair.Provider, chairModel.Provider), Route: chair.Route, Model: chair.Model, VendorFamilies: chairRes.Families, CatalogVersion: chairRes.CatalogVersion, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha16, AuthorAdopt: true, Note: "Chair synthesis sealed"}
	if lVote, ok := mintBusEnvelope(runID, "vote", chair.Role, chair.Role, "vote", "ACCEPT blockers=0 sha256_16="+sha16); ok {
		ledger.append(a.studio, threadID, runID, lVote)
		sse.send("envelope", lVote)
	}
	var voteWG sync.WaitGroup
	for i := 1; i < len(draftSeats); i++ {
		i, rev := i, draftSeats[i]
		m := byRoute[rev.Route]
		label := firstNonEmpty(rev.Label, m.Label)
		provider := firstNonEmpty(rev.Provider, m.Provider)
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
				Effort: "low", System: "Cast an explicit sign-off vote on the sealed whole-file synthesis.\n" + singlePassReviewRule(locale),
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
			if vErr != nil || stopped || voteOverflow || strings.TrimSpace(raw) == "" {
				execFailed[i] = true
				note := "missing, oversized or wrong-digest vote"
				if stopped {
					note = "vote canceled"
				} else if vErr != nil {
					note = a.studio.scrubText(vErr.Error())
				}
				res := provenance.ResolveSeatVendorFamilies(provenance.LineupSeat{Role: rev.Role, Route: rev.Route, Provider: provider, Model: rev.Model})
				votes[i] = seatVoteRecord{Role: rev.Role, Label: label, Provider: provider, Route: rev.Route, Model: rev.Model, VendorFamilies: res.Families, CatalogVersion: res.CatalogVersion, Verdict: "CONTEST", Blockers: 1, Note: note}
				return
			}
			rec := bindDeclaredVote(parseVoteOutput(rev.Role, label, provider, sha16, raw), raw, sha16)
			res := provenance.ResolveSeatVendorFamilies(provenance.LineupSeat{Role: rev.Role, Route: rev.Route, Provider: provider, Model: rev.Model})
			rec.Route, rec.Model, rec.VendorFamilies, rec.CatalogVersion = rev.Route, rev.Model, res.Families, res.CatalogVersion
			votes[i] = rec
			envBody := rec.Verdict
			if rec.SHA25616 != "" {
				envBody += " sha256_16=" + rec.SHA25616
			}
			if rec.Note != "" {
				envBody += " " + rec.Note
			}
			if voteEnv, ok := mintBusEnvelope(runID, "vote", rev.Role, chair.Role, "vote", envBody); ok {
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
