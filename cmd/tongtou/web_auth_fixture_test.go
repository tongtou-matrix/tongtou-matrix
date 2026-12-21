package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Keep one paired page across the multiple requests of a legacy fixture.
// The only path to its credentials is the real HTTP exchange.
type testWebClient struct {
	cookie *http.Cookie
	webGrant
}

var testPages = struct {
	sync.Mutex
	clients map[*webAuth]*testWebClient
}{clients: make(map[*webAuth]*testWebClient)}

func testWebOrigin(a *webApp) {
	if a.auth != nil {
		return
	}
	addr := a.listenAddr
	if addr == "" {
		addr = defaultWebAddr
	}
	if err := a.bindWeb(addr, false); err != nil {
		panic(err)
	}
}

func pairedFor(a *webApp) *testWebClient {
	testPages.Lock()
	defer testPages.Unlock()
	testWebOrigin(a)
	if c := testPages.clients[a.auth]; c != nil {
		return c
	}
	c := pairTestClient(a)
	testPages.clients[a.auth] = c
	return c
}

func changeTestPage(a *webApp) {
	testPages.Lock()
	defer testPages.Unlock()
	testPages.clients[a.auth] = pairTestClient(a)
}

func pairTestClient(a *webApp) *testWebClient {
	code, err := a.auth.issuePair()
	if err != nil {
		panic(err)
	}
	req := httptest.NewRequest("POST", a.listenOrigin+pairPath, strings.NewReader(`{"code":"`+code+`"}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Origin", a.listenOrigin)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	a.handler().ServeHTTP(rec, req)
	c := new(testWebClient)
	cookies := rec.Result().Cookies()
	if rec.Code != 200 || len(cookies) != 1 || json.Unmarshal(rec.Body.Bytes(), &c.webGrant) != nil {
		panic("test pairing failed: " + http.StatusText(rec.Code))
	}
	c.cookie = cookies[0]
	return c
}

func (c *testWebClient) sign(r *http.Request) {
	var nonce [16]byte
	rand.Read(nonce[:])
	r.AddCookie(c.cookie)
	r.Header.Set("X-Tongtou-CSRF", c.CSRFToken)
	r.Header.Set("X-Tongtou-Instance", c.InstanceID)
	r.Header.Set("X-Tongtou-Request", base64.RawURLEncoding.EncodeToString(nonce[:]))
}

func testBrowserRequest(a *webApp, r *http.Request, c *testWebClient) {
	testWebOrigin(a)
	r.RemoteAddr = "127.0.0.1:12345"
	r.Host = strings.TrimPrefix(a.listenOrigin, "http://")
	r.URL.Host, r.URL.Scheme = "", ""
	r.Header.Set("Origin", a.listenOrigin)
	if r.Method == "POST" && r.Header.Get("Content-Type") == "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if c != nil {
		c.sign(r)
	}
}

func signTestRequest(a *webApp, r *http.Request) {
	testBrowserRequest(a, r, pairedFor(a))
}

func queuedRequest(t *testing.T, a *webApp, in briefCommitRequest) *http.Request {
	r := briefRequest(a, http.MethodPost, "/commit", in)
	id, status := a.auth.authenticate(r)
	if status != 200 {
		t.Fatalf("queue authentication: %d", status)
	}
	ctx, cancel := id.watch(r.Context())
	t.Cleanup(cancel)
	return r.WithContext(ctx)
}
