package main

import (
	"crypto/rand"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type threadSeatTurn struct {
	Role      string `json:"role"`
	Route     string `json:"route"`
	Label     string `json:"label"`
	Model     string `json:"model"`
	Effort    string `json:"effort,omitempty"`
	Provider  string `json:"provider"`
	Status    string `json:"status"` // "done" | "error" | "stopped"
	Reasoning string `json:"reasoning,omitempty"`
	Output    string `json:"output"`
	Error     string `json:"error,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms"`
	Tokens    int    `json:"tokens,omitempty"`
}

type threadTurn struct {
	ID             string              `json:"turn_id"`
	RunID          string              `json:"run_id"`
	Prompt         string              `json:"prompt"`
	Files          []string            `json:"files,omitempty"`
	Redacted       bool                `json:"redacted"`
	Mode           string              `json:"mode"`
	Pipeline       string              `json:"pipeline,omitempty"`
	Grade          string              `json:"independence_grade"`
	CreatedAt      time.Time           `json:"created_at"`
	Seats          []threadSeatTurn    `json:"seats"`
	Critiques      []threadSeatTurn    `json:"critiques,omitempty"`
	Synthesis      string              `json:"synthesis,omitempty"`
	SynthesisSHA16 string              `json:"synthesis_sha256_16,omitempty"`
	Votes          []seatVoteRecord    `json:"votes,omitempty"`
	Envelopes      []protocol.Envelope `json:"envelopes,omitempty"`
	Sealed         bool                `json:"sealed"`
	PackID         string              `json:"pack_id,omitempty"`
}

type studioThread struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Mode        string            `json:"mode"`
	Worktree    string            `json:"worktree,omitempty"`
	UpdatedAt   time.Time         `json:"updated_at"`
	CLISessions map[string]string `json:"cli_sessions,omitempty"`
	Lifecycle   *threadLifecycle  `json:"lifecycle,omitempty"`
	Turns       []threadTurn      `json:"turns"`
}

type threadSummary struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Mode      string    `json:"mode"`
	TurnCount int       `json:"turn_count"`
	UpdatedAt time.Time `json:"updated_at"`
	LastGrade string    `json:"last_grade,omitempty"`
	Converged bool      `json:"converged"`
}

func truncateTitle(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) > 36 {
		return string(r[:36]) + "…"
	}
	if len(r) == 0 {
		return "New Session"
	}
	return s
}

func (s *studioState) sanitizeSeatTurn(st threadSeatTurn) threadSeatTurn {
	st.Output = s.scrubLocalText(st.Output)
	st.Reasoning = s.scrubLocalText(st.Reasoning)
	st.Error = s.scrubLocalText(st.Error)
	return st
}

func (s *studioState) threadsPath() string {
	if s.stateDir == "" {
		return ""
	}
	return filepath.Join(s.stateDir, "threads.json")
}

func (s *studioState) loadThreadsFromDisk() {
	path := s.threadsPath()
	if path == "" {
		return
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 16<<20 {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 16<<20))
	if err != nil {
		return
	}
	var loaded []*studioThread
	if json.Unmarshal(raw, &loaded) == nil && len(loaded) > 0 {
		if len(loaded) > 50 {
			loaded = loaded[:50]
		}
		s.threads = loaded
	}
}

func (s *studioState) saveThreadsLocked() {
	path := s.threadsPath()
	if path == "" {
		return
	}
	if info, err := os.Lstat(path); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return
	}
	raw, err := json.Marshal(s.threads)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(s.stateDir, ".threads-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0600); err != nil {
		cleanup()
		return
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	_ = os.Rename(tmpName, path)
}

func (s *studioState) upsertTurn(threadID, mode string, turn threadTurn) *studioThread {
	return s.upsertTurnWithWorktree(threadID, mode, "", turn)
}

func (s *studioState) upsertTurnWithWorktree(threadID, mode, worktree string, turn threadTurn) *studioThread {
	turn.Prompt = s.scrubLocalText(turn.Prompt)
	for i := range turn.Seats {
		turn.Seats[i] = s.sanitizeSeatTurn(turn.Seats[i])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for i, th := range s.threads {
		if th.ID == threadID {
			th.Turns = append(th.Turns, turn)
			th.UpdatedAt = now
			if mode != "" {
				th.Mode = mode
			}
			if worktree != "" {
				th.Worktree = worktree
			}
			if i > 0 {
				copy(s.threads[1:i+1], s.threads[0:i])
				s.threads[0] = th
			}
			s.saveThreadsLocked()
			cp := *th
			return &cp
		}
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
	prefix := id + "|"
	for k, v := range s.pendingSessions {
		if strings.HasPrefix(k, prefix) {
			th.CLISessions[strings.TrimPrefix(k, prefix)] = v
			delete(s.pendingSessions, k)
		}
	}
	s.threads = append([]*studioThread{th}, s.threads...)
	if len(s.threads) > 50 {
		s.threads = s.threads[:50]
	}
	s.saveThreadsLocked()
	cp := *th
	return &cp
}

func (s *studioState) setCritiques(threadID, runID string, critiques []threadSeatTurn) {
	for i := range critiques {
		critiques[i] = s.sanitizeSeatTurn(critiques[i])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, th := range s.threads {
		if th.ID != threadID {
			continue
		}
		for i := range th.Turns {
			if th.Turns[i].RunID == runID {
				th.Turns[i].Critiques = critiques
				th.UpdatedAt = time.Now().UTC()
				s.saveThreadsLocked()
				return
			}
		}
	}
}

func (s *studioState) setSynthesis(threadID, runID, text string) {
	clean := s.scrubText(text)
	sha16, _ := sealCaliberASynthesis(runID, clean)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, th := range s.threads {
		if th.ID != threadID {
			continue
		}
		for i := range th.Turns {
			if th.Turns[i].RunID == runID {
				th.Turns[i].Synthesis = clean
				th.Turns[i].SynthesisSHA16 = sha16
				th.UpdatedAt = time.Now().UTC()
				s.saveThreadsLocked()
				return
			}
		}
	}
}

func (s *studioState) appendEnvelope(threadID, runID string, env protocol.Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, th := range s.threads {
		if threadID != "" && th.ID != threadID {
			continue
		}
		for i := len(th.Turns) - 1; i >= 0; i-- {
			if runID == "" || th.Turns[i].RunID == runID {
				if len(th.Turns[i].Envelopes) < 120 {
					th.Turns[i].Envelopes = append(th.Turns[i].Envelopes, env)
					s.saveThreadsLocked()
				}
				return
			}
		}
	}
}

func (s *studioState) setVotes(threadID, runID string, votes []seatVoteRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, th := range s.threads {
		if th.ID != threadID {
			continue
		}
		for i := range th.Turns {
			if th.Turns[i].RunID == runID {
				th.Turns[i].Votes = votes
				th.UpdatedAt = time.Now().UTC()
				s.saveThreadsLocked()
				return
			}
		}
	}
}

func cliSessionSlot(role, route, permission string) string {
	perm := "ro"
	if permission == "workspace" {
		perm = "ws"
	}
	return role + "|" + route + "|" + perm
}

func (s *studioState) getCLISession(threadID, role, route, permission string) string {
	if threadID == "" {
		return ""
	}
	slot := cliSessionSlot(role, route, permission)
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

func (s *studioState) setCLISession(threadID, role, route, permission, sid string) {
	if threadID == "" || role == "" || route == "" || sid == "" {
		return
	}
	slot := cliSessionSlot(role, route, permission)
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
	if len(s.pendingSessions) < 256 {
		s.pendingSessions[threadID+"|"+slot] = sid
	}
}

func (s *studioState) clearSeatContext(threadID, role string) threadLifecycle {
	s.mu.Lock()
	defer s.mu.Unlock()
	if threadID != "" {
		for k := range s.pendingSessions {
			if strings.HasPrefix(k, threadID+"|"+role+"|") {
				delete(s.pendingSessions, k)
			}
		}
	}
	for _, th := range s.threads {
		if th.ID == threadID {
			clearRoleSessionsLocked(th, role)
			if th.Lifecycle == nil {
				th.Lifecycle = newDefaultLifecycle()
			}
			switch role {
			case "lead":
				th.Lifecycle.LeadTokens = 0
				th.Lifecycle.LeadPct = 0
			case "deputy_a":
				th.Lifecycle.DeputyATokens = 0
				th.Lifecycle.DeputyAMult = 1.0
				th.Lifecycle.DeputyAClears++
			case "deputy_b":
				th.Lifecycle.DeputyBTokens = 0
				th.Lifecycle.DeputyBMult = 1.0
				th.Lifecycle.DeputyBClears++
			}
			th.Lifecycle.LastEvent = role + " manual clear (/clear)"
			s.saveThreadsLocked()
			return *cloneLifecycle(th.Lifecycle)
		}
	}
	return *newDefaultLifecycle()
}

func (s *studioState) listThreads() []threadSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]threadSummary, 0, len(s.threads))
	for _, th := range s.threads {
		grade := ""
		converged := false
		if len(th.Turns) > 0 {
			last := th.Turns[len(th.Turns)-1]
			grade = last.Grade
			converged = last.Synthesis != ""
		}
		out = append(out, threadSummary{
			ID:        th.ID,
			Title:     th.Title,
			Mode:      th.Mode,
			TurnCount: len(th.Turns),
			UpdatedAt: th.UpdatedAt,
			LastGrade: grade,
			Converged: converged,
		})
	}
	return out
}

func (s *studioState) getThread(id string) *studioThread {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, th := range s.threads {
		if th.ID == id {
			cp := *th
			cp.CLISessions = maps.Clone(th.CLISessions)
			cp.Lifecycle = cloneLifecycle(th.Lifecycle)
			cp.Turns = make([]threadTurn, len(th.Turns))
			for i, t := range th.Turns {
				t.Seats = append([]threadSeatTurn(nil), t.Seats...)
				t.Critiques = append([]threadSeatTurn(nil), t.Critiques...)
				t.Votes = append([]seatVoteRecord(nil), t.Votes...)
				t.Envelopes = append([]protocol.Envelope(nil), t.Envelopes...)
				t.Files = append([]string(nil), t.Files...)
				cp.Turns[i] = t
			}
			return &cp
		}
	}
	return nil
}

func (s *studioState) deleteThread(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, th := range s.threads {
		if th.ID == id {
			s.threads = append(s.threads[:i], s.threads[i+1:]...)
			s.saveThreadsLocked()
			return true
		}
	}
	return false
}

func (a *webApp) serveThreads(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, map[string]any{"threads": a.studio.listThreads()})
}

func (a *webApp) serveThreadGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	th := a.studio.getThread(id)
	if th == nil {
		http.Error(w, "thread not found", 404)
		return
	}
	jsonReply(w, th)
}

func (a *webApp) serveThreadDelete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &in) || in.ID == "" {
		return
	}
	a.studio.deleteThread(in.ID)
	jsonReply(w, map[string]any{"ok": true, "threads": a.studio.listThreads()})
}
