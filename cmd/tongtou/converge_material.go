package main

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode/utf8"
)

func reviewTask(t threadTurn) string {
	if t.Quorum != nil && strings.TrimSpace(t.Quorum.Topic) != "" {
		return t.Quorum.Topic
	}
	return t.Prompt
}

// Use the persisted input and material, never the mutable manuscript or its votes.
// The outbound digest covers file contents and the attached workspace diff.
func reviewBaseFor(t threadTurn) string {
	raw, err := json.Marshal(struct {
		Task, Prompt, Worktree, Input string
		Files                         []string
		Quorum                        *convergenceQuorum
		Seats, Critiques              []threadSeatTurn
		Merged                        []threadSeatTurn
	}{reviewTask(t), t.Prompt, t.Worktree, t.InputSHA256, t.Files, t.Quorum, t.Seats, t.Critiques, mergedReviewSeats(t)})
	if err != nil {
		return ""
	}
	return wholeFileDigest(string(raw))
}

func mergedReviewSeats(t threadTurn) []threadSeatTurn {
	if t.Quorum == nil && len(t.Seats) < 2 {
		return t.ConvergeSeats
	}
	return nil
}

func (s *studioState) reviewTurn(tid, run string) (threadTurn, error) {
	if th := s.getThread(tid); th != nil {
		for i := len(th.Turns) - 1; i >= 0; i-- {
			if th.Turns[i].RunID == run {
				return th.Turns[i], nil
			}
		}
	}
	return threadTurn{}, evidenceGapErr("review turn missing")
}

func (s *studioState) flagReviewGap(tid, run string, mark func(*materialGaps)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateTurnAndSaveLocked(tid, run, func(t *threadTurn) bool {
		mark(&t.Gaps)
		t.Truncated = true
		t.Converged = false
		return true
	})
}

func frozenReviewBase(t threadTurn, drafts []threadSeatTurn) string {
	if t.Quorum == nil && len(t.Seats) < 2 {
		t.ConvergeSeats = nil
		for _, d := range drafts {
			t.ConvergeSeats = append(t.ConvergeSeats, slimConvergeSeat(d))
		}
	}
	return reviewBaseFor(t)
}

func (s *studioState) checkDraftInputs(tid, run, task string, drafts []threadSeatTurn) error {
	t, err := s.reviewTurn(tid, run)
	if err != nil {
		return err
	}
	if t.Truncated || t.Gaps.blocksAccept() {
		return evidenceGapErr("review material incomplete")
	}
	if err := validateConvergenceTurnPayloads(task, drafts, nil, "", nil, t.Gaps); err != nil {
		if saveErr := s.flagReviewGap(tid, run, func(g *materialGaps) {
			stampReviewGaps(g, t.Prompt, task, "", drafts, nil)
			if !g.blocksAccept() {
				g.Drafts = true
			}
		}); saveErr != nil {
			return saveErr
		}
		return err
	}
	return nil
}

func (s *studioState) checkSigningInputs(tid, run, task string, drafts, critiques []threadSeatTurn, synthesis, base string) error {
	got, err := s.checkReviewInputs(tid, run, task, drafts, critiques, synthesis)
	if err != nil {
		return err
	}
	if got == "" || got != base {
		return evidenceGapErr("review inputs changed before signing")
	}
	return nil
}

// Check both actual phase inputs and the durable record, including any
// upstream loss signal. A failed validation never becomes a model prompt.
func (s *studioState) checkReviewInputs(tid, run, task string, drafts, critiques []threadSeatTurn, synthesis string) (string, error) {
	t, err := s.reviewTurn(tid, run)
	if err != nil {
		return "", err
	}
	if t.Truncated || t.Gaps.blocksAccept() {
		return "", evidenceGapErr("review material incomplete")
	}
	g := t.Gaps
	stampReviewGaps(&g, t.Prompt, reviewTask(t), synthesis, drafts, critiques)
	g.QuorumTopic = g.QuorumTopic || reviewTask(t) != task || strings.TrimSpace(task) == "" || !utf8.ValidString(task)
	g.Critiques = g.Critiques || !sameDraftRoles(drafts, critiques) || !sameDraftRoles(drafts, t.Critiques)
	for _, c := range critiques {
		if c.Status != "done" || !utf8.ValidString(c.Output) || strings.TrimSpace(c.Output) == "" {
			g.Critiques = true
		}
	}
	if synthesis != "" && t.Synthesis != synthesis {
		g.Synthesis = true
	}
	if err := validateConvergenceTurnPayloads(task, drafts, critiques, synthesis, nil, g); err != nil {
		if !g.blocksAccept() {
			g.Drafts = true
		}
		if saveErr := s.flagReviewGap(tid, run, func(dst *materialGaps) {
			dst.Critiques = dst.Critiques || g.Critiques
			dst.Drafts = dst.Drafts || g.Drafts
			dst.Synthesis = dst.Synthesis || g.Synthesis
			dst.Prompt = dst.Prompt || g.Prompt
			dst.QuorumTopic = dst.QuorumTopic || g.QuorumTopic
		}); saveErr != nil {
			return "", saveErr
		}
		return "", err
	}
	return frozenReviewBase(t, drafts), nil
}

func (s *studioState) screenReviewVerdict(tid, run string, sse *sseWriter, role, execID, raw string) (string, error) {
	clean, err := emitScreenedVerdict(sse, s, role, execID, raw)
	if err != nil {
		if saveErr := s.flagReviewGap(tid, run, func(g *materialGaps) { g.Synthesis = true }); saveErr != nil {
			return "", saveErr
		}
	}
	return clean, err
}

func openIssueInstructions(m *IssueMatrix) string {
	if m == nil {
		return ""
	}
	var items []string
	for id, e := range m.current {
		if e.Status == issueOpen {
			items = append(items, id+" "+e.Category)
		}
	}
	if len(items) == 0 {
		return ""
	}
	sort.Strings(items)
	return "\nStill open (ID category). Resolve individually with ISSUE <id> <category> closed <evidence>:\n" + strings.Join(items, "\n")
}
