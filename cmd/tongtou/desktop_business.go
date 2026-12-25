package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

func desktopContractPath(p string) bool {
	switch p {
	case "/api/v1/health", "/api/v1/bootstrap/verify", "/api/v1/flow/ack",
		"/api/v1/subprocess/which", "/api/v1/subprocess/probe", "/api/v1/echo",
		"/events/stream":
		return true
	default:
		return false
	}
}

func desktopBrowserOnly(p string) bool {
	switch p {
	case "/api/v1/auth/logout", "/api/v1/auth/tab-ticket", "/api/v1/peer/dispatch":
		return true
	default:
		return strings.Contains(p, "/pair")
	}
}

func desktopPathRejected(r *http.Request) bool {
	p := r.URL.Path
	if p != path.Clean(p) || r.URL.RawPath != "" || strings.ContainsAny(p, "%\\") {
		return true
	}
	if hasHeaders(r, "X-HTTP-Method-Override", "X-Method-Override", "X-HTTP-Method") || invalidAPIQuery(r) {
		return true
	}
	return false
}

func rejectDesktopWorktree(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil || !realWorktreeDir(abs) {
		return errors.New("invalid worktree")
	}
	return nil
}

func newDesktopIdentity() (session, page [32]byte) {
	_, _ = rand.Read(session[:])
	_, _ = rand.Read(page[:])
	session[0] |= 1
	page[0] |= 1
	return session, page
}

func (s *desktopCoreServer) bindDesktopBusiness(locale, stateDir, worktree string) error {
	if locale == "" {
		locale = "zh-CN"
	}
	if locale != "en" && locale != "zh-CN" {
		return errors.New("locale must be en or zh-CN")
	}
	if err := rejectDesktopWorktree(worktree); err != nil {
		return err
	}
	app, err := newConfiguredWebApp(locale, stateDir, worktree, false)
	if err != nil {
		return err
	}
	if strings.TrimSpace(worktree) != "" {
		checked, verr := app.studio.validateWorkspacePath(worktree)
		if verr != nil || checked == "" || !realWorktreeDir(checked) {
			return errors.New("invalid worktree")
		}
	}
	session, page := newDesktopIdentity()
	ctx, cancel := context.WithCancel(context.Background())
	mux := http.NewServeMux()
	registerDesktopBusiness(mux, app)
	s.mu.Lock()
	s.app = app
	s.business = mux
	s.desktopSession = session
	s.desktopPage = page
	s.shutdownCtx = ctx
	s.shutdownCancel = cancel
	s.mu.Unlock()
	return nil
}

func (s *desktopCoreServer) Close() {
	s.mu.Lock()
	cancel := s.shutdownCancel
	s.shutdownCancel = nil
	app := s.app
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if app != nil {
		app.controls.shutdown()
	}
}

func (s *desktopCoreServer) serveDesktopBusiness(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/") || desktopContractPath(p) {
		return false
	}
	s.mu.Lock()
	app := s.app
	handler := s.business
	life := s.shutdownCtx
	session, page := s.desktopSession, s.desktopPage
	s.mu.Unlock()
	if app == nil || handler == nil || life == nil {
		http.NotFound(w, r)
		return true
	}
	if desktopPathRejected(r) {
		http.Error(w, "invalid local request", http.StatusForbidden)
		return true
	}
	if desktopBrowserOnly(p) {
		http.NotFound(w, r)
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
	if r.Method == http.MethodPost || r.Method == http.MethodDelete {
		if !validWebMedia(w, r) {
			return true
		}
		r.Body = http.MaxBytesReader(w, r.Body, bodyLimit(r.URL.Path))
	}
	handler.ServeHTTP(w, r)
	return true
}

func (s *desktopCoreServer) serveGitVersionProbe(w http.ResponseWriter, r *http.Request, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	resolved, stdout, truncated, err := gitVersionOneShot(ctx, s.childEnv)
	if err != nil {
		code := http.StatusBadGateway
		switch {
		case errors.Is(err, os.ErrPermission):
			code = http.StatusForbidden
		case errors.Is(err, os.ErrNotExist):
			code = http.StatusNotFound
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
			code = http.StatusGatewayTimeout
		}
		http.Error(w, err.Error(), code)
		return
	}
	firstLine := strings.TrimSpace(strings.SplitN(stdout, "\n", 2)[0])
	if len(firstLine) > 256 {
		firstLine = firstLine[:256]
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": true, "action": "git_version", "resolved": resolved,
		"first_line": firstLine, "truncated": truncated,
	})
}

func registerDesktopBusiness(mux *http.ServeMux, a *webApp) {
	routes := []struct {
		method string
		path   string
		handle http.HandlerFunc
	}{
		{http.MethodGet, "/api/v1/models", a.serveModels},
		{http.MethodGet, "/api/v1/lineup", a.serveLineup},
		{http.MethodGet, "/api/v1/charter", a.serveCharter},
		{http.MethodGet, "/api/v1/quotas", a.serveQuotas},
		{http.MethodGet, "/api/v1/security/selfcheck", a.serveSecuritySelfCheck},
		{http.MethodGet, "/api/v1/workspace", a.serveWorkspace},
		{http.MethodGet, "/api/v1/studio/git/hunks", a.serveWorkspaceHunks},
		{http.MethodGet, "/api/v1/workspace/files", a.serveWorkspaceFiles},
		{http.MethodGet, "/api/v1/workspace/browse", a.serveWorkspaceBrowse},
		{http.MethodGet, "/api/v1/threads", a.serveThreads},
		{http.MethodGet, "/api/v1/threads/get", a.serveThreadGet},
		{http.MethodGet, "/api/v1/worktrees", a.serveWorktrees},
		{http.MethodGet, "/api/v1/processes", a.serveProcesses},
		{http.MethodGet, "/api/v1/tests/evidence", a.serveTestEvidence},
		{http.MethodGet, "/api/v1/catalog", a.serveCatalog},
		{http.MethodGet, "/api/v1/history", a.serveHistory},
		{http.MethodGet, "/api/v1/snapshot", a.serveSnapshot},
		{http.MethodGet, "/api/v1/diff", a.serveDiff},
		{http.MethodGet, "/api/v1/events", a.serveEvents},
		{http.MethodGet, "/api/v1/models/gateways", a.serveCustomGateways},
		{http.MethodPost, "/api/v1/seat/swap", a.serveSeatSwap},
		{http.MethodPost, "/api/v1/session/keys", a.serveSetSessionKey},
		{http.MethodPost, "/api/v1/security/panic-wipe", a.servePanicWipeKeys},
		{http.MethodPost, "/api/v1/workspace", a.serveSetWorkspace},
		{http.MethodPost, "/api/v1/workspace/revert", a.serveWorkspaceRevert},
		{http.MethodPost, "/api/v1/studio/git/hunk/revert", a.serveWorkspaceHunkRevert},
		{http.MethodPost, "/api/v1/threads/delete", a.serveThreadDelete},
		{http.MethodPost, "/api/v1/threads/clear-seat", a.serveThreadClearSeat},
		{http.MethodPost, "/api/v1/stream", a.serveStream},
		{http.MethodPost, "/api/v1/stream/stop", a.serveStopSeat},
		{http.MethodPost, "/api/v1/crossexam", a.serveCrossExam},
		{http.MethodPost, "/api/v1/handoff", a.serveHandoff},
		{http.MethodPost, "/api/v1/synthesize", a.serveSynthesize},
		{http.MethodPost, "/api/v1/decompose", a.serveDecompose},
		{http.MethodPost, "/api/v1/lifecycle/close-step", a.serveCloseStep},
		{http.MethodPost, "/api/v1/worktrees", a.createWorktree},
		{http.MethodPost, "/api/v1/processes/kill", a.serveProcessKill},
		{http.MethodPost, "/api/v1/tests/run", a.serveTestRun},
		{http.MethodPost, "/api/v1/run/preview", a.servePreview},
		{http.MethodPost, "/api/v1/run/commit", a.serveCommit},
		{http.MethodPost, "/api/v1/run/seal", a.serveRunSeal},
		{http.MethodPost, "/api/v1/pack", a.servePack},
		{http.MethodPost, "/api/v1/verify", a.serveVerify},
		{http.MethodPost, "/api/v1/models/gateways", a.serveCustomGateways},
		{http.MethodPost, "/api/v1/autonomous", a.servePostAutonomous},
		{http.MethodPost, "/api/v1/autonomous/kill-all", a.serveKillAll},
		{http.MethodPost, "/api/v1/ollama/confirm", a.serveOllamaConfirm},
		{http.MethodDelete, "/api/v1/session/keys", a.serveClearSessionKey},
		{http.MethodDelete, "/api/v1/worktrees", a.deleteWorktree},
		{http.MethodDelete, "/api/v1/models/gateways", a.serveCustomGateways},
	}
	for _, rt := range routes {
		mux.HandleFunc(rt.method+" "+rt.path, rt.handle)
	}
}
