package main

import "strings"

type sessionGeneration struct{ clear, swap uint64 }

func (s *studioState) sessionGenerationLocked(tid, role string) sessionGeneration {
	return sessionGeneration{s.currentClearSeqLocked(tid, role), s.sessionEpoch[tid+"|"+role]}
}
func pendingRoleSession(key, tid, role string) bool {
	prefix := tid + "|" + role
	return strings.HasPrefix(key, prefix+"|") || strings.HasPrefix(key, prefix+"#peer|")
}

func (s *studioState) bindMeshSession(spec *seatExecSpec) {
	tid, wd, role, route, perm := spec.ThreadID, spec.WorkDir, spec.Role, spec.Route, spec.Permission
	s.mu.RLock()
	gen := s.sessionGenerationLocked(tid, role)
	s.mu.RUnlock()
	if spec.PeerChild {
		role += "#peer"
	}
	if spec.SessionID == "" {
		spec.SessionID = s.getCLISessionForWorkDir(tid, wd, role, route, perm)
		// Only direct roots may promote an existing read-only conversation.
		if spec.SessionID == "" && !spec.PeerChild && perm == "workspace" {
			spec.SessionID = s.getCLISessionForWorkDir(tid, wd, role, route, "read_only")
		}
	}
	// First collaboration resume of a session whose last bound turn was
	// direct chat carries the role rules once. The slot key stays unchanged,
	// so a later direct turn still finds the same CLI session.
	if spec.SessionID != "" && !spec.DirectChat && !spec.PeerChild && s.sessionWasDirect(tid, spec.SessionID) {
		spec.replayRules = true
	}
	if spec.OnSession == nil {
		spec.OnSession = func(id string) { s.setCLISessionForWorkDir(tid, wd, role, route, perm, id, gen) }
	}
	store := spec.OnSession
	direct, peer := spec.DirectChat, spec.PeerChild
	spec.OnSession = func(id string) {
		store(id)
		if !peer {
			s.noteSessionDialogue(tid, id, direct)
		}
	}
	if spec.SessionID != "" && !peer {
		s.noteSessionDialogue(tid, spec.SessionID, direct)
	}
}

func sessionDialogueKey(threadID, sessionID string) string {
	return threadID + "|" + sessionID
}

func (s *studioState) sessionWasDirect(threadID, sessionID string) bool {
	if threadID == "" || sessionID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.directSessions[sessionDialogueKey(threadID, sessionID)]
}

func (s *studioState) noteSessionDialogue(threadID, sessionID string, direct bool) {
	if threadID == "" || sessionID == "" {
		return
	}
	key := sessionDialogueKey(threadID, sessionID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !direct {
		delete(s.directSessions, key)
		return
	}
	if s.directSessions == nil {
		s.directSessions = make(map[string]bool)
	}
	if _, ok := s.directSessions[key]; !ok && len(s.directSessions) >= 256 {
		for old := range s.directSessions {
			delete(s.directSessions, old)
			break
		}
	}
	s.directSessions[key] = true
}

func (s *studioState) sanitizeSeatTurn(st threadSeatTurn) threadSeatTurn {
	st.Prompt = s.scrubLocalText(st.Prompt)
	st.Output = s.scrubLocalText(st.Output)
	st.Reasoning = s.scrubLocalText(st.Reasoning)
	st.Error = s.scrubLocalText(st.Error)
	return st
}

func (s *studioState) setCLISessionForWorkDir(threadID, workDir, role, route, permission, sid string, gen ...sessionGeneration) {
	if threadID == "" || role == "" || route == "" || sid == "" {
		return
	}
	slot := cliSessionSlotForWorkDir(workDir, role, route, permission)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(gen) > 0 && gen[0] != s.sessionGenerationLocked(threadID, strings.TrimSuffix(role, "#peer")) {
		return
	}
	for _, th := range s.threads {
		if th.ID == threadID {
			if th.CLISessions == nil {
				th.CLISessions = make(map[string]string)
			}
			if th.CLISessions[slot] != sid {
				if permission == "workspace" {
					ro := cliSessionSlotForWorkDir(workDir, role, route, "read_only")
					if th.CLISessions[ro] == sid {
						delete(th.CLISessions, ro)
					}
				}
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

func (s *studioState) invalidateSessionCallbacks(tid, role string) {
	if s.sessionEpoch == nil {
		s.sessionEpoch = make(map[string]uint64)
	}
	s.sessionEpoch[tid+"|"+role]++
}

func historyRole(st threadSeatTurn) string {
	if st.Prompt != "" {
		return st.Role + "#peer"
	}
	return st.Role
}
