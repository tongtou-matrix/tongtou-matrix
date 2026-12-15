package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var validSeatRoleSet = map[string]bool{
	"lead":     true,
	"deputy_a": true,
	"deputy_b": true,
	"blade":    true,
}

func validateSeatReqs(seats []streamSeatReq, disallowDupes bool) error {
	seen := make(map[string]bool, len(seats))
	for _, st := range seats {
		if !validSeatRoleSet[st.Role] {
			return fmt.Errorf("invalid seat role %q", st.Role)
		}
		if disallowDupes && seen[st.Role] {
			return fmt.Errorf("duplicate seat role %q", st.Role)
		}
		seen[st.Role] = true
	}
	return nil
}

func normalizeWorktreeLockKey(dir string) string {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	return clean
}

func (s *studioState) registerSeatCancel(cancelKey, role string, cancel context.CancelFunc) {
	if cancelKey == "" || role == "" {
		return
	}
	s.runMu.Lock()
	s.seatCancels[cancelKey+":"+role] = cancel
	s.runMu.Unlock()
}

func (s *studioState) clearSeatCancel(cancelKey, role string) bool {
	if cancelKey == "" || role == "" {
		return true
	}
	s.runMu.Lock()
	_, active := s.seatCancels[cancelKey+":"+role]
	delete(s.seatCancels, cancelKey+":"+role)
	s.runMu.Unlock()
	return active
}

func (s *studioState) cancelSeat(runID, role string) bool {
	return s.cancelSeatExec(runID, role, "")
}

func (s *studioState) cancelSeatExec(runID, role, execID string) bool {
	if role == "" || (runID == "" && execID == "") {
		return false
	}
	suffix := ":" + role
	var fns []context.CancelFunc
	s.runMu.Lock()
	if execID != "" {
		if fn, ok := s.seatCancels[execID+suffix]; ok {
			delete(s.seatCancels, execID+suffix)
			if fn != nil {
				fns = append(fns, fn)
			}
		}
	} else {
		prefix := runID + ":"
		if fn, ok := s.seatCancels[runID+suffix]; ok {
			delete(s.seatCancels, runID+suffix)
			if fn != nil {
				fns = append(fns, fn)
			}
		}
		for k, fn := range s.seatCancels {
			if strings.HasPrefix(k, prefix) && strings.HasSuffix(k, suffix) {
				delete(s.seatCancels, k)
				if fn != nil {
					fns = append(fns, fn)
				}
			}
		}
	}
	s.runMu.Unlock()
	for _, fn := range fns {
		fn()
	}
	return len(fns) > 0
}

func (s *studioState) tryAcquireSeatRun(threadID, role, ownerID string) bool {
	if threadID == "" || role == "" || ownerID == "" {
		return false
	}
	key := threadID + "|" + role
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if cur := s.busySeats[key]; cur != "" && cur != ownerID {
		return false
	}
	s.busySeats[key] = ownerID
	return true
}

func (s *studioState) releaseSeatRun(threadID, role, ownerID string) {
	if threadID == "" || role == "" || ownerID == "" {
		return
	}
	key := threadID + "|" + role
	s.runMu.Lock()
	if s.busySeats[key] == ownerID {
		delete(s.busySeats, key)
	}
	s.runMu.Unlock()
}

func (s *studioState) isSeatBusy(threadID, role string) bool {
	if threadID == "" || role == "" {
		return false
	}
	s.runMu.RLock()
	busy := s.busySeats[threadID+"|"+role] != ""
	s.runMu.RUnlock()
	return busy
}

func (s *studioState) tryAcquireWorktreeWrite(workDir, ownerID string) bool {
	if strings.TrimSpace(workDir) == "" || ownerID == "" {
		return false
	}
	norm := normalizeWorktreeLockKey(workDir)
	s.runMu.Lock()
	defer s.runMu.Unlock()
	for activeDir, curOwner := range s.busyWorktrees {
		if curOwner == "" || curOwner == ownerID {
			continue
		}
		if activeDir == norm || withinDir(norm, activeDir) || withinDir(activeDir, norm) {
			return false
		}
	}
	s.busyWorktrees[norm] = ownerID
	return true
}

func (s *studioState) releaseWorktreeWrite(workDir, ownerID string) {
	if strings.TrimSpace(workDir) == "" || ownerID == "" {
		return
	}
	norm := normalizeWorktreeLockKey(workDir)
	s.runMu.Lock()
	if s.busyWorktrees[norm] == ownerID {
		delete(s.busyWorktrees, norm)
	}
	s.runMu.Unlock()
}

func cliSessionSlot(role, route, permission string) string {
	perm := "ro"
	if permission == "workspace" {
		perm = "ws"
	}
	return role + "|" + route + "|" + perm + "|v2"
}

func cliSessionSlotForWorkDir(workDir, role, route, permission string) string {
	base := cliSessionSlot(role, route, permission)
	if clean := strings.TrimSpace(workDir); clean != "" {
		return base + "|" + digestHex([]byte(normalizeWorktreeLockKey(clean)))[:8]
	}
	return base
}

func (s *studioState) getCLISessionForWorkDir(threadID, workDir, role, route, permission string) string {
	if threadID == "" {
		return ""
	}
	slot := cliSessionSlotForWorkDir(workDir, role, route, permission)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, th := range s.threads {
		if th.ID == threadID && th.CLISessions != nil {
			if v := th.CLISessions[slot]; v != "" {
				return v
			}
		}
	}
	return s.pendingSessions[threadID+"|"+slot]
}

func (s *studioState) setCLISessionForWorkDir(threadID, workDir, role, route, permission, sid string) {
	if threadID == "" || role == "" || route == "" || sid == "" {
		return
	}
	slot := cliSessionSlotForWorkDir(workDir, role, route, permission)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, th := range s.threads {
		if th.ID == threadID {
			if th.CLISessions == nil {
				th.CLISessions = make(map[string]string)
			}
			if th.CLISessions[slot] != sid {
				th.CLISessions[slot] = sid
				s.saveThreadsLocked()
			}
			return
		}
	}
	if len(s.pendingSessions) >= 256 {
		for k := range s.pendingSessions {
			delete(s.pendingSessions, k)
			break
		}
	}
	s.pendingSessions[threadID+"|"+slot] = sid
}

func (s *studioState) getCLISession(threadID, role, route, permission string) string {
	return s.getCLISessionForWorkDir(threadID, "", role, route, permission)
}

func (s *studioState) setCLISession(threadID, role, route, permission, sid string) {
	s.setCLISessionForWorkDir(threadID, "", role, route, permission, sid)
}

var errThreadBusy = errors.New("thread has active runs in progress; stop them before deleting or clearing")

func (s *studioState) initThreadSteps(threadID, workDir, prompt string, steps []taskStepItem) (*studioThread, threadLifecycle) {
	th, lc, _ := s.tryInitThreadSteps(threadID, workDir, prompt, steps)
	return th, lc
}

func (s *studioState) tryInitThreadSteps(threadID, workDir, prompt string, steps []taskStepItem) (*studioThread, threadLifecycle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for i, orig := range s.threads {
		if orig.ID == threadID {
			thCopy := *orig
			thCopy.Lifecycle = cloneLifecycle(orig.Lifecycle)
			if thCopy.Lifecycle == nil {
				thCopy.Lifecycle = newDefaultLifecycle()
			}
			if workDir != "" {
				thCopy.Worktree = workDir
			}
			thCopy.Lifecycle.Steps = steps
			thCopy.Lifecycle.ActiveStep = 1
			thCopy.Lifecycle.LastEvent = fmt.Sprintf("decomposed into %d sequential steps", len(steps))
			thCopy.UpdatedAt = now
			next := promoteThreadToFront(s.threads, i, &thCopy)
			if err := s.saveThreadsCandidateLockedWithTarget(next, orig.ID, ""); err != nil {
				return nil, threadLifecycle{}, err
			}
			thCopy.CLISessions = maps.Clone(orig.CLISessions)
			thCopy.ClearedTurnIdx = maps.Clone(orig.ClearedTurnIdx)
			thCopy.ResetMarkers = cloneResetMarkers(orig.ResetMarkers)
			thCopy.ClearSeq = maps.Clone(orig.ClearSeq)
			return &thCopy, *cloneLifecycle(thCopy.Lifecycle), nil
		}
	}
	id := threadID
	if id == "" {
		id = "th-" + rand.Text()[:12]
	}
	lc := newDefaultLifecycle()
	lc.Steps = steps
	lc.ActiveStep = 1
	lc.LastEvent = fmt.Sprintf("decomposed into %d sequential steps", len(steps))
	th := &studioThread{
		ID:          id,
		Title:       truncateTitle(prompt),
		Mode:        "trio",
		Worktree:    workDir,
		UpdatedAt:   now,
		CLISessions: make(map[string]string),
		Lifecycle:   lc,
		Turns:       []threadTurn{},
	}
	next := append([]*studioThread{th}, s.threads...)
	if err := s.saveThreadsCandidateLockedWithTarget(next, th.ID, ""); err != nil {
		return nil, threadLifecycle{}, err
	}
	cp := *th
	cp.CLISessions = maps.Clone(th.CLISessions)
	cp.ClearedTurnIdx = maps.Clone(th.ClearedTurnIdx)
	cp.ResetMarkers = cloneResetMarkers(th.ResetMarkers)
	cp.ClearSeq = maps.Clone(th.ClearSeq)
	return &cp, *cloneLifecycle(lc), nil
}

func (s *studioState) seatClearSeq(threadID, role string) uint64 {
	if threadID == "" || role == "" {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m := s.threadClearSeq[threadID]; m != nil && m[role] > 0 {
		return m[role]
	}
	for _, th := range s.threads {
		if th.ID == threadID && th.ClearSeq != nil {
			return th.ClearSeq[role]
		}
	}
	return 0
}

func (s *studioState) snapshotClearSeqs(threadID string) map[string]uint64 {
	if threadID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]uint64)
	for _, th := range s.threads {
		if th.ID == threadID {
			for k, v := range th.ClearSeq {
				out[k] = v
			}
			break
		}
	}
	for k, v := range s.threadClearSeq[threadID] {
		if v > out[k] {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return map[string]uint64{}
	}
	return out
}

func (s *studioState) currentClearSeqLocked(threadID, role string) uint64 {
	var cur uint64
	if threadID == "" || role == "" {
		return 0
	}
	for _, th := range s.threads {
		if th.ID == threadID && th.ClearSeq != nil && th.ClearSeq[role] > cur {
			cur = th.ClearSeq[role]
		}
	}
	if mem := s.threadClearSeq[threadID]; mem != nil && mem[role] > cur {
		cur = mem[role]
	}
	return cur
}

func (s *studioState) bumpClearSeqLocked(threadID, role string) uint64 {
	if s.threadClearSeq == nil {
		s.threadClearSeq = make(map[string]map[string]uint64)
	}
	if s.threadClearSeq[threadID] == nil {
		s.threadClearSeq[threadID] = make(map[string]uint64)
	}
	for _, th := range s.threads {
		if th.ID == threadID && th.ClearSeq != nil && th.ClearSeq[role] > s.threadClearSeq[threadID][role] {
			s.threadClearSeq[threadID][role] = th.ClearSeq[role]
		}
	}
	s.threadClearSeq[threadID][role]++
	return s.threadClearSeq[threadID][role]
}

func (s *studioState) syncThreadClearSeqLocked(th *studioThread) {
	if th == nil {
		return
	}
	if mem := s.threadClearSeq[th.ID]; len(mem) > 0 {
		if th.ClearSeq == nil {
			th.ClearSeq = make(map[string]uint64)
		}
		for r, seq := range mem {
			if seq > th.ClearSeq[r] {
				th.ClearSeq[r] = seq
			}
		}
	}
}

func (s *studioState) setTurnPackID(runID, packID string) {
	if runID == "" || packID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, th := range s.threads {
		for i := range th.Turns {
			if th.Turns[i].RunID == runID {
				th.Turns[i].PackID = packID
				th.Turns[i].Sealed = true
				s.saveThreadsLocked()
				return
			}
		}
	}
}

func (s *studioState) setTurnGrade(threadID, runID, grade string) {
	if threadID == "" || runID == "" || grade == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, th := range s.threads {
		if th.ID != threadID {
			continue
		}
		for i := range th.Turns {
			if th.Turns[i].RunID == runID {
				th.Turns[i].Grade = grade
				s.saveThreadsLocked()
				return
			}
		}
	}
}

func consolidateSeatsByRole(seats []threadSeatTurn) []threadSeatTurn {
	if len(seats) <= 1 {
		return seats
	}
	idxByRole := make(map[string]int, len(seats))
	var out []threadSeatTurn
	for _, st := range seats {
		if st.Role == "" {
			continue
		}
		if idx, exists := idxByRole[st.Role]; exists {
			if st.Output != "" {
				if out[idx].Output != "" {
					out[idx].Output += "\n\n---\n\n" + st.Output
				} else {
					out[idx].Output = st.Output
				}
			}
			if st.Status == "done" {
				out[idx].Status = "done"
			}
		} else {
			idxByRole[st.Role] = len(out)
			out = append(out, st)
		}
	}
	return out
}

func cloneAndCapSingleTurnThreads(threads []*studioThread, maxPerField int) []*studioThread {
	if len(threads) == 0 || maxPerField <= 0 {
		return threads
	}
	thCopy := *threads[0]
	if len(thCopy.Turns) > 0 {
		tCopy := thCopy.Turns[len(thCopy.Turns)-1]
		tCopy.Seats = append([]threadSeatTurn(nil), tCopy.Seats...)
		tCopy.ConvergeSeats = append([]threadSeatTurn(nil), tCopy.ConvergeSeats...)
		tCopy.Critiques = append([]threadSeatTurn(nil), tCopy.Critiques...)
		tCopy.Prompt = truncateUTF8(tCopy.Prompt, maxPerField)
		tCopy.Synthesis = truncateUTF8(tCopy.Synthesis, maxPerField)
		for i := range tCopy.Seats {
			tCopy.Seats[i].Output = truncateUTF8(tCopy.Seats[i].Output, maxPerField)
			tCopy.Seats[i].Reasoning = truncateUTF8(tCopy.Seats[i].Reasoning, maxPerField)
		}
		for i := range tCopy.ConvergeSeats {
			tCopy.ConvergeSeats[i].Output = truncateUTF8(tCopy.ConvergeSeats[i].Output, 64)
			tCopy.ConvergeSeats[i].Reasoning = ""
		}
		for i := range tCopy.Critiques {
			tCopy.Critiques[i].Output = truncateUTF8(tCopy.Critiques[i].Output, maxPerField)
			tCopy.Critiques[i].Reasoning = truncateUTF8(tCopy.Critiques[i].Reasoning, maxPerField)
		}
		if len(tCopy.Envelopes) > 40 {
			tCopy.Envelopes = tCopy.Envelopes[:40:40]
		}
		tCopy.Truncated = true
		thCopy.Turns = []threadTurn{tCopy}
	}
	return []*studioThread{&thCopy}
}
