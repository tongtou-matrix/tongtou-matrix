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
	if err := rejectRawDesktopWorktree(dir); err != nil {
		return err
	}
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
	canonical, err := canonicalDesktopWorktree(worktree)
	if err != nil {
		return err
	}
	landing, err := previewDesktopStateLanding(stateDir)
	if err != nil {
		return err
	}
	if explicitLandingOverlaps(landing, canonical) {
		return errors.New("invalid worktree")
	}
	app, err := newConfiguredWebApp(locale, stateDir, canonical, false)
	if err != nil {
		return err
	}
	if err := alignDesktopWorkspace(app, canonical); err != nil {
		return err
	}
	app.ensureRunnerInit()
	session, page := newDesktopIdentity()
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.app = app
	s.routes = desktopBusinessRoutes(app)
	s.desktopSession = session
	s.desktopPage = page
	s.shutdownCtx = ctx
	s.shutdownCancel = cancel
	s.mu.Unlock()
	return nil
}

func (s *desktopCoreServer) Close() {
	_ = s.shutdownBusiness(time.Now().Add(s.drainBudget()))
}

func (s *desktopCoreServer) serveGitVersionProbe(w http.ResponseWriter, r *http.Request, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	resolved, stdout, truncated, err := gitVersionOneShot(ctx, s.childEnv)
	if err != nil {
		if ctx.Err() != nil {
			http.Error(w, ctx.Err().Error(), http.StatusGatewayTimeout)
			return
		}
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
