package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// Immutable once attached to a turn. A later manual cross-exam must see the
// original denominator and the exact same drafts as the automatic pipeline.
type convergenceQuorum struct {
	ChairRole       string   `json:"chair_role"`
	Topic           string   `json:"topic"`
	ConvergeBatchID string   `json:"converge_batch_id"`
	TopicSHA16      string   `json:"topic_sha16"`
	ExpectedRoles   []string `json:"expected_roles"`
}

func (q *convergenceQuorum) drafts(seats []threadSeatTurn) []threadSeatTurn {
	if q == nil || len(q.ExpectedRoles) < 2 || len(q.ExpectedRoles) > 4 ||
		q.ConvergeBatchID == "" || strings.TrimSpace(q.Topic) == "" ||
		q.TopicSHA16 != digestHex([]byte(q.Topic))[:16] || !slices.Contains(q.ExpectedRoles, q.ChairRole) {
		return nil
	}
	byRole := make(map[string]threadSeatTurn)
	for _, st := range seats {
		if st.Phase != "converge_draft" || st.ConvergeBatchID != q.ConvergeBatchID {
			continue
		}
		_, duplicate := byRole[st.Role]
		if duplicate || !slices.Contains(q.ExpectedRoles, st.Role) || st.TopicSHA16 != q.TopicSHA16 ||
			st.Status != "done" || strings.TrimSpace(st.Output) == "" {
			return nil
		}
		byRole[st.Role] = st
	}
	if len(byRole) != len(q.ExpectedRoles) {
		return nil
	}
	drafts := []threadSeatTurn{byRole[q.ChairRole]}
	for _, role := range q.ExpectedRoles {
		if !validSeatRoleSet[role] {
			return nil
		}
		if role != q.ChairRole {
			drafts = append(drafts, byRole[role])
		}
	}
	return drafts
}

func sameDraftRoles(expected, actual []threadSeatTurn) bool {
	if len(expected) < 2 || len(expected) != len(actual) {
		return false
	}
	seen := make(map[string]bool)
	for _, st := range expected {
		if seen[st.Role] || !validSeatRoleSet[st.Role] {
			return false
		}
		seen[st.Role] = true
	}
	for _, st := range actual {
		if !seen[st.Role] {
			return false
		}
		delete(seen, st.Role)
	}
	return true
}

func (a *webApp) refreshConvergenceDrafts(threadID, runID string, expected []threadSeatTurn, opts []string) ([]threadSeatTurn, string) {
	th := a.studio.getThread(threadID)
	turn, drafts := collectReviewDrafts(th, runID, a.studio.stateDir)
	resign := turnNeedsResign(turn, a.studio.stateDir)
	if turn == nil || turn.Truncated || !sameDraftRoles(expected, drafts) ||
		(th.Lifecycle != nil && runID != "" && th.Lifecycle.LastClosedRunID == runID && !resign) {
		return nil, ""
	}
	if turn.Converged && !resign {
		return nil, ""
	}
	cur := a.studio.snapshotClearSeqs(threadID)
	for _, st := range drafts {
		if st.ClearEpoch != cur[st.Role] && !(resign && cur[st.Role] == th.ClearSeq[st.Role] && autoClosedDraft(th, runID, st)) {
			return nil, ""
		}
	}
	task := turn.Prompt
	if turn.Quorum != nil {
		task = turn.Quorum.Topic
	}
	if len(opts) > 1 && opts[1] != "" && drafts[0].Role != opts[1] {
		return nil, ""
	}
	if len(opts) > 2 && opts[2] != "" && task != opts[2] {
		return nil, ""
	}
	return drafts, task
}

// Formal execution is independent of the peer bridge. Include the frozen
// first-round drafts, then charge one run per actual model invocation.
func maxConvergenceRunsPerTurn(seats int) int {
	// Drafts + cross-exam, then one synthesis and a personal ballot from every seat per round.
	return 2*seats + (1+maxRenegotiateRounds)*(1+seats)
}

type convergenceLedger struct {
	remaining atomic.Int32
	saveOnce  sync.Once
	saveErr   error // accessed only after the current phase's WaitGroup
}

func newConvergenceLedger(seats int) *convergenceLedger {
	l := new(convergenceLedger)
	l.remaining.Store(int32(maxConvergenceRunsPerTurn(seats) - seats))
	return l
}

func (l *convergenceLedger) exec(ctx context.Context, a *webApp, spec seatExecSpec, emit deltaFunc) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if l.remaining.Add(-1) < 0 {
		return errors.New("convergence budget exhausted")
	}
	spec.PeerChild = true
	spec.peerBudget = l
	return a.execSeatStream(ctx, spec, emit)
}

// Envelope persistence is part of the sign-off evidence. Preserve even a
// transient error that might be hidden by a successful subsequent save.
func (l *convergenceLedger) append(s *studioState, threadID, runID string, env protocol.Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.updateTurnAndSaveLocked(threadID, runID, func(t *threadTurn) bool {
		if len(t.Envelopes) >= 120 {
			l.saveOnce.Do(func() { l.saveErr = errors.New("convergence evidence exceeds envelope capacity") })
			return false
		}
		t.Envelopes = append(slices.Clone(t.Envelopes), env)
		return true
	})
	if err != nil {
		l.saveOnce.Do(func() { l.saveErr = err })
	}
}

// Charge a frozen batch once, even across a restart or manual cross-exam.
func (s *studioState) claimFormalBatch(tid, run string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	claimed := false
	err := s.updateTurnAndSaveLocked(tid, run, func(turn *threadTurn) bool {
		previous := priorBallot(turn, s.stateDir)
		resign := previous != nil
		if turn.FormalStarted && !resign {
			return false
		}
		claimed = true
		turn.FormalStarted = true
		if resign {
			turn.Resign = previous
			turn.Converged = false
		}
		return true
	})
	return claimed, err
}
