package main

import (
	"context"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

const (
	pairPath   = "/api/auth/pair"
	tabPath    = "/api/auth/tab"
	peerPath   = "/api/v1/peer/dispatch"
	logoutPath = "/api/v1/auth/logout"
	ticketPath = "/api/v1/auth/tab-ticket"
)

func (a *webApp) exactHost(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() || a.auth == nil || r.Host == "" || r.Header.Values("Host") != nil {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme+"://"+r.Host == a.listenOrigin && (r.URL.Host == "" || r.URL.Host == r.Host && r.URL.Scheme == scheme)
}

func (a *webApp) exactSource(r *http.Request) bool {
	if !a.exactHost(r) {
		return false
	}
	if r.Header.Values("Origin") != nil {
		return onlyHeader(r, "Origin") == a.listenOrigin
	}
	if r.Method != "GET" || onlyHeader(r, "Sec-Fetch-Site") != "same-origin" {
		return false
	}
	ref := onlyHeader(r, "Referer")
	u, err := url.Parse(ref)
	if err != nil || u.User != nil || u.Fragment != "" || u.RawPath != "" || (u.Path != "/" && u.Path != "/index.html") {
		return false
	}
	return strings.HasPrefix(ref, a.listenOrigin+"/") && u.Scheme+"://"+u.Host == a.listenOrigin
}

func hasHeaders(r *http.Request, names ...string) bool {
	for _, name := range names {
		if r.Header.Values(name) != nil {
			return true
		}
	}
	return false
}

func invalidAPIQuery(r *http.Request) bool {
	if r.URL.RawQuery == "" {
		return false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return true
	}
	for key := range q {
		normalized := strings.ReplaceAll(strings.ToLower(key), "-", "_")
		switch normalized {
		case "token", "code", "csrf", "csrf_token", "ticket", "tab_ticket", "sid", "instance_id", "nonce", "tongtou_session", "authorization", "_method":
			return true
		}
		if strings.HasPrefix(normalized, "x_tongtou_") || strings.HasPrefix(normalized, sessionName+"_") {
			return true
		}
	}
	return false
}

func (a *webApp) guardAPI(next http.Handler) http.Handler {
	static := staticWorkbench()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		p := r.URL.Path
		if !a.exactHost(r) || (strings.HasPrefix(p, "/api/") && p != path.Clean(p)) || r.URL.RawPath != "" || strings.ContainsAny(p, "%\\") ||
			hasHeaders(r, "X-HTTP-Method-Override", "X-Method-Override", "X-HTTP-Method") {
			http.Error(w, "invalid local request", 403)
			return
		}
		if !strings.HasPrefix(p, "/api/") {
			if r.Method != "GET" && r.Method != "HEAD" {
				http.Error(w, "read only", 405)
				return
			}
			if hasHeaders(r, "Sec-Fetch-Site") && onlyHeader(r, "Sec-Fetch-Site") != "none" && onlyHeader(r, "Sec-Fetch-Site") != "same-origin" {
				http.Error(w, "local navigation required", 403)
				return
			}
			static.ServeHTTP(w, r)
			return
		}
		if p == peerPath {
			a.guardPeer(w, r)
			return
		}
		if !a.exactSource(r) || (hasHeaders(r, "Sec-Fetch-Site") && onlyHeader(r, "Sec-Fetch-Site") != "same-origin") {
			http.Error(w, "same origin required", 403)
			return
		}
		if invalidAPIQuery(r) || hasHeaders(r, "Authorization", "X-Tongtou-Token", "X-Tongtou-Peer-Token") {
			http.Error(w, "invalid credentials", 401)
			return
		}
		if p == pairPath || p == tabPath {
			a.serveExchange(w, r)
			return
		}
		a.serveSession(next, w, r)
	})
}

func (a *webApp) guardPeer(w http.ResponseWriter, r *http.Request) {
	for name := range r.Header {
		if strings.HasPrefix(strings.ToLower(name), "sec-fetch-") {
			http.Error(w, "CLI only", 403)
			return
		}
	}
	if r.URL.RawQuery != "" || hasHeaders(r, "Cookie", "Origin", "Referer", "Authorization", "X-Tongtou-Token",
		"X-Tongtou-CSRF", "X-Tongtou-Instance", "X-Tongtou-Request") {
		http.Error(w, "CLI only", 403)
		return
	}
	if onlyHeader(r, "X-Tongtou-Peer-Token") == "" {
		http.Error(w, "peer token required", 401)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	a.servePeerDispatch(w, r)
}

func webMedia(r *http.Request) string {
	typ, _, err := mime.ParseMediaType(onlyHeader(r, "Content-Type"))
	if err != nil {
		return ""
	}
	return typ
}

func authBody(w http.ResponseWriter, r *http.Request, field string) (string, bool) {
	if r.Method != "POST" {
		http.Error(w, "POST required", 405)
		return "", false
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		http.Error(w, "unexpected query", 400)
		return "", false
	}
	if webMedia(r) != "application/json" {
		http.Error(w, "application/json required", 415)
		return "", false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var body map[string]string
	if !readJSON(w, r, &body) {
		return "", false
	}
	if field == "" && len(body) == 0 {
		return "", true
	}
	if v, ok := body[field]; field != "" && ok && len(body) == 1 {
		return v, true
	}
	http.Error(w, "invalid fields", 400)
	return "", false
}

func (a *webApp) serveExchange(w http.ResponseWriter, r *http.Request) {
	pair := r.URL.Path == pairPath
	if hasHeaders(r, "X-Tongtou-CSRF", "X-Tongtou-Request") || pair && hasHeaders(r, "X-Tongtou-Instance") {
		http.Error(w, "mixed credentials", 401)
		return
	}
	var cookie *http.Cookie
	var grant webGrant
	var status int
	if pair {
		code, ok := authBody(w, r, "code")
		if !ok {
			return
		}
		cookie, grant, status = a.auth.exchange(code)
	} else {
		ticket, ok := authBody(w, r, "ticket")
		if !ok {
			return
		}
		if !webEqual(onlyHeader(r, "X-Tongtou-Instance"), a.auth.instance) {
			http.Error(w, "invalid instance", 401)
			return
		}
		grant, status = a.auth.redeemTab(a.auth.webSID(r), ticket)
	}
	if status != 200 {
		http.Error(w, "pairing unavailable", status)
		return
	}
	if cookie != nil {
		http.SetCookie(w, cookie)
	}
	jsonReply(w, grant)
}

func (a *webApp) serveLogout(w http.ResponseWriter, r *http.Request) {
	if _, ok := authBody(w, r, ""); !ok {
		return
	}
	a.auth.revoke(webIdentityFrom(r.Context()))
	http.SetCookie(w, a.auth.cookie(""))
	jsonReply(w, map[string]bool{"ok": true})
}

func (a *webApp) serveTabTicket(w http.ResponseWriter, r *http.Request) {
	if _, ok := authBody(w, r, ""); !ok {
		return
	}
	ticket, status := a.auth.issueTab(webIdentityFrom(r.Context()))
	if status != 200 {
		http.Error(w, "tab unavailable", status)
		return
	}
	jsonReply(w, map[string]string{"ticket": ticket})
}

func (a *webApp) serveSession(next http.Handler, w http.ResponseWriter, r *http.Request) {
	id, status := a.auth.authenticate(r)
	if status == 409 {
		http.Error(w, "request_replayed", 409)
		return
	}
	if status != 200 {
		http.Error(w, "pairing required", status)
		return
	}
	if briefDisabled(r) {
		http.Error(w, "brief bridge writes disabled", 503)
		return
	}
	ctx, cancel := id.watch(r.Context())
	defer cancel()
	if ctx.Err() != nil {
		http.Error(w, "session ended", 401)
		return
	}
	switch r.URL.Path {
	case "/api/v1/events", "/api/v1/stream", "/api/v1/crossexam", "/api/v1/handoff", "/api/v1/synthesize":
		if f, ok := w.(http.Flusher); ok {
			w = &sessionStream{w, f, ctx, id.life}
		}
	}
	if webBusinessAction(r.Method, r.URL.Path) && onlyHeader(r, "X-Tongtou-User-Initiated") != "0" {
		w = a.auth.actionResponse(w, id, a.auth.webSID(r))
	}
	next.ServeHTTP(w, r.WithContext(ctx))
}

// Do not emit late SSE frames even if upstream cleanup takes longer than
// cancellation. The page lifetime is checked directly on each write.
type sessionStream struct {
	http.ResponseWriter
	flusher   http.Flusher
	ctx, life context.Context
}

func (w *sessionStream) Write(b []byte) (int, error) {
	if w.ctx.Err() != nil || w.life.Err() != nil {
		return 0, errors.New("stream closed")
	}
	return w.ResponseWriter.Write(b)
}

func (w *sessionStream) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *sessionStream) Flush() {
	if w.ctx.Err() == nil && w.life.Err() == nil {
		w.flusher.Flush()
	}
}

// Keep upload-specific limits and the established worktree guard's 403.
func validWebMedia(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != "POST" && r.Method != "DELETE" {
		return true
	}
	p := r.URL.Path
	if p == "/api/worktrees" || p == "/api/v1/worktrees" {
		return true
	}
	if r.Method == "DELETE" && p == "/api/v1/session/keys" && r.ContentLength == 0 {
		return true
	}
	media := webMedia(r)
	if media == "application/json" {
		return true
	}
	if media == "multipart/form-data" && (p == "/api/v1/pack" || p == "/api/v1/verify") {
		return true
	}
	if media == "application/octet-stream" && p == "/api/v1/pack" {
		return true
	}
	http.Error(w, "unsupported media type", 415)
	return false
}

var webAuthFields = regexp.MustCompile(`(?i)(?:#token=|(?:tongtou_session(?:_[0-9]+)?|csrf_token|instance_id|tab_ticket|pair_code|X-Tongtou-(?:CSRF|Instance|Request|Token|Peer-Token))["']?\s*[:=]\s*["']?)[a-zA-Z0-9_-]+`)

func scrubWebAuth(r *http.Request, text string) string {
	// Browsers send cookies for every port on this host.
	for _, c := range r.Cookies() {
		if c.Value != "" && (c.Name == sessionName || strings.HasPrefix(c.Name, sessionName+"_")) {
			text = strings.ReplaceAll(text, c.Value, "[REDACTED]")
		}
	}
	for _, secret := range []string{r.Header.Get("X-Tongtou-CSRF"), r.Header.Get("X-Tongtou-Instance"), r.Header.Get("X-Tongtou-Request")} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	return webAuthFields.ReplaceAllString(text, "[REDACTED]")
}

// ServeMux implicitly accepts HEAD for GET. Expose only registered methods.
func webMethodError(mux *http.ServeMux, w http.ResponseWriter, r *http.Request) {
	var allowed []string
	probe := r.Clone(r.Context())
	for _, method := range []string{"GET", "POST", "DELETE"} {
		probe.Method = method
		if _, pattern := mux.Handler(probe); pattern != "" {
			allowed = append(allowed, method)
		}
	}
	if len(allowed) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	http.Error(w, "method not allowed", 405)
}
