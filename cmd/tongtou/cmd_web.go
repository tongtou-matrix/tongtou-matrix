package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/web"
)

type webApp struct {
	runnerOnce   sync.Once
	runner       *managedProcessRegistry
	state        *localState
	worktree     string
	runs         *runSession
	studio       *studioState
	token        string
	locale       string
	listenAddr   string
	listenOrigin string
	briefs       briefBridge
	execSeatHook func(context.Context, seatExecSpec, deltaFunc) error
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validListenAddr(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || (host != "127.0.0.1" && host != "::1" && !strings.EqualFold(host, "localhost")) {
		return "", errors.New("web address must be a loopback host and port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return "", errors.New("invalid web port")
	}
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), nil
}

func newWebApp(locale string) (*webApp, error) {
	return newConfiguredWebApp(locale, "", "", false)
}

func newConfiguredWebApp(locale, dir, worktree string, allowMetered bool) (*webApp, error) {
	root, err := cleanWorktree(worktree)
	if err != nil {
		return nil, errors.New("invalid read-only worktree")
	}
	state, err := openState(dir)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	app := &webApp{
		token:    hex.EncodeToString(b),
		locale:   locale,
		state:    state,
		worktree: root,
		runs:     newRunSession(state, allowMetered),
		studio:   newStudioState(root, state.dir),
	}
	app.briefs.reviewRunner = app.runStudioBriefSeat
	return app, nil
}

func validWebOrigin(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "https") && loopbackHost(u.Hostname()) &&
		u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

func (a *webApp) authorized(w http.ResponseWriter, r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
		if host == "[::1]" {
			host = "::1"
		}
	}
	if !loopbackHost(host) {
		http.Error(w, "non-loopback Host", http.StatusForbidden)
		return false
	}
	if origins := r.Header.Values("Origin"); len(origins) > 0 {
		origin := origins[0]
		u, err := url.Parse(origin)
		if err != nil || len(origins) != 1 || !validWebOrigin(u) {
			http.Error(w, "non-loopback Origin", http.StatusForbidden)
			return false
		}
	}
	provided := r.Header.Get("X-Tongtou-Token")
	if provided == "" {
		const prefix = "Bearer "
		value := r.Header.Get("Authorization")
		if strings.HasPrefix(value, prefix) {
			provided = strings.TrimPrefix(value, prefix)
		}
	}
	var provBuf, tokBuf [64]byte
	copy(provBuf[:], provided)
	copy(tokBuf[:], a.token)
	if len(provided) != 64 || len(a.token) != 64 || subtle.ConstantTimeCompare(provBuf[:], tokBuf[:]) != 1 {
		http.Error(w, "capability token required", http.StatusUnauthorized)
		return false
	}
	return true
}

func (a *webApp) snapshot() (map[string]any, error) {
	summary, err := a.state.transcripts.SnapshotSummary()
	if err != nil {
		return nil, err
	}
	s, audit, err := stateObservation(a.state)
	if err != nil {
		return nil, err
	}
	packID, dialogue := "", "not_run"
	switch s.StageID {
	case "pack":
		packID = s.TaskID
	case "commit":
		dialogue = s.State
	}
	return map[string]any{
		"locale": a.locale, "version": Version, "snapshot_id": s.SnapshotID,
		"view_seq": audit.Count + 1, "five_phase": map[string]any{"phase": s.StageID},
		"task_id": s.TaskID, "state": s.State,
		"aggregate_metrics": map[string]any{"actual_model": s.ActualModel, "token_count": s.TokenCount},
		"seats":             []any{}, "leases": []any{}, "approvals": []any{},
		"council_verdicts": []any{}, "file_locks": []any{},
		"seats_readiness": collectSeats(), "presets": collectPresets(),
		"budget": map[string]any{"spent_micro_usd": s.SpentMicroUSD,
			"cap_micro_usd": s.BudgetCapMicroUSD, "unknown_cost_locked": s.UnknownCostLocked,
			"last_breaker_reason": s.LastBreakerReason},
		"audit": map[string]any{"count": audit.Count, "valid": audit.Valid, "latest_hash": audit.LatestAuditHash},
		"evidence": map[string]any{"state": "review_missing", "schema_ver": "",
			"integrity_ok": false, "official_pass": false, "can_stamp_independent": false,
			"route_mode": "local", "pack_id": packID,
			"content_scan_status": "not run", "freshness": "UNKNOWN"},
		"dialogue":        map[string]any{"status": dialogue, "seats": []string{}},
		"transcript":      summary,
		"feedback_prompt": map[string]any{"visible": false},
	}, nil
}

func (a *webApp) handler() http.Handler {
	mux := http.NewServeMux()
	a.registerWorkbench(mux)
	a.registerRuns(mux)
	a.registerStudio(mux)
	mux.HandleFunc("/api/v1/models/gateways", a.serveCustomGateways)
	a.registerWorktrees(mux)
	a.registerAutonomous(mux)
	a.registerRunner(mux)
	mux.HandleFunc("POST /api/v1/studio/pr-reply/draft", a.servePRReplyDraft)
	mux.HandleFunc("POST /api/studio/pr-reply/draft", a.servePRReplyDraft)
	a.registerEvidence(mux)
	a.registerHistory(mux)
	a.registerBriefBridge(mux)
	mux.HandleFunc("/api/v1/snapshot", a.serveSnapshot)
	mux.HandleFunc("/api/v1/diff", a.serveDiff)
	mux.HandleFunc("/api/v1/events", a.serveEvents)
	static := staticWorkbench()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if briefDisabled(r) {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "brief bridge writes disabled", http.StatusServiceUnavailable)
			return
		}
		for _, value := range r.Header.Values("Sec-Fetch-Site") {
			for _, site := range strings.Split(value, ",") {
				if strings.EqualFold(strings.TrimSpace(site), "cross-site") {
					http.Error(w, "cross-site request", 403)
					return
				}
			}
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			static.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/v1/peer/dispatch" {
			w.Header().Set("Cache-Control", "no-store")
			r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
			a.servePeerDispatch(w, r)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		if !a.authorized(w, r) {
			return
		}
		if r.URL.Path == "/api/v1/workspace" && r.Method == http.MethodPost {
			w = runnerWorkspaceReply{ResponseWriter: w, runner: a.runner}
		}
		if r.Method == http.MethodPost {
			if strings.HasPrefix(r.URL.Path, briefPrefix+"/") && !a.allowBriefWrite(w, r) {
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, bodyLimit(r.URL.Path))
			if r.URL.Path == briefPrefix+"/preview" && !a.protectBriefPreview(w, r) {
				return
			}
			if r.URL.Path == "/api/v1/workspace" || r.URL.Path == "/api/v1/seat/swap" {
				a.trackBriefMutation(mux, w, r)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *webApp) serveSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET required", 405)
		return
	}
	s, err := a.snapshot()
	if err != nil {
		http.Error(w, "snapshot unavailable", 500)
		return
	}
	jsonReply(w, s)
}

func (a *webApp) serveDiff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET required", 405)
		return
	}
	s, err := a.snapshot()
	if err != nil {
		http.Error(w, "snapshot unavailable", 500)
		return
	}
	if r.URL.Query().Get("snapshot_id") != s["snapshot_id"] {
		w.WriteHeader(http.StatusConflict)
		jsonReply(w, map[string]string{"code": "ERR_SNAPSHOT_STALE"})
		return
	}
	jsonReply(w, map[string]any{"items": []any{}, "next_cursor": "", "total_files": 0, "truncated": false})
}

func (a *webApp) serveEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET required", 405)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	flush, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "stream unavailable", 500)
		return
	}
	for {
		s, err := a.snapshot()
		if err != nil {
			return
		}
		b, err := json.Marshal(s)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "event: snapshot\nid: %v\ndata: %s\n\n", s["view_seq"], b)
		flush.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func staticWorkbench() http.Handler {
	static := http.FileServer(http.FS(web.Assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/index.html", "/app.css", "/logo.jpg", "/hero.jpg", "/hero-light.jpg", "/hero-morandi.jpg":
		case "/process_bar.js", "/api.js", "/app.js", "/autonomous.js", "/workbench.js", "/pane_helpers.js", "/pane_card.js", "/pane_metrics.js", "/pane_activity.js", "/stream_runner.js", "/welcome.js", "/lifecycle.js", "/lineup.js", "/evidence.js", "/pr_reply.js", "/history.js", "/connect.js", "/markdown.js", "/drawers.js", "/worktrees.js", "/palette.js", "/brief_bridge.js":
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			body, err := web.Assets.ReadFile("index.html")
			if err != nil {
				http.Error(w, "dashboard unavailable", 500)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(body)
			return
		}
		static.ServeHTTP(w, r)
	})
}

func openWorkbench(link string) {
	if strings.EqualFold(os.Getenv("CI"), "true") || !interactiveTerminal(os.Stdin) || !interactiveTerminal(os.Stdout) {
		return
	}
	var opener string
	switch runtime.GOOS {
	case "darwin":
		opener = "/usr/bin/open"
	case "linux":
		opener = "xdg-open"
	default:
		return
	}
	// Do not pass the URL through a shell or include the token in diagnostics.
	go func() {
		if err := exec.Command(opener, link).Run(); err != nil {
			fmt.Fprintln(os.Stderr, "Open the printed URL manually.")
		}
	}()
}

const defaultWebAddr = "127.0.0.1:17788"

func loadOrSaveWebToken(stateDir, fallback string) string {
	if stateDir == "" {
		return fallback
	}
	p := filepath.Join(stateDir, "web.token")
	if info, err := os.Lstat(p); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fallback
		}
		if info.Mode().Perm()&0077 == 0 {
			if raw, err := os.ReadFile(p); err == nil {
				tok := strings.TrimSpace(string(raw))
				if len(tok) == 64 && hexDigest.MatchString(tok) {
					return tok
				}
			}
		}
	}
	if tmp, err := os.CreateTemp(stateDir, ".web-token-*.tmp"); err == nil {
		tmpName := tmp.Name()
		_ = tmp.Chmod(0600)
		_, werr := tmp.WriteString(fallback + "\n")
		serr := tmp.Sync()
		cerr := tmp.Close()
		if werr == nil && serr == nil && cerr == nil {
			_ = os.Rename(tmpName, p)
		} else {
			_ = os.Remove(tmpName)
		}
	}
	return fallback
}

const webUsage = `usage: tongtou web [--addr 127.0.0.1:17788] [--open] [--locale en|zh-CN] [--worktree DIR] [--state-dir DIR] [--allow-metered]
Serve the loopback-only 1-Window 3-Pane AI workbench (default http://127.0.0.1:17788/ with persistent ~/.tongtou/web.token).
Supports 5 local official CLIs (warm session cache continuity), 10 built-in APIs, local Ollama, 2x2 4th Blade, and 5-step convergence.`

func runWeb(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, webUsage)
		return nil
	}
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("state-dir", "", "private local state")
	worktree := fs.String("worktree", "", "optional read-only root")
	metered := fs.Bool("allow-metered", false, "allow explicitly priced routes")
	autoOpen := fs.Bool("open", false, "open in a local browser when interactive")
	addr := fs.String("addr", defaultWebAddr, "loopback listen address")
	locale := fs.String("locale", "en", "en or zh-CN")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("web takes no positional arguments")
	}
	if *locale != "en" && *locale != "zh-CN" {
		return errors.New("locale must be en or zh-CN")
	}
	addrExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "addr" {
			addrExplicit = true
		}
	})
	cleanAddr, err := validListenAddr(*addr)
	if err != nil {
		return err
	}
	app, err := newConfiguredWebApp(*locale, *dir, *worktree, *metered)
	if err != nil {
		return err
	}
	app.studio.EnableOSKeychain(macOSKeychainVault{})
	app.token = loadOrSaveWebToken(app.state.dir, app.token)
	listener, err := net.Listen("tcp", cleanAddr)
	if err != nil && !addrExplicit {
		listener, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return err
	}
	defer listener.Close()
	link := fmt.Sprintf("http://%s/#token=%s", listener.Addr().String(), app.token)
	fmt.Fprintln(os.Stdout, link)
	if *autoOpen {
		openWorkbench(link)
	}
	return serveWorkbench(app, listener)
}

func serveWorkbench(app *webApp, listener net.Listener) error {
	app.listenAddr = listener.Addr().String()
	app.listenOrigin = "http://" + app.listenAddr
	server := &http.Server{Handler: app.handler(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	defer app.runner.shutdown()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdownCtx)
		case <-stopped:
		}
	}()
	err := server.Serve(listener)
	close(stopped)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
