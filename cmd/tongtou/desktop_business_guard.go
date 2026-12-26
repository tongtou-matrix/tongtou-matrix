package main

import (
	"bytes"
	"io"
	"net/http"
	"strings"
)

func desktopBusinessRoutes(a *webApp) map[string]map[string]http.HandlerFunc {
	routes := map[string]map[string]http.HandlerFunc{}
	add := func(method, path string, handle http.HandlerFunc) {
		methods := routes[path]
		if methods == nil {
			methods = map[string]http.HandlerFunc{}
			routes[path] = methods
		}
		methods[method] = handle
	}
	add(http.MethodGet, "/api/v1/models", a.serveModels)
	add(http.MethodGet, "/api/v1/lineup", a.serveLineup)
	add(http.MethodGet, "/api/v1/charter", a.serveCharter)
	add(http.MethodGet, "/api/v1/quotas", a.serveQuotas)
	add(http.MethodGet, "/api/v1/security/selfcheck", a.serveSecuritySelfCheck)
	add(http.MethodGet, "/api/v1/workspace", a.serveWorkspace)
	add(http.MethodGet, "/api/v1/studio/git/hunks", a.serveWorkspaceHunks)
	add(http.MethodGet, "/api/v1/workspace/files", a.serveWorkspaceFiles)
	add(http.MethodGet, "/api/v1/workspace/browse", a.serveWorkspaceBrowse)
	add(http.MethodGet, "/api/v1/ledger/unclosed", a.serveUnclosed)
	add(http.MethodPost, "/api/v1/ledger/pending", a.servePending)
	add(http.MethodPost, "/api/v1/ledger/seat-report", a.serveSeatReport)
	add(http.MethodGet, "/api/v1/threads", a.serveThreads)
	add(http.MethodGet, "/api/v1/threads/get", a.serveThreadGet)
	add(http.MethodGet, "/api/v1/worktrees", a.serveWorktrees)
	add(http.MethodGet, "/api/v1/processes", a.serveProcesses)
	add(http.MethodGet, "/api/v1/tests/evidence", a.serveTestEvidence)
	add(http.MethodGet, "/api/v1/catalog", a.serveCatalog)
	add(http.MethodGet, "/api/v1/history", a.serveHistory)
	add(http.MethodGet, "/api/v1/snapshot", a.serveSnapshot)
	add(http.MethodGet, "/api/v1/diff", a.serveDiff)
	add(http.MethodGet, "/api/v1/events", a.serveEvents)
	add(http.MethodGet, "/api/v1/models/gateways", a.serveCustomGateways)
	add(http.MethodPost, "/api/v1/seat/swap", a.serveSeatSwap)
	add(http.MethodPost, "/api/v1/session/keys", a.serveSetSessionKey)
	add(http.MethodPost, "/api/v1/security/panic-wipe", a.servePanicWipeKeys)
	add(http.MethodPost, "/api/v1/workspace", a.serveSetWorkspace)
	add(http.MethodPost, "/api/v1/workspace/revert", a.serveWorkspaceRevert)
	add(http.MethodPost, "/api/v1/studio/git/hunk/revert", a.serveWorkspaceHunkRevert)
	add(http.MethodPost, "/api/v1/threads/delete", a.serveThreadDelete)
	add(http.MethodPost, "/api/v1/threads/clear-seat", a.serveThreadClearSeat)
	add(http.MethodPost, "/api/v1/stream", a.serveStream)
	add(http.MethodPost, "/api/v1/stream/stop", a.serveStopSeat)
	add(http.MethodPost, "/api/v1/crossexam", a.serveCrossExam)
	add(http.MethodPost, "/api/v1/handoff", a.serveHandoff)
	add(http.MethodPost, "/api/v1/synthesize", a.serveSynthesize)
	add(http.MethodPost, "/api/v1/decompose", a.serveDecompose)
	add(http.MethodPost, "/api/v1/lifecycle/close-step", a.serveCloseStep)
	add(http.MethodPost, "/api/v1/worktrees", a.createWorktree)
	add(http.MethodPost, "/api/v1/processes/kill", a.serveProcessKill)
	add(http.MethodPost, "/api/v1/tests/run", a.serveTestRun)
	add(http.MethodPost, "/api/v1/run/preview", a.servePreview)
	add(http.MethodPost, "/api/v1/run/commit", a.serveCommit)
	add(http.MethodPost, "/api/v1/run/seal", a.serveRunSeal)
	add(http.MethodPost, "/api/v1/pack", a.servePack)
	add(http.MethodPost, "/api/v1/verify", a.serveVerify)
	add(http.MethodPost, "/api/v1/models/gateways", a.serveCustomGateways)
	add(http.MethodPost, "/api/v1/autonomous", a.servePostAutonomous)
	add(http.MethodPost, "/api/v1/autonomous/kill-all", a.serveKillAll)
	add(http.MethodPost, "/api/v1/ollama/confirm", a.serveOllamaConfirm)
	add(http.MethodDelete, "/api/v1/session/keys", a.serveClearSessionKey)
	add(http.MethodDelete, "/api/v1/worktrees", a.deleteWorktree)
	add(http.MethodDelete, "/api/v1/models/gateways", a.serveCustomGateways)
	return routes
}

func desktopSSEPath(p string) bool {
	switch p {
	case "/api/v1/events", "/api/v1/stream", "/api/v1/crossexam", "/api/v1/handoff", "/api/v1/synthesize":
		return true
	default:
		return false
	}
}

func (s *desktopCoreServer) serveDesktopBusiness(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/") || desktopContractPath(p) {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	s.mu.Lock()
	app := s.app
	routes := s.routes
	life := s.shutdownCtx
	session, page := s.desktopSession, s.desktopPage
	s.mu.Unlock()
	if app == nil || routes == nil || life == nil {
		http.NotFound(w, r)
		return true
	}
	if desktopPathRejected(r) {
		http.Error(w, "invalid local request", http.StatusForbidden)
		return true
	}
	methods, known := routes[p]
	if desktopBrowserOnly(p) || !known {
		http.NotFound(w, r)
		return true
	}
	handle := methods[r.Method]
	if handle == nil {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return true
	}
	if !desktopWriteMedia(w, r) || !enforceDesktopBodyLimit(w, r) {
		return true
	}
	id := webIdentity{session: session, page: page, life: life, desktop: true}
	ctx, cancel := id.watch(r.Context())
	defer cancel()
	if ctx.Err() != nil {
		http.Error(w, "desktop core stopped", http.StatusServiceUnavailable)
		return true
	}
	r = r.WithContext(ctx)
	if desktopSSEPath(p) {
		if f, ok := w.(http.Flusher); ok {
			w = &sessionStream{ResponseWriter: w, flusher: f, ctx: ctx, life: life}
		}
	}
	handle(w, r)
	return true
}

func desktopWriteMedia(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		return true
	}
	media := webMedia(r)
	if r.Method == http.MethodPost {
		if media != "application/json" {
			http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
			return false
		}
		return true
	}
	if media == "application/json" || (media == "" && r.ContentLength <= 0) {
		return true
	}
	http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
	return false
}

func enforceDesktopBodyLimit(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		return true
	}
	limit := bodyLimit(r.URL.Path)
	if r.ContentLength > limit {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return false
	}
	if r.Body == nil || r.ContentLength == 0 {
		return true
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return false
	}
	if int64(len(buf)) > limit {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return false
	}
	if r.Method == http.MethodDelete && webMedia(r) != "application/json" && len(buf) > 0 {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(buf))
	r.ContentLength = int64(len(buf))
	return true
}
