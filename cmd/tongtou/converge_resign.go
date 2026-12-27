package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Preserve which signed material was retired. Claiming never changes the
// original draft epochs or lowers the thread's clear counters.
type resignReceipt struct {
	PriorWhole  string
	PriorVotes  string
	PriorMatrix string
	Cause       string
}

func priorBallot(t *threadTurn, dir string) *resignReceipt {
	if t == nil || t.Resign != nil || t.Synthesis == "" || t.RunID == "" || strings.Contains(t.RunID, "..") || strings.ContainsAny(t.RunID, "/\\\\") {
		return nil
	}
	old := &resignReceipt{PriorWhole: wholeFileDigest(t.Synthesis), PriorVotes: voteBallotSHA16(t.Votes)}
	if staleWholeFileBallot(t) {
		old.Cause = "stale ballot"
	}
	if dir != "" {
		raw, err := os.ReadFile(filepath.Join(dir, "matrix", t.RunID+".json"))
		if err == nil {
			var d issueMatrixDisk
			old.PriorMatrix = digestHex(raw)
			if json.Unmarshal(raw, &d) == nil && d.Frozen && d.RunID == t.RunID && d.WholeFileSHA == old.PriorWhole {
				switch {
				case d.SynthesisSHA == "", d.BallotSHA16 == wholeFileSHA16(t.Synthesis) && d.BallotSHA16 != old.PriorVotes:
					old.Cause = "legacy issue matrix"
				case t.SynthesisRevision == 0 && len(t.Votes) > 0 && d.BallotSHA16 == old.PriorVotes:
					old.Cause = "legacy prefix-only votes"
				}
			}
		}
	}
	if old.Cause == "" {
		return nil
	}
	return old
}

func turnNeedsResign(t *threadTurn, dir string) bool {
	return priorBallot(t, dir) != nil
}

// Old persisted closures have LastResetRoles and LastResetTurnIdx but no
// CloseClearSeq. In both formats exactly one automatic increment is allowed.
func autoClosedDraft(th *studioThread, run string, st threadSeatTurn) bool {
	lc := th.Lifecycle
	if lc == nil || run == "" || lc.LastClosedRunID != run || lc.SlicesClosed == 0 || lc.LastResetTurnIdx < 1 ||
		!slices.Contains(lc.LastResetRoles, st.Role) || th.ClearedTurnIdx[st.Role] != lc.LastResetTurnIdx ||
		th.ClearSeq[st.Role] != st.ClearEpoch+1 || lc.HandoffCleared[st.Role] {
		return false
	}
	if lc.CloseClearSeq != nil && lc.CloseClearSeq[st.Role] != th.ClearSeq[st.Role] {
		return false
	}
	for i := range th.Turns {
		if th.Turns[i].RunID == run {
			return i < lc.LastResetTurnIdx
		}
	}
	return false
}

func collectReviewDrafts(th *studioThread, run, dir string) (*threadTurn, []threadSeatTurn) {
	t, drafts := collectThreadMultiSeatDrafts(th, run)
	if len(drafts) > 0 || t == nil || !turnNeedsResign(t, dir) {
		return t, drafts
	}
	// Restrict the exception to the original single batch, never assembled history.
	if t.Quorum != nil {
		drafts = t.Quorum.drafts(t.Seats)
	} else {
		for _, st := range t.Seats {
			if st.Phase != "" || st.Status != "done" || strings.TrimSpace(st.Output) == "" {
				return t, nil
			}
		}
		drafts = ensureLeadFirstConsolidated(slices.Clone(t.Seats))
	}
	idx := slices.IndexFunc(th.Turns, func(v threadTurn) bool { return v.RunID == t.RunID })
	for _, st := range drafts {
		if st.ClearEpoch == th.ClearSeq[st.Role] && idx >= th.ClearedTurnIdx[st.Role] {
			continue
		}
		if !autoClosedDraft(th, t.RunID, st) {
			return t, nil
		}
	}
	return t, drafts
}
