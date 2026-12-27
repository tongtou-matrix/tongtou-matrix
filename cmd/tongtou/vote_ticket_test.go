package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func bindTestVotes(turn threadTurn, votes []seatVoteRecord) {
	for i := range votes {
		votes[i].Ticket = turn.synthesisTicket()
		votes[i].AuthorAdopt = i == 0
	}
}

func TestConvergePersonalChairConfirmation(t *testing.T) {
	for _, missing := range []bool{true, false} {
		turn := frozenMeshTurn("deputy_b", "lead", "deputy_a", "deputy_b")
		dir := testStateDir(t)
		app := parityApp(t, dir)
		app.studio.upsertTurn(parityID, "trio", turn)
		var chairCalls atomic.Int32
		app.execSeatHook = func(_ context.Context, s seatExecSpec, emit deltaFunc) error {
			if !strings.Contains(s.Prompt, "Phase 4") {
				emit("完整裁定\n", false)
				return nil
			}
			if s.Role == turn.Quorum.ChairRole {
				chairCalls.Add(1)
				if missing {
					return nil
				}
			}
			emit(withDeclaredVoteDigest(s.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: confirmed by "+s.Role), false)
			return nil
		}
		ok, err, events := runFrozenTurn(t, app, turn)
		if err != nil || ok == missing || chairCalls.Load() != 1 {
			t.Fatalf("missing=%t chair calls=%d err=%v %s", missing, chairCalls.Load(), err, events)
		}
		saved := newStudioState("", dir).getThread(parityID).Turns[0]
		if len(saved.Votes) != 3 || !saved.Votes[0].AuthorAdopt || saved.Converged != ok {
			t.Fatalf("votes: %+v", saved.Votes)
		}
		chairEnvelopes := 0
		for _, env := range saved.Envelopes {
			if env.Kind == "vote" && env.FromSeat == turn.Quorum.ChairRole {
				chairEnvelopes++
				if env.ToSeat == env.FromSeat || !strings.Contains(env.Summary, "confirmed by deputy_b") {
					t.Fatal(env)
				}
			}
		}
		if missing {
			if chairEnvelopes != 0 || saved.Votes[0].Verdict == "ACCEPT" {
				t.Fatal("missing chair produced approval")
			}
			continue
		}
		n, err := countIndependentAccepts(saved.Votes, writerIdentitySet(saved))
		if n != 2 || err != nil || chairEnvelopes != 1 {
			t.Fatal(n, err, chairEnvelopes)
		}
		saved.SynthesisRevision++
		if isTurnConverged(saved, dir) {
			t.Fatal("same bytes accepted under another revision")
		}
	}
}

func TestVoteDeclaredTicket(t *testing.T) {
	seat := threadSeatTurn{Role: "lead", Provider: "google"}
	const body = "合议\n"
	ticket := seal.NewConsensusTicket("run", "v1", []byte(body))
	raw := withDeclaredVoteDigest(votePrompt("en", body, ticket, seat.Role, true), "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: adopted")
	if got := parseSignOff(seat, true, ticket, raw); got.Verdict != "ACCEPT" || got.Ticket != ticket || !got.AuthorAdopt {
		t.Fatal(got)
	}
	for _, bad := range []string{
		strings.Replace(raw, "v1", "v2", 1), strings.Replace(raw, "run", "other", 1),
		strings.Replace(raw, "byte_length: 7", "byte_length: 3", 1), strings.Replace(raw, "author_adopt", "independent_review", 1),
		strings.Replace(raw, "seat: lead", "seat: deputy_a", 1),
		strings.Replace(raw, ticket.EOFSHA256, ticket.SHA25616+strings.Repeat("0", 48), 1),
		strings.Replace(raw, "whole_file_vote", "caliber_a_prefix", 1), strings.Replace(raw, "whole_file_vote", "d09_post_commit", 1),
		raw + "\n**SHA256_16: " + ticket.SHA25616 + "**",
		strings.Replace(raw, "NOTE: adopted", "NOTE: version: v2", 1),
		"VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: signed\nsha256_16: " + ticket.SHA25616,
	} {
		if got := parseSignOff(seat, true, ticket, bad); got.Verdict == "ACCEPT" {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, line := range strings.Split(raw, "\n") {
		for _, bad := range []string{strings.Replace(raw, line, "", 1), raw + "\n" + line} {
			if got := parseSignOff(seat, true, ticket, bad); got.Verdict == "ACCEPT" {
				t.Fatalf("missing or repeated %q", line)
			}
		}
	}
}
