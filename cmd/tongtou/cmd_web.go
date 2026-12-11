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
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/web"
)

type webApp struct {
	token      string
	locale     string
	listenHost string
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
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return &webApp{token: hex.EncodeToString(b), locale: locale}, nil
}

func (a *webApp) authorized(w http.ResponseWriter, r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if !loopbackHost(host) {
		http.Error(w, "non-loopback Host", http.StatusForbidden)
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !loopbackHost(u.Hostname()) || (u.Scheme != "http" && u.Scheme != "https") {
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
	if len(provided) != len(a.token) || subtle.ConstantTimeCompare([]byte(provided), []byte(a.token)) != 1 {
		http.Error(w, "capability token required", http.StatusUnauthorized)
		return false
	}
	return true
}

func (a *webApp) snapshot() (map[string]any, error) {
	s, audit, err := collectObservation()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"locale": a.locale, "version": Version, "snapshot_id": s.SnapshotID,
		"view_seq": 1, "five_phase": map[string]any{"phase": "Local demo"},
		"task_id": s.TaskID, "state": s.State,
		"aggregate_metrics": map[string]any{"actual_model": "synthetic", "token_count": 0},
		"seats":             []any{}, "leases": []any{}, "approvals": []any{},
		"council_verdicts": []any{}, "file_locks": []any{},
		"seats_readiness": collectSeats(),
		"budget": map[string]any{"spent_micro_usd": s.SpentMicroUSD,
			"cap_micro_usd": s.BudgetCapMicroUSD, "unknown_cost_locked": s.UnknownCostLocked,
			"last_breaker_reason": s.LastBreakerReason},
		"audit": map[string]any{"count": audit.Count, "valid": audit.Valid},
		"evidence": map[string]any{"state": "review_missing", "schema_ver": "",
			"integrity_ok": false, "official_pass": false, "can_stamp_independent": false,
			"route_mode": "local_demo", "pack_id": "no pack",
			"content_scan_status": "not run", "freshness": "UNKNOWN"},
		"dialogue": map[string]any{"status": "not_run", "seats": []string{}},
		"transcript": map[string]any{"configured_mode": "none", "effective_mode": "none",
			"history_present": false, "total_bytes": 0, "cap_bytes": 0,
			"recent_entries": []any{}, "status_notice": "Local demo only"},
		"feedback_prompt": map[string]any{"visible": false},
	}, nil
}

func (a *webApp) handler() http.Handler {
	mux := http.NewServeMux()
	jsonReply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/api/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(w, r) {
			return
		}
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
	})
	mux.HandleFunc("/api/v1/diff", func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(w, r) {
			return
		}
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
	})
	mux.HandleFunc("/api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(w, r) {
			return
		}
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
			fmt.Fprintf(w, "event: snapshot\nid: 1\ndata: %s\n\n", b)
			flush.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	})
	static := http.FileServer(http.FS(web.Assets))
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(w, r) {
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" && r.URL.Path != "/app.css" && r.URL.Path != "/app.js" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == "/" {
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
	return mux
}

func runWeb(args []string) error {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	addr := fs.String("addr", "127.0.0.1:0", "loopback listen address")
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
	cleanAddr, err := validListenAddr(*addr)
	if err != nil {
		return err
	}
	app, err := newWebApp(*locale)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cleanAddr)
	if err != nil {
		return err
	}
	defer listener.Close()
	fmt.Fprintf(os.Stdout, "http://%s/#token=%s\n", listener.Addr().String(), app.token)
	server := &http.Server{Handler: app.handler(), ReadHeaderTimeout: 5 * time.Second}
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
	err = server.Serve(listener)
	close(stopped)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
