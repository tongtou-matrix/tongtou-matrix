package main

import (
	"cmp"
	"crypto/rand"
	"errors"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type threadSeatTurn struct {
	effortReceipt
	PeerContinuations int `json:"peer_continuations,omitempty"`

	Phase           string `json:"phase,omitempty"`
	ConvergeBatchID string `json:"converge_batch_id,omitempty"`
	TopicSHA16      string `json:"topic_sha16,omitempty"`
	Role            string `json:"role"`
	Route           string `json:"route"`
	Label           string `json:"label"`
	Model           string `json:"model"`
	Effort          string `json:"effort,omitempty"`
	Provider        string `json:"provider"`
	Prompt          string `json:"prompt,omitempty"`
	Status          string `json:"status"` // "done" | "error" | "stopped"
	Reasoning       string `json:"reasoning,omitempty"`
	Output          string `json:"output"`
	Error           string `json:"error,omitempty"`
	ElapsedMS       int64  `json:"elapsed_ms"`
	Tokens          int    `json:"tokens,omitempty"`
	UsageSource     string `json:"usage_source,omitempty"`
	CachedTokens    int    `json:"cached_tokens,omitempty"`
	HasCachedTokens bool   `json:"has_cached_tokens,omitempty"`
	ClearEpoch      uint64 `json:"clear_epoch,omitempty"`
}

type threadTurn struct {
	InputSHA256               string              `json:"input_sha256,omitempty"`
	Resign                    *resignReceipt      `json:"resign,omitempty"`
	FormalStarted             bool                `json:"formal_started,omitempty"`
	Quorum                    *convergenceQuorum  `json:"quorum,omitempty"`
	ID                        string              `json:"turn_id"`
	RunID                     string              `json:"run_id"`
	Worktree                  string              `json:"worktree,omitempty"`
	Prompt                    string              `json:"prompt"`
	Files                     []string            `json:"files,omitempty"`
	Redacted                  bool                `json:"redacted"`
	Mode                      string              `json:"mode"`
	Pipeline                  string              `json:"pipeline,omitempty"`
	Grade                     string              `json:"independence_grade"`
	CreatedAt                 time.Time           `json:"created_at"`
	Seats                     []threadSeatTurn    `json:"seats"`
	ConvergeSeats             []threadSeatTurn    `json:"converge_seats,omitempty"`
	Critiques                 []threadSeatTurn    `json:"critiques,omitempty"`
	Synthesis                 string              `json:"synthesis,omitempty"`
	SynthesisRevision         uint64              `json:"synthesis_revision,omitempty"`
	SynthesisSHA16            string              `json:"synthesis_sha256_16,omitempty"`
	CaliberASHA16             string              `json:"caliber_a_sha16,omitempty"`
	WholeFileSHA256           string              `json:"whole_file_sha256,omitempty"`
	WholeFileSHA16            string              `json:"whole_file_sha16,omitempty"`
	SynthesisOriginalSHA256   string              `json:"synthesis_original_sha256,omitempty"`
	SynthesisDerivativeSHA256 string              `json:"synthesis_derivative_sha256,omitempty"`
	Gaps                      materialGaps        `json:"material_gaps,omitempty"`
	Votes                     []seatVoteRecord    `json:"votes,omitempty"`
	Envelopes                 []protocol.Envelope `json:"envelopes,omitempty"`
	Sealed                    bool                `json:"sealed"`
	PackID                    string              `json:"pack_id,omitempty"`
	Converged                 bool                `json:"converged,omitempty"`
	Truncated                 bool                `json:"truncated,omitempty"`
}

type studioThread struct {
	Ledger            *transcript.ConsensusLedger `json:"consensus_ledger,omitempty"`
	LedgerRevision    uint64                      `json:"ledger_revision,omitempty"`
	ledgerInvalid     bool
	PendingSwapBriefs map[string]string        `json:"pending_swap_briefs,omitempty"`
	PendingSwapSHA16  map[string]string        `json:"pending_swap_sha16,omitempty"`
	PendingSeats      map[string]streamSeatReq `json:"pending_seats,omitempty"`
	PendingLead       *streamSeatReq           `json:"pending_lead,omitempty"`

	ID             string            `json:"id"`
	Title          string            `json:"title"`
	Mode           string            `json:"mode"`
	Worktree       string            `json:"worktree,omitempty"`
	UpdatedAt      time.Time         `json:"updated_at"`
	CLISessions    map[string]string `json:"cli_sessions,omitempty"`
	ClearedTurnIdx map[string]int    `json:"cleared_turn_idx,omitempty"`
	ResetMarkers   map[string][]int  `json:"reset_markers,omitempty"`
	ClearSeq       map[string]uint64 `json:"clear_seq,omitempty"`
	Lifecycle      *threadLifecycle  `json:"lifecycle,omitempty"`
	Turns          []threadTurn      `json:"turns"`
}

type threadSummary struct {
	SeatStates map[string]string `json:"seat_states,omitempty"`
	ID         string            `json:"id"`
	Title      string            `json:"title"`
	Mode       string            `json:"mode"`
	TurnCount  int               `json:"turn_count"`
	UpdatedAt  time.Time         `json:"updated_at"`
	LastGrade  string            `json:"last_grade,omitempty"`
	Converged  bool              `json:"converged"`
}

func (s *studioState) saveThreadsLocked() {
	_ = s.saveThreadsCandidateLocked(s.threads)
}

func (s *studioState) saveThreadsCandidateLocked(next []*studioThread) error {
	return s.saveThreadsCandidateLockedWithTarget(next, "", "")
}

func (s *studioState) saveThreadsCandidateLockedWithTarget(next []*studioThread, keepThreadID, keepRunID string) error {
	if s.threadsUnavailable {
		return errors.New("thread snapshot unavailable")
	}
	candidate := append([]*studioThread(nil), next...)
	for len(candidate) > 50 {
		trimmed, ok := evictOldestOtherThread(candidate, keepThreadID)
		if !ok {
			return errors.New("thread capacity reserved for outstanding consensus")
		}
		candidate = trimmed
	}
	if !verifyTargetRetainedInThreads(candidate, keepThreadID, keepRunID) {
		return errors.New("updated target thread or turn was not retained")
	}
	path := s.threadsPath()
	if path == "" {
		s.threads = candidate
		return nil
	}
	if info, err := os.Lstat(path); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return errors.New("threads storage target is not a regular file")
	}
	const maxThreadsBytes = 12 << 20
	writeView := candidate
	raw, err := marshalThreadsNoEscape(writeView)
	if err != nil {
		return err
	}
	for len(raw) > maxThreadsBytes && len(candidate) > 0 {
		last := candidate[len(candidate)-1]
		if len(candidate) > 1 {
			trimmed, ok := evictOldestOtherThread(candidate, keepThreadID)
			if !ok {
				return errors.New("target thread exceeds maximum storage capacity")
			}
			candidate = trimmed
			writeView = candidate
		} else if len(last.Turns) > 1 {
			thCopy, ok := evictOldestOtherTurn(last, keepRunID)
			if !ok {
				return errors.New("target turn exceeds maximum storage capacity")
			}
			candidate[0] = thCopy
			writeView = candidate
		} else {
			fitted := false
			for capBytes := 256 << 10; capBytes >= 4096; capBytes /= 2 {
				capped := cloneAndCapSingleTurnThreads(candidate, capBytes)
				raw, err = marshalThreadsNoEscape(capped)
				if err == nil && len(raw) <= maxThreadsBytes {
					writeView = capped
					fitted = true
					break
				}
			}
			if !fitted {
				return errors.New("turn exceeds maximum storage capacity")
			}
			break
		}
		raw, err = marshalThreadsNoEscape(writeView)
		if err != nil {
			return err
		}
	}
	if !verifyTargetRetainedInThreads(writeView, keepThreadID, keepRunID) {
		return errors.New("updated target thread or turn exceeds storage budget")
	}
	tmp, err := os.CreateTemp(s.stateDir, ".threads-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	s.threads = writeView
	return nil
}

func (s *studioState) upsertTurn(threadID, mode string, turn threadTurn) *studioThread {
	return s.upsertTurnWithWorktree(threadID, mode, "", turn)
}

func (s *studioState) upsertTurnWithWorktree(threadID, mode, worktree string, turn threadTurn) *studioThread {
	return s.upsertTurnWithClearSnapshot(threadID, mode, worktree, turn, s.snapshotClearSeqs(threadID))
}

func (s *studioState) upsertTurnWithClearSnapshot(threadID, mode, worktree string, turn threadTurn, startClearSeq map[string]uint64) *studioThread {
	// Synchronous callers may omit the stamp when constructing a turn.
	turn.Seats = append([]threadSeatTurn(nil), turn.Seats...)
	for i := range turn.Seats {
		if turn.Seats[i].ClearEpoch == 0 {
			turn.Seats[i].ClearEpoch = startClearSeq[turn.Seats[i].Role]
		}
	}
	th, _ := s.tryUpsertTurnWithClearSnapshot(threadID, mode, worktree, turn, startClearSeq)
	return th
}

func (s *studioState) tryUpsertTurnWithClearSnapshot(threadID, mode, worktree string, turn threadTurn, startClearSeq map[string]uint64) (*studioThread, error) {
	if err := s.auditCLIRefusals(turn.RunID, "draft", turn.Seats); err != nil {
		return &studioThread{ID: threadID}, err
	}
	turn.Prompt = s.scrubLocalText(turn.Prompt)
	worktree = storedWorktree(worktree)
	turn.Worktree = storedWorktree(cmp.Or(turn.Worktree, worktree))
	turn.Seats = append([]threadSeatTurn(nil), turn.Seats...)
	for i := range turn.Seats {
		turn.Seats[i] = s.sanitizeSeatTurn(turn.Seats[i])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Zero is a real epoch. Never restamp an incoming result. A peer
	// child takes its own snapshot when it acquires the seat.
	stale := false
	for _, seat := range turn.Seats {
		if seat.ClearEpoch != s.currentClearSeqLocked(threadID, seat.Role) ||
			(seat.Prompt == "" && seat.ClearEpoch != startClearSeq[seat.Role]) {
			stale = true
			break
		}
	}
	now := time.Now().UTC()
	for i, orig := range s.threads {
		if orig.ID == threadID {
			thCopy := *orig
			thCopy.Turns = append(append([]threadTurn(nil), orig.Turns...), turn)
			thCopy.ClearSeq = maps.Clone(orig.ClearSeq)
			s.syncThreadClearSeqLocked(&thCopy)
			if stale {
				// As on save failure, return a detached view of the attempted
				// turn for scrollback. No ledger, swap or thread is published.
				return cloneSwapThread(&thCopy), errStaleClearEpoch
			}
			if len(orig.Turns) == 0 && orig.Title == "" {
				thCopy.Title = truncateTitle(turn.Prompt)
			}
			if err := s.recordSoloReply(&thCopy, mode, turn); err != nil {
				return cloneSwapThread(orig), err
			}
			acknowledgeSwaps(&thCopy, turn)
			thCopy.UpdatedAt = now
			if mode != "" {
				thCopy.Mode = mode
			}
			if worktree != "" {
				thCopy.Worktree = worktree
			}
			next := promoteThreadToFront(s.threads, i, &thCopy)
			saveErr := s.saveThreadsCandidateLockedWithTarget(next, orig.ID, turn.RunID)
			if saveErr == nil {
				if committed := s.findThreadLocked(orig.ID); committed != nil {
					return cloneSwapThread(committed), nil
				}
			}
			return cloneSwapThread(&thCopy), saveErr
		}
	}
	if stale {
		return &studioThread{ID: threadID}, errStaleClearEpoch
	}
	id := threadID
	if id == "" {
		id = "th-" + rand.Text()[:12]
	}
	th := &studioThread{
		ID:          id,
		Title:       truncateTitle(turn.Prompt),
		Mode:        mode,
		Worktree:    worktree,
		UpdatedAt:   now,
		CLISessions: make(map[string]string),
		Turns:       []threadTurn{turn},
	}
	if err := s.recordSoloReply(th, mode, turn); err != nil {
		return th, err
	}
	s.syncThreadClearSeqLocked(th)
	claimedKeys := s.stagePendingSessionsLocked(th)
	next := append([]*studioThread{th}, s.threads...)
	saveErr := s.saveThreadsCandidateLockedWithTarget(next, th.ID, turn.RunID)
	if saveErr == nil {
		for _, k := range claimedKeys {
			delete(s.pendingSessions, k)
		}
		if committed := s.findThreadLocked(th.ID); committed != nil {
			return cloneSwapThread(committed), nil
		}
	}
	return cloneSwapThread(th), saveErr
}

func (s *studioState) stagePendingSessionsLocked(th *studioThread) []string {
	prefix := th.ID + "|"
	var keys []string
	for k, v := range s.pendingSessions {
		if strings.HasPrefix(k, prefix) {
			th.CLISessions[strings.TrimPrefix(k, prefix)] = v
			keys = append(keys, k)
		}
	}
	return keys
}

func (s *studioState) setCritiques(threadID, runID string, critiques []threadSeatTurn) error {
	if err := s.auditCLIRefusals(runID, "cross_exam", critiques); err != nil {
		return err
	}
	clean := make([]threadSeatTurn, len(critiques))
	for i := range critiques {
		clean[i] = s.sanitizeSeatTurn(critiques[i])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateTurnAndSaveLocked(threadID, runID, func(t *threadTurn) bool {
		t.Critiques = clean
		stampReviewGaps(&t.Gaps, "", "", "", nil, clean)
		t.Truncated = t.Truncated || t.Gaps.blocksAccept()
		return true
	})
}

func (s *studioState) appendEnvelope(threadID, runID string, env protocol.Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.updateTurnAndSaveLocked(threadID, runID, func(t *threadTurn) bool {
		if len(t.Envelopes) >= 120 {
			return false
		}
		t.Envelopes = append(append([]protocol.Envelope(nil), t.Envelopes...), env)
		return true
	})
}

func (s *studioState) setVotes(threadID, runID string, votes []seatVoteRecord) error {
	votesCopy := append([]seatVoteRecord(nil), votes...)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateTurnAndSaveLocked(threadID, runID, func(t *threadTurn) bool {
		t.Votes = votesCopy
		t.Converged = ledgerCloseError(s.findThreadLocked(threadID)) == nil && verifyTurnVotesAndSynthesis(*t, s.stateDir)
		return true
	})
}

var errStaleClearEpoch = errors.New("seat clear epoch changed")

func (s *studioState) clearSeatContext(threadID, role string) threadLifecycle {
	lc, _, _ := s.tryClearSeatContext(threadID, role)
	return lc
}

func (s *studioState) tryClearSeatContext(threadID, role string) (threadLifecycle, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nextSeq := uint64(0)
	if threadID != "" {
		nextSeq = s.currentClearSeqLocked(threadID, role) + 1
		if nextSeq == 0 {
			return *newDefaultLifecycle(), 0, errStaleClearEpoch
		}
	}
	clearEphemeralLocked := func() {
		if threadID == "" {
			return
		}
		if s.threadClearSeq == nil {
			s.threadClearSeq = make(map[string]map[string]uint64)
		}
		if s.threadClearSeq[threadID] == nil {
			s.threadClearSeq[threadID] = make(map[string]uint64)
		}
		if nextSeq > s.threadClearSeq[threadID][role] {
			s.threadClearSeq[threadID][role] = nextSeq
		}
		delete(s.swapBriefs, threadID+"|"+role)
		for k := range s.pendingSessions {
			if pendingRoleSession(k, threadID, role) {
				delete(s.pendingSessions, k)
			}
		}
	}
	// A pre-minted ID can be cleared before its first turn. Persist its
	// epoch in the same atomic snapshot, without publishing on failure.
	candidate := s.threads
	var claimedKeys []string
	if threadID != "" && s.findThreadLocked(threadID) == nil {
		th := &studioThread{ID: threadID, UpdatedAt: time.Now().UTC(), Turns: []threadTurn{}, CLISessions: make(map[string]string)}
		claimedKeys = s.stagePendingSessionsLocked(th)
		s.syncThreadClearSeqLocked(th)
		candidate = append([]*studioThread{th}, s.threads...)
	}
	for idx, orig := range candidate {
		if orig.ID != threadID {
			continue
		}
		thCopy := *orig
		thCopy.CLISessions = maps.Clone(orig.CLISessions)
		thCopy.ClearedTurnIdx = maps.Clone(orig.ClearedTurnIdx)
		thCopy.ResetMarkers = cloneResetMarkers(orig.ResetMarkers)
		thCopy.ClearSeq = maps.Clone(orig.ClearSeq)
		thCopy.Lifecycle = cloneLifecycle(orig.Lifecycle)
		dropPendingSwap(&thCopy, role)
		clearRoleSessionsLocked(&thCopy, role)
		turnCount := len(thCopy.Turns)
		appendResetMarker(&thCopy, role, turnCount)
		if thCopy.ClearedTurnIdx == nil {
			thCopy.ClearedTurnIdx = make(map[string]int)
		}
		thCopy.ClearedTurnIdx[role] = turnCount
		if thCopy.ClearSeq == nil {
			thCopy.ClearSeq = make(map[string]uint64)
		}
		thCopy.ClearSeq[role] = nextSeq
		if thCopy.Lifecycle == nil {
			thCopy.Lifecycle = newDefaultLifecycle()
		}
		if thCopy.Lifecycle.HandoffCleared == nil {
			thCopy.Lifecycle.HandoffCleared = make(map[string]bool)
		}
		thCopy.Lifecycle.HandoffCleared[role] = true
		if thCopy.Lifecycle.ClaudeLastActive != nil {
			delete(thCopy.Lifecycle.ClaudeLastActive, role)
		}
		thCopy.Lifecycle.ClaudeLastActiveUnix = maxClaudeActiveUnix(thCopy.Lifecycle.ClaudeLastActive)
		switch role {
		case "lead":
			thCopy.Lifecycle.LeadTokens = 0
			thCopy.Lifecycle.LeadPct = 0
			thCopy.Lifecycle.CompactedBrief = ""
			thCopy.Lifecycle.CompactedSHA16 = ""
		case "deputy_a", "deputy_b", "blade":
			resetRoleOnCloseLocked(&thCopy, thCopy.Lifecycle, role)
		}
		setLifecycleSeatUsageSource(thCopy.Lifecycle, role, usageSourceUnknown)
		thCopy.Lifecycle.LastEvent = role + " single-seat soft-clear (/clear; scrollback kept, distinct from Web full-thread /new and Terminal Codex /new)"
		next := append([]*studioThread(nil), candidate...)
		next[idx] = &thCopy
		if err := s.saveThreadsCandidateLockedWithTarget(next, orig.ID, ""); err != nil {
			return *newDefaultLifecycle(), 0, err
		}
		for _, k := range claimedKeys {
			delete(s.pendingSessions, k)
		}
		clearEphemeralLocked()
		actualLC, actualIdx := s.committedClearResultLocked(orig.ID, role, turnCount, *cloneLifecycle(thCopy.Lifecycle))
		return actualLC, actualIdx, nil
	}
	clearEphemeralLocked()
	return *newDefaultLifecycle(), 0, nil
}

func (s *studioState) getThread(id string) *studioThread {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, th := range s.threads {
		if th.ID == id {
			return cloneSwapThread(th)
		}
	}
	return nil
}
