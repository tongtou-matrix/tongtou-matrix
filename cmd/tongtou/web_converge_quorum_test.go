package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func frozenMeshTurn(chair string, roles ...string) threadTurn {
	q := &convergenceQuorum{ChairRole: chair, Topic: "frozen task", ConvergeBatchID: "batch", ExpectedRoles: roles}
	q.TopicSHA16 = digestHex([]byte(q.Topic))[:16]
	turn := threadTurn{RunID: "run-frozen", Prompt: "independent user prompt", Pipeline: "converge", Quorum: q}
	id := map[string][2]string{
		"lead": {"cli:agy", "google"}, "deputy_a": {"cli:grok", "xai"},
		"deputy_b": {"cli:codex", "openai"}, "blade": {"cli:claude", "anthropic"},
	}
	for _, role := range roles {
		turn.Seats = append(turn.Seats, threadSeatTurn{
			Role: role, Route: id[role][0], Provider: id[role][1], Status: "done", Output: "draft by " + role,
			ConvergeBatchID: q.ConvergeBatchID, TopicSHA16: q.TopicSHA16, Phase: "converge_draft",
		})
	}
	return turn
}

func TestConvergenceQuorumDraftIsolation(t *testing.T) {
	turn := frozenMeshTurn("deputy_a", "lead", "deputy_a", "deputy_b")
	old := turn.Seats[2]
	old.Output = "forbidden D2 text"
	old.Phase = "quick_consult"
	earlier := old
	earlier.Phase = "converge_draft"
	earlier.ConvergeBatchID = "other"
	turn.Seats = append(turn.Seats, old, earlier)
	if drafts := turn.Quorum.drafts(turn.Seats); len(drafts) != 3 || drafts[0].Role != "deputy_a" || drafts[2].Output != "draft by deputy_b" {
		t.Fatal(drafts)
	}
	for _, variant := range []string{"missing", "stopped", "empty", "wrong hash", "duplicate", "quick", "other batch", "stale"} {
		t.Run(variant, func(t *testing.T) {
			changed := turn
			changed.Seats = slices.Clone(turn.Seats)
			st := &changed.Seats[2]
			th := &studioThread{Turns: []threadTurn{{Seats: turn.Seats[:3]}}}
			switch variant {
			case "missing":
				changed.Seats = slices.Delete(changed.Seats, 2, 3)
			case "stopped":
				st.Status = "stopped"
			case "empty":
				st.Output = " "
			case "wrong hash":
				st.TopicSHA16 = "0000000000000000"
			case "duplicate":
				changed.Seats = append(changed.Seats, *st)
			case "quick":
				st.Phase = "quick_consult"
			case "other batch":
				st.ConvergeBatchID = "other"
			case "stale":
				th.ClearSeq = map[string]uint64{"deputy_b": 1}
			}
			th.Turns = append(th.Turns, changed)
			if _, drafts := collectThreadMultiSeatDrafts(th, turn.RunID); len(drafts) != 0 {
				t.Fatal(drafts)
			}
		})
	}
}

func runFrozenTurn(t *testing.T, a *webApp, turn threadTurn) (bool, error, string) {
	t.Helper()
	q := turn.Quorum
	rec := httptest.NewRecorder()
	ok, err := a.runCrossExamAndVerdict(context.Background(), &sseWriter{w: rec, flush: rec}, parityID,
		turn.RunID, "en", "", q.drafts(turn.Seats), nil, turn.RunID, q.ChairRole, q.Topic)
	return ok, err, rec.Body.String()
}

func TestConvergenceQuorumDynamicChairAndBudget(t *testing.T) {
	for _, tc := range []struct {
		name          string
		turn          threadTurn
		rounds, limit int
	}{
		{"trio", frozenMeshTurn("deputy_b", "lead", "deputy_a", "deputy_b"), 3, 22},
		{"quad", frozenMeshTurn("lead", "blade", "deputy_a", "deputy_b", "lead"), 0, 28},
		{"explicit", frozenMeshTurn("deputy_a", "deputy_a", "deputy_b"), 0, 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := len(tc.turn.Seats)
			if got := maxConvergenceRunsPerTurn(n); got != tc.limit {
				t.Fatal(got)
			}
			dir := testStateDir(t)
			a := parityApp(t, dir)
			a.studio.upsertTurn(parityID, "trio", tc.turn)
			var verdicts, calls atomic.Int32
			a.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
				calls.Add(1)
				if !spec.PeerChild || spec.Permission != "read_only" || spec.PeerTool != nil || len(spec.ExtraEnv) > 0 {
					t.Error("formal seat received root privileges")
				}
				switch {
				case strings.Contains(spec.Prompt, "Phase 2"):
					if !strings.Contains(spec.Prompt, tc.turn.Quorum.Topic) {
						t.Error("missing frozen topic")
					}
					emit("challenge", false)
				case strings.Contains(spec.Prompt, "Phase 4"):
					if int(verdicts.Load()) <= tc.rounds {
						emit("VERDICT: CONTEST\nBLOCKERS: 1\nNOTE: tighten limits", false)
					} else {
						emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: resolved"), false)
					}
				default:
					if spec.Role != tc.turn.Quorum.ChairRole {
						t.Error("wrong chair", spec.Role)
					}
					verdicts.Add(1)
					decision := "confirmed decision"
					if round := verdicts.Load() - 2; round >= 0 {
						for _, st := range tc.turn.Seats {
							decision += fmt.Sprintf("\nISSUE VOTE-%s-R%d code_review closed verified revised limits", st.Role, round)
						}
					}
					emit(decision, false)
				}
				return nil
			}
			ok, err, events := runFrozenTurn(t, a, tc.turn)
			if !ok || err != nil || int(calls.Load()) != (2+tc.rounds)*n+tc.rounds+1 {
				t.Fatalf("ok=%v err=%v runs=%d events=%s", ok, err, calls.Load(), events)
			}
			persisted := newStudioState("", dir).getThread(parityID).Turns[0]
			if !isTurnConverged(persisted, dir) || persisted.Votes[0].Role != tc.turn.Quorum.ChairRole || len(persisted.Votes) != n {
				t.Fatalf("invalid persisted vote: %+v", persisted.Votes)
			}
			persisted.Synthesis += " changed"
			if isTurnConverged(persisted, dir) {
				t.Fatal("modified synthesis still considered signed")
			}
		})
	}
}

func TestConvergenceQuorumFailures(t *testing.T) {
	for _, variant := range []string{"frozen busy", "empty critique", "missing vote", "wrong digest", "stopped vote", "clear during vote", "disk"} {
		t.Run(variant, func(t *testing.T) {
			turn := frozenMeshTurn("deputy_b", "lead", "deputy_b")
			dir := testStateDir(t)
			a := parityApp(t, dir)
			a.studio.upsertTurn(parityID, "trio", turn)
			if variant == "frozen busy" {
				if !a.studio.tryAcquireSeatRun(parityID, "lead", "other") {
					t.Fatal("busy setup")
				}
				defer a.studio.releaseSeatRun(parityID, "lead", "other")
			}
			if variant == "disk" {
				a.studio.stateDir = filepath.Join(dir, "missing")
			}
			var votes, calls atomic.Int32
			a.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
				calls.Add(1)
				if strings.Contains(spec.Prompt, "Phase 4") {
					votes.Add(1)
					switch variant {
					case "missing vote":
						return nil
					case "wrong digest":
						emit("VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: sha256_16=0000000000000000", false)
						return nil
					case "stopped vote":
						if !a.studio.cancelSeat(turn.RunID, spec.Role) {
							t.Error("seat not stoppable")
						}
					case "clear during vote":
						if _, _, err := a.studio.tryClearSeatContext(parityID, spec.Role); err != nil {
							t.Error(err)
						}
					}
					emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: complete"), false)
				} else if variant != "empty critique" || spec.Role != "lead" {
					emit("review", false)
				}
				return nil
			}
			ok, err, events := runFrozenTurn(t, a, turn)
			// A mismatched whole-file line is a real CONTEST, so the bounded
			// renegotiation may poll again. An exec failure stops at one poll.
			tooManyVotes := int(votes.Load()) > len(turn.Seats) && variant != "wrong digest"
			if ok || (err != nil) != (variant == "disk") || !strings.Contains(events, "quorum_incomplete") ||
				tooManyVotes || (variant == "frozen busy" && calls.Load() != 0) {
				t.Fatalf("ok=%v err=%v events=%s", ok, err, events)
			}
			th := newStudioState("", dir).getThread(parityID)
			if th.Turns[0].Converged || th.Lifecycle != nil && th.Lifecycle.SlicesClosed != 0 {
				t.Fatal("unexpected closure")
			}
		})
	}
}

func TestConvergenceQuorumToolbarChair(t *testing.T) {
	for _, tc := range []struct {
		chair string
		roles []string
	}{
		{"lead", []string{"deputy_b", "lead", "deputy_a", "blade"}},
		{"deputy_b", []string{"deputy_b", "deputy_a"}},
	} {
		t.Run(tc.chair, func(t *testing.T) {
			a := parityApp(t, testStateDir(t))
			in := streamRequest{ThreadID: parityID, Mode: "quad", Locale: "en", Prompt: "choose a design", Pipeline: "converge", Permission: "read_only"}
			for _, role := range tc.roles {
				in.Seats = append(in.Seats, streamSeatReq{Role: role, Route: "sim:offline"})
			}
			var calls atomic.Int32
			a.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
				calls.Add(1)
				switch {
				case strings.Contains(spec.System, "Consensus Verdict"):
					if spec.Role != tc.chair {
						t.Error("incorrect chair", spec.Role)
					}
					emit("accepted proposal", false)
				case strings.Contains(spec.System, "Cast an explicit"):
					emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: verified"), false)
				default:
					emit("draft or challenge", false)
				}
				return nil
			}
			events := parityPost(t, a, "stream", in, 200)
			got := a.studio.getThread(parityID).Turns[0]
			if got.Converged || isTurnConverged(got, a.studio.stateDir) || got.Grade != "simulated" || got.Quorum == nil || got.Quorum.ChairRole != tc.chair ||
				!slices.Equal(got.Quorum.ExpectedRoles, tc.roles) || int(calls.Load()) != 3*len(tc.roles)+1 {
				t.Fatalf("wrong toolbar result: runs=%d events=%s", calls.Load(), events)
			}
		})
	}
}

func TestConvergenceQuorumRejectsDuplicateOrMissingVotes(t *testing.T) {
	turn := frozenMeshTurn("lead", "lead", "deputy_a", "deputy_b")
	turn.Synthesis, turn.SynthesisRevision = "agreed", 1
	digest := turn.synthesisTicket()
	var votes []seatVoteRecord
	for _, role := range turn.Quorum.ExpectedRoles {
		votes = append(votes, seatVoteRecord{Role: role, Verdict: "ACCEPT", SHA25616: digest.SHA25616, Ticket: digest, AuthorAdopt: role == turn.Quorum.ChairRole})
	}
	if !allVotesMatchDigest(votes, turn.Seats, digest, nil) {
		t.Fatal("valid votes rejected")
	}
	for _, invalid := range [][]seatVoteRecord{
		votes[:2], {votes[0], votes[0], votes[2]}, append(slices.Clone(votes), votes[2]),
	} {
		if allVotesMatchDigest(invalid, turn.Seats, digest, nil) {
			t.Fatal("invalid sign-off", invalid)
		}
	}
	votes[1].SHA25616 = "8877665544332211"
	if allVotesMatchDigest(votes, turn.Seats, digest, nil) {
		t.Fatal("wrong digest accepted")
	}
}
