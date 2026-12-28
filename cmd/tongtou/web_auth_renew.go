package main

import (
	"net/http"
	"strings"
	"time"
)

const webExpiryHeader = "X-Tongtou-Session-Expires"

// Default to passive, including every GET, tab exchange and auth endpoint.
func webBusinessAction(method, path string) bool {
	if method == http.MethodDelete {
		switch path {
		case "/api/worktrees", "/api/v1/worktrees", "/api/v1/models/gateways", "/api/v1/session/keys":
			return true
		}
	}
	if method != http.MethodPost {
		return false
	}
	name, versioned := strings.CutPrefix(path, "/api/v1/")
	if !versioned {
		switch path {
		case "/api/processes/kill", "/api/tests/run", "/api/worktrees", "/api/autonomous",
			"/api/autonomous/kill-all", "/api/studio/pr-reply/draft":
			return true
		}
		return false
	}
	switch name {
	case "stream", "stream/stop", "crossexam", "handoff", "synthesize", "decompose",
		"ledger/pending", "ledger/seat-report", "lifecycle/close-step", "seat/swap",
		"demo/run", "demo/tamper", "redact", "provenance/check", "run/preview", "run/commit", "run/seal",
		"mcp/selfcheck", "pack", "verify", "workspace", "workspace/revert", "worktrees",
		"studio/git/hunk/revert", "studio/editor/open", "studio/pr-reply/draft",
		"models/cli-bind", "models/gateways", "session/keys", "security/panic-wipe", "threads/delete", "threads/clear-seat",
		"transcript/export", "transcript/purge-preview", "transcript/purge", "briefs/preview", "briefs/commit",
		"processes/kill", "tests/run", "autonomous", "autonomous/kill-all", "ollama/confirm":
		return true
	}
	return false
}

// Count the action at request time, only once its handler accepts it. A
// delayed response must neither revive an expired session nor move it back.
func (g *webAuth) renew(w http.ResponseWriter, id webIdentity, sid string, at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	s := g.active(id.session, now)
	if s == nil || s.pages[id.page] == nil || id.life.Err() != nil {
		return
	}
	end := at.Add(webTTL)
	if end.After(s.hardDeadline) {
		end = s.hardDeadline
	}
	if !end.After(s.idleDeadline) {
		return
	}
	s.idleDeadline = end
	remaining := end.Sub(now)
	s.expiry.Reset(remaining)
	cookie := g.cookie(sid)
	cookie.MaxAge = int((remaining + time.Second - 1) / time.Second)
	http.SetCookie(w, cookie)
	w.Header().Set(webExpiryHeader, end.UTC().Format(time.RFC3339Nano))
}

func (g *webAuth) actionResponse(w http.ResponseWriter, id webIdentity, sid string) http.ResponseWriter {
	at := g.now()
	response := &webActionResponse{ResponseWriter: w, renew: func() { g.renew(w, id, sid, at) }}
	if f, ok := w.(http.Flusher); ok {
		return &webActionStream{response, f}
	}
	return response
}

// A successful stream start is a single action. Subsequent writes and
// heartbeat flushes must never keep it alive. Preserve ResponseController.
type webActionResponse struct {
	http.ResponseWriter
	renew func()
}

func (w *webActionResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *webActionResponse) start(status int) {
	if w.renew == nil || status < 200 {
		return
	}
	if status < 300 {
		w.renew()
	}
	w.renew = nil
}

func (w *webActionResponse) WriteHeader(status int) {
	w.start(status)
	w.ResponseWriter.WriteHeader(status)
}

func (w *webActionResponse) Write(b []byte) (int, error) {
	w.start(http.StatusOK)
	return w.ResponseWriter.Write(b)
}

type webActionStream struct {
	*webActionResponse
	flusher http.Flusher
}

func (w *webActionStream) Flush() {
	w.start(http.StatusOK)
	w.flusher.Flush()
}
