package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	sessionName    = "tongtou_session"
	pairTTL        = 90 * time.Second
	webTTL         = 30 * time.Minute
	webHardTTL     = 12 * time.Hour
	tabTTL         = 15 * time.Second
	maxWebSessions = 16
	maxWebPages    = 16
	// One process poll per second already consumes 43,200 nonces in 12h.
	// Keep the full replay history; never evict a live page's old nonces.
	maxWebNonces = 65536
)

type webAuth struct {
	mu         sync.Mutex
	now        func() time.Time
	entropy    io.Reader
	instance   string
	cookieName string
	secure     bool
	code       [32]byte
	until      time.Time
	failures   int
	attempts   []time.Time
	sessions   map[[32]byte]*webSession
}

type webSession struct {
	createdAt, idleDeadline, hardDeadline time.Time
	expiry                                *time.Timer
	pages                                 map[[32]byte]*webPage
	tickets                               map[[32]byte]time.Time
}

type webGrant struct {
	CSRFToken  string    `json:"csrf_token"`
	InstanceID string    `json:"instance_id"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

func (a *webApp) bindWeb(addr string, secure bool) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() || port == "" || port == "0" {
		return errors.New("loopback listener required")
	}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	authority := addr
	if (!secure && port == "80") || (secure && port == "443") {
		authority = addr[:len(addr)-len(port)-1]
	}
	g, err := newWebAuth(time.Now, rand.Reader, secure)
	if err != nil {
		return err
	}
	g.cookieName = sessionName + "_" + port
	a.auth = g
	a.listenAddr = addr
	a.listenOrigin = scheme + "://" + authority
	if a.runs != nil {
		a.runs.listenAddr = addr
	}
	return nil
}

func newWebAuth(now func() time.Time, entropy io.Reader, secure bool) (*webAuth, error) {
	g := &webAuth{now: now, entropy: entropy, secure: secure, cookieName: sessionName, sessions: make(map[[32]byte]*webSession)}
	instance, err := g.random(16)
	if err != nil {
		return nil, err
	}
	g.instance = instance
	return g, nil
}

func (g *webAuth) random(n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(g.entropy, b); err != nil {
		return "", errors.New("web entropy unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func webFP(kind, value string) [32]byte {
	return sha256.Sum256([]byte("tongtou/web/" + kind + "\x00" + value))
}

func webEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (g *webAuth) issuePair() (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.until = time.Time{}
	code, err := g.random(16)
	if err != nil {
		return "", err
	}
	g.code = webFP("pair", code)
	g.until = g.now().Add(pairTTL)
	g.failures = 0
	return code, nil
}

func (g *webAuth) checkPair(code string, now time.Time) int {
	for len(g.attempts) > 0 && !now.Before(g.attempts[0].Add(time.Minute)) {
		g.attempts = g.attempts[1:]
	}
	if len(g.attempts) >= 10 {
		return http.StatusTooManyRequests
	}
	g.attempts = append(g.attempts, now)
	if !now.Before(g.until) {
		return http.StatusUnauthorized
	}
	fp := webFP("pair", code)
	if subtle.ConstantTimeCompare(fp[:], g.code[:]) != 1 {
		g.failures++
		if g.failures >= 5 {
			g.until = time.Time{}
		}
		return http.StatusUnauthorized
	}
	g.until = time.Time{}
	return http.StatusOK
}

// Consume before issuing anything. A failed write or lost response must
// never make an already accepted code valid a second time.
func (g *webAuth) exchange(code string) (*http.Cookie, webGrant, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if status := g.checkPair(code, now); status != 200 {
		return nil, webGrant{}, status
	}
	for fp, s := range g.sessions {
		if !now.Before(s.idleDeadline) {
			g.drop(fp)
		}
	}
	if len(g.sessions) >= maxWebSessions {
		return nil, webGrant{}, 503
	}
	sid, err := g.random(32)
	if err != nil {
		return nil, webGrant{}, 503
	}
	s := &webSession{
		createdAt: now, idleDeadline: now.Add(webTTL), hardDeadline: now.Add(webHardTTL),
		pages: make(map[[32]byte]*webPage), tickets: make(map[[32]byte]time.Time),
	}
	grant, status := g.addPage(s)
	if status != 200 {
		return nil, webGrant{}, status
	}
	fp := webFP("sid", sid)
	g.sessions[fp] = s
	// One resettable clock per session. Recheck under the same lock as
	// renewal so a callback already in flight cannot revoke a newer lease.
	s.expiry = time.AfterFunc(s.idleDeadline.Sub(g.now()), func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.sessions[fp] == s {
			g.active(fp, g.now())
		}
	})
	return g.cookie(sid), grant, 200
}

func (g *webAuth) cookie(value string) *http.Cookie {
	age := int(webTTL / time.Second)
	if value == "" {
		age = -1
	}
	return &http.Cookie{Name: g.cookieName, Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: g.secure, MaxAge: age}
}

func (g *webAuth) drop(fp [32]byte) {
	if s := g.sessions[fp]; s != nil {
		delete(g.sessions, fp)
		s.expiry.Stop()
		for _, p := range s.pages {
			p.cancel()
		}
	}
}

func (g *webAuth) revoke(id webIdentity) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.drop(id.session)
}

func (g *webAuth) shutdown() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for fp := range g.sessions {
		g.drop(fp)
	}
}

type webPage struct {
	life   context.Context
	cancel context.CancelFunc
	seen   map[[16]byte]struct{}
}
