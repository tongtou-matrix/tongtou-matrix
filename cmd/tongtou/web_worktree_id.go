package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var wtIDPattern = regexp.MustCompile("^[0-9a-f]{16}$")

// IDs are process-scoped selectors, never authorization. Only publish
// paths from server snapshots. Callers still validate the current checkout.
func (s *studioState) rememberWorktree(dir string) string {
	if dir == "" {
		return ""
	}
	dir = storedWorktree(dir)
	id := wtDisplayID(dir)
	actual, _ := s.worktreePaths.LoadOrStore(id, dir)
	if actual != dir {
		return ""
	}
	return id
}

func (s *studioState) lookupWorktree(id string) (string, bool) {
	value, ok := s.worktreePaths.Load(id)
	if !ok {
		return "", false
	}
	return value.(string), true
}

// Non-worktree routes also accept the opaque selector in their existing
// worktree field. An expired ID must never become a relative filesystem path.
func (s *studioState) worktreeRef(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if wtIDPattern.MatchString(raw) {
		return s.lookupWorktree(raw)
	}
	return raw, true
}

func (s *studioState) selectionPath(w http.ResponseWriter, id, raw string) (string, bool) {
	if id == "" {
		return raw, true
	}
	if dir, ok := s.lookupWorktree(id); ok && raw == "" {
		return dir, true
	}
	worktreeError(w, 409, "worktree_identity_changed")
	return "", false
}

func (s *studioState) selectionQuery(w http.ResponseWriter, r *http.Request) (string, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["worktree"])+len(q["path_id"]) > 1 || q.Has("path_id") && q.Get("path_id") == "" {
		worktreeError(w, 400, "invalid_binding")
		return "", false
	}
	return s.selectionPath(w, q.Get("path_id"), q.Get("worktree"))
}
