package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"
)

type webIdentity struct {
	session, page [32]byte
	life          context.Context
	desktop       bool
}

type webIdentityKey struct{}

func webIdentityFrom(ctx context.Context) webIdentity {
	id, _ := ctx.Value(webIdentityKey{}).(webIdentity)
	return id
}

// CLI runs have no browser identity. Page-bound tickets can never match them.
func webOwner(ctx context.Context) [32]byte {
	id := webIdentityFrom(ctx)
	if id.life == nil {
		return [32]byte{}
	}
	return sha256.Sum256(append(id.session[:], id.page[:]...))
}

func (id webIdentity) watch(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithValue(parent, webIdentityKey{}, id))
	stop := context.AfterFunc(id.life, cancel)
	if id.life.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

func (g *webAuth) addPage(s *webSession) (webGrant, int) {
	if len(s.pages) >= maxWebPages {
		return webGrant{}, 401
	}
	csrf, err := g.random(32)
	if err != nil {
		return webGrant{}, 503
	}
	// Keep page identity and outstanding requests alive across renewals.
	// The shared session timer cancels every page on expiry via drop.
	life, cancel := context.WithCancel(context.Background())
	s.pages[webFP("page", csrf)] = &webPage{life: life, cancel: cancel, seen: make(map[[16]byte]struct{})}
	return webGrant{CSRFToken: csrf, InstanceID: g.instance, CreatedAt: s.createdAt, ExpiresAt: s.idleDeadline}, 200
}

func (g *webAuth) active(fp [32]byte, now time.Time) *webSession {
	s := g.sessions[fp]
	if s != nil && !now.Before(s.idleDeadline) {
		g.drop(fp)
		return nil
	}
	return s
}

func (g *webAuth) issueTab(id webIdentity) (string, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	s := g.active(id.session, now)
	if s == nil || s.pages[id.page] == nil || id.life.Err() != nil {
		return "", 401
	}
	for k, end := range s.tickets {
		if !now.Before(end) {
			delete(s.tickets, k)
		}
	}
	if len(s.pages)+len(s.tickets) >= maxWebPages {
		return "", 429
	}
	ticket, err := g.random(24)
	if err != nil {
		return "", 503
	}
	s.tickets[webFP("tab", ticket)] = now.Add(tabTTL)
	return ticket, 200
}

func (g *webAuth) redeemTab(sid, ticket string) (webGrant, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	s := g.active(webFP("sid", sid), now)
	if s == nil {
		return webGrant{}, 401
	}
	fp := webFP("tab", ticket)
	end, ok := s.tickets[fp]
	if !ok {
		return webGrant{}, 401
	}
	delete(s.tickets, fp)
	if !now.Before(end) {
		return webGrant{}, 401
	}
	return g.addPage(s)
}

func onlyHeader(r *http.Request, name string) string {
	v := r.Header.Values(name)
	if len(v) != 1 || strings.Contains(v[0], ",") {
		return ""
	}
	return v[0]
}

func (g *webAuth) webSID(r *http.Request) string {
	cookies := r.CookiesNamed(g.cookieName)
	if len(cookies) != 1 || cookies[0].Quoted {
		return ""
	}
	return cookies[0].Value
}

func (g *webAuth) authenticate(r *http.Request) (webIdentity, int) {
	csrf := onlyHeader(r, "X-Tongtou-CSRF")
	sid := g.webSID(r)
	nonce := onlyHeader(r, "X-Tongtou-Request")
	if !webEqual(onlyHeader(r, "X-Tongtou-Instance"), g.instance) || len(sid) != 43 || len(csrf) != 43 || len(nonce) != 22 {
		return webIdentity{}, 401
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(nonce)
	if err != nil || len(raw) != 16 {
		return webIdentity{}, 401
	}
	id := webIdentity{session: webFP("sid", sid), page: webFP("page", csrf)}
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.active(id.session, g.now())
	if s == nil {
		return webIdentity{}, 401
	}
	p := s.pages[id.page]
	if p == nil || p.life.Err() != nil {
		return webIdentity{}, 401
	}
	key := [16]byte(raw)
	if _, ok := p.seen[key]; ok {
		return webIdentity{}, 409
	}
	if len(p.seen) >= maxWebNonces {
		p.cancel()
		delete(s.pages, id.page)
		return webIdentity{}, 401
	}
	p.seen[key] = struct{}{}
	id.life = p.life
	return id, 200
}
