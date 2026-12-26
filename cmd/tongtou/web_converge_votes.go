package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

var anchoredVoteDigest = regexp.MustCompile(`(?m)^sha256_16:[ \t]*([0-9a-fA-F]{16})[ \t]*$`)

func chairVerdictLabel(locale string, converged bool, votes []seatVoteRecord) string {
	if !converged || len(votes) < 2 || !votes[0].AuthorAdopt {
		return formatConvergenceVerdictLabel(locale, false, false, false)
	}
	if len(votes) == 2 {
		if locale == "zh-CN" {
			return "主笔确认，1 人复核"
		}
		return "Author confirmed, 1 reviewer"
	}
	if locale == "zh-CN" {
		return fmt.Sprintf("%s 主持，议题一致", votes[0].Role)
	}
	return fmt.Sprintf("%s chaired, topic consensus", votes[0].Role)
}

func (a *webApp) pollSignOffVotes(
	ctx context.Context,
	ledger *convergenceLedger,
	sse *sseWriter,
	threadID, runID, locale, workDir string, ticket seal.ConsensusTicket, synthesis string,
	draftSeats []threadSeatTurn,
	byRoute map[string]studioModel,
) ([]seatVoteRecord, bool) {
	if len(draftSeats) < 2 || evidence.VerifyConsensusTicket(ticket, runID, ticket.Version, []byte(synthesis)) != nil {
		return nil, false
	}
	chair := draftSeats[0]
	sse.send("phase", map[string]any{"phase": "vote", "step": 4, "sha256_16": ticket.SHA25616, "ticket": ticket})
	votes := make([]seatVoteRecord, len(draftSeats))
	if note, allow := gateVoteMaterial(a.studio.stateDir, synthesis); !allow {
		for i, st := range draftSeats {
			votes[i] = signOffFailure(st, i == 0, note)
		}
		return votes, false
	}
	execFailed := make([]bool, len(draftSeats))
	var voteWG sync.WaitGroup
	for i, rev := range draftSeats {
		m := byRoute[rev.Route]
		rev.Label = firstNonEmpty(rev.Label, m.Label)
		rev.Provider = firstNonEmpty(rev.Provider, m.Provider)
		voteWG.Go(func() {
			spec := seatExecSpec{
				PureCollab: sse.pureCollab,
				ThreadID:   threadID, Role: rev.Role, Route: rev.Route, Model: rev.Model,
				Effort: "low", System: "Cast an explicit sign-off vote on the sealed whole-file synthesis.\n" + singlePassReviewRule(locale),
				Prompt: votePrompt(locale, synthesis, ticket, rev.Role, i == 0), Permission: "read_only",
				WorkDir: workDir, Locale: locale,
			}
			raw, failure := a.requestSignOff(ctx, ledger, runID, spec)
			if failure != "" {
				execFailed[i] = true
				votes[i] = signOffFailure(rev, i == 0, failure)
				return
			}
			rec := parseSignOff(rev, i == 0, ticket, raw)
			votes[i] = withVoteProvenance(rec, rev)
			// Keep the actual response as evidence, including the chair's explicit adoption.
			to := chair.Role
			if rec.AuthorAdopt {
				to = "*"
			}
			if env, ok := mintBusEnvelope(runID, "vote", rev.Role, to, "vote", raw); ok {
				votes[i].ReplySHA256 = env.ArtifactSHA256
				ledger.append(a.studio, threadID, runID, env)
				sse.send("envelope", env)
			} else {
				execFailed[i] = true
			}
		})
	}
	voteWG.Wait()
	return votes, !slices.Contains(execFailed, true)
}

func withVoteProvenance(v seatVoteRecord, st threadSeatTurn) seatVoteRecord {
	res := provenance.ResolveSeatVendorFamilies(provenance.LineupSeat{
		Role: st.Role, Route: st.Route, Provider: st.Provider, Model: st.Model,
	})
	v.Route, v.Model, v.VendorFamilies, v.CatalogVersion = st.Route, st.Model, res.Families, res.CatalogVersion
	return v
}

func signOffFailure(st threadSeatTurn, author bool, note string) seatVoteRecord {
	return withVoteProvenance(seatVoteRecord{
		Role: st.Role, Label: st.Label, Provider: st.Provider, AuthorAdopt: author,
		Verdict: "CONTEST", Blockers: 1, Note: note,
	}, st)
}

func (a *webApp) requestSignOff(ctx context.Context, ledger *convergenceLedger, runID string, spec seatExecSpec) (string, string) {
	const maxVoteReplyBytes = 16384
	var buf strings.Builder
	overflow := false
	execID := runID + ":vote:" + rand.Text()[:8]
	vCtx, cancel := a.beginSeat(ctx, runID, execID, spec.Role, spec.Route)
	defer cancel()
	err := ledger.exec(vCtx, a, spec, func(chunk string, reasoning bool) {
		if reasoning || overflow {
			return
		}
		if buf.Len()+len(chunk) > maxVoteReplyBytes {
			overflow = true
			return
		}
		buf.WriteString(chunk)
	})
	if !a.endSeat(vCtx, err) || vCtx.Err() != nil {
		return "", "vote canceled"
	}
	if err != nil {
		return "", "vote failed: " + a.studio.scrubText(err.Error())
	}
	if overflow || strings.TrimSpace(buf.String()) == "" {
		return "", "missing or oversized vote"
	}
	return a.studio.scrubText(buf.String()), ""
}
