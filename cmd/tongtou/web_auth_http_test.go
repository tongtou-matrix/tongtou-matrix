package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func waveRequest(a *webApp, c *testWebClient, method, path string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	testBrowserRequest(a, r, c)
	return r
}

func tabTicket(t *testing.T, a *webApp, c *testWebClient) string {
	t.Helper()
	w := workbenchRequest(a, "POST", ticketPath, "{}", c)
	var data struct{ Ticket string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Ticket) != 32 {
		t.Fatalf("ticket %d", w.Code)
	}
	return data.Ticket
}

func tabClient(t *testing.T, a *webApp, c *testWebClient, ticket string, want int) *testWebClient {
	t.Helper()
	r := httptest.NewRequest("POST", tabPath, strings.NewReader(`{"ticket":"`+ticket+`"}`))
	testBrowserRequest(a, r, nil)
	r.AddCookie(c.cookie)
	r.Header.Set("X-Tongtou-Instance", c.InstanceID)
	w := recordBrief(a, r)
	if w.Code != want || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("tab %d want %d", w.Code, want)
	}
	child := &testWebClient{cookie: c.cookie}
	if want == 200 && (json.Unmarshal(w.Body.Bytes(), &child.webGrant) != nil || child.InstanceID != c.InstanceID ||
		child.CSRFToken == "" || child.CSRFToken == c.CSRFToken || !child.ExpiresAt.Equal(c.ExpiresAt)) {
		t.Fatal("bad child grant")
	}
	return child
}

func TestWaveCTabAndLogout(t *testing.T) {
	a, now := waveApp(t)
	parent := pairedFor(a)
	other := pairTestClient(a)
	ticket := tabTicket(t, a, parent)
	tabClient(t, a, other, ticket, 401)
	wrong := *parent
	wrong.InstanceID = "wrong"
	tabClient(t, a, &wrong, ticket, 401)
	child := tabClient(t, a, parent, ticket, 200)
	tabClient(t, a, parent, ticket, 401)
	ticket = tabTicket(t, a, parent)
	*now = now.Add(15 * time.Second)
	tabClient(t, a, parent, ticket, 401)
	ticket = tabTicket(t, a, child)
	const snapshot = "/api/v1/snapshot"
	briefStatus(t, webRequest(a, snapshot, child), 200)
	w := workbenchRequest(a, "POST", logoutPath, "{}", parent)
	briefStatus(t, w, 200)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].MaxAge != -1 || cookies[0].Value != "" || !cookies[0].HttpOnly ||
		cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path != "/" {
		t.Fatal("cookie not cleared")
	}
	for _, c := range []*testWebClient{child, parent} {
		briefStatus(t, webRequest(a, snapshot, c), 401)
	}
	tabClient(t, a, child, ticket, 401)
	briefStatus(t, webRequest(a, snapshot, other), 200)
	*now = other.ExpiresAt
	briefStatus(t, webRequest(a, snapshot, other), 401)
}

func TestWaveCPairInput(t *testing.T) {
	a, _ := waveApp(t)
	for _, tc := range []struct {
		body string
		want int
	}{
		{"{}", 400}, {`{"code":"a","code":"b"}`, 400}, {`{"Code":"x"}`, 400},
		{`{"code":"a","extra":0}`, 400}, {`{"code":"x"}{}`, 400}, {strings.Repeat(" ", 1025), 413},
	} {
		briefStatus(t, workbenchRequest(a, "POST", pairPath, tc.body, nil), tc.want)
	}
	for _, name := range []string{"Host", "Origin", "Content-Type"} {
		r := waveRequest(a, nil, "POST", pairPath)
		r.Header.Del(name)
		if name == "Host" {
			r.Host = ""
		}
		if w := recordBrief(a, r); w.Code != 403 && w.Code != 415 {
			t.Fatal(name, w.Code)
		}
	}
	briefStatus(t, workbenchRequest(a, "POST", pairPath+"?q=1", "{}", nil), 400)
	briefStatus(t, workbenchRequest(a, "GET", pairPath, "", nil), 405)
}

func TestWaveCCookie(t *testing.T) {
	for _, tc := range []struct {
		addr   string
		secure bool
	}{{"127.0.0.1:0", false}, {"[::1]:0", true}} {
		a, _ := waveApp(t)
		server := httptest.NewUnstartedServer(a.handler())
		server.Listener.Close()
		ln, err := net.Listen("tcp", tc.addr)
		if err != nil {
			t.Fatal(err)
		}
		server.Listener = ln
		if err = a.bindWeb(ln.Addr().String(), tc.secure); err != nil {
			t.Fatal(err)
		}
		defer a.auth.shutdown()
		if tc.secure {
			server.StartTLS()
		} else {
			server.Start()
		}
		defer server.Close()
		code := issueCode(t, a.auth)
		r, err := http.NewRequest("POST", server.URL+pairPath, strings.NewReader(`{"code":"`+code+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Origin", server.URL)
		r.Header.Set("Content-Type", "application/json")
		resp, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		cookies := resp.Cookies()
		if resp.StatusCode != 200 || len(cookies) != 1 || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("exchange", resp.StatusCode)
		}
		c := cookies[0]
		if c.Name != sessionName+"_"+r.URL.Port() || c.Domain != "" || c.Path != "/" || c.MaxAge != 1800 || !c.HttpOnly ||
			c.SameSite != http.SameSiteStrictMode || c.Secure != tc.secure || len(c.Value) != 43 {
			t.Fatal("cookie attributes")
		}
	}
}

func TestWaveCPairTwoListeners(t *testing.T) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	pair := func() (*webApp, *testWebClient) {
		a := runApp(t, false)
		server := httptest.NewUnstartedServer(a.handler())
		t.Cleanup(server.Close)
		if err := a.bindWeb(server.Listener.Addr().String(), false); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.auth.shutdown)
		server.Start()
		if !strings.HasPrefix(server.URL, "http://127.0.0.1:") {
			t.Fatal("expected IPv4 loopback")
		}
		body := `{"code":"` + issueCode(t, a.auth) + `"}`
		resp := pairHTTP(t, client, a, nil, pairPath, body)
		defer resp.Body.Close()
		c := new(testWebClient)
		if len(resp.Cookies()) != 1 || json.NewDecoder(resp.Body).Decode(&c.webGrant) != nil {
			t.Fatal("missing grant")
		}
		c.cookie = resp.Cookies()[0]
		return a, c
	}
	a, first := pair()
	pairHTTP(t, client, a, first, ticketPath, "{}").Body.Close()
	b, second := pair()
	if first.cookie.Name == second.cookie.Name {
		t.Fatal("cookie collision")
	}
	pairHTTP(t, client, a, first, ticketPath, "{}").Body.Close()
	pairHTTP(t, client, b, second, logoutPath, "{}").Body.Close()
	pairHTTP(t, client, a, first, ticketPath, "{}").Body.Close()
}

func pairHTTP(t *testing.T, client *http.Client, a *webApp, c *testWebClient, path, body string) *http.Response {
	t.Helper()
	r, err := http.NewRequest("POST", a.listenOrigin+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Origin", a.listenOrigin)
	r.Header.Set("Content-Type", "application/json")
	if c != nil {
		c.sign(r)
		r.Header.Del("Cookie") // Only the shared browser jar may supply cookies.
	}
	resp, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		t.Fatal(path, resp.StatusCode)
	}
	return resp
}

func TestWaveCPortCookieGuard(t *testing.T) {
	a, _ := waveApp(t)
	c := pairedFor(a)
	r := waveRequest(a, c, "GET", "/api/v1/snapshot")
	r.AddCookie(&http.Cookie{Name: sessionName + "_22222", Value: "otherSession"})
	text := c.cookie.Value + " otherSession tongtou_session_33333=anotherSession"
	if strings.Contains(scrubWebAuth(r, text), "Session") || strings.Contains(scrubWebAuth(r, text), c.cookie.Value) {
		t.Fatal("session in log")
	}
	r.AddCookie(c.cookie)
	briefStatus(t, recordBrief(a, r), 401)
	briefStatus(t, recordBrief(a, waveRequest(a, c, "GET", "/api/v1/snapshot?"+c.cookie.Name+"=x")), 401)
}

func TestWaveCNoLegacyToken(t *testing.T) {
	a, _ := waveApp(t)
	file := filepath.Join(a.state.dir, "web.token")
	client := pairedFor(a)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("unexpected legacy file")
	}
	old := strings.Repeat("a", 64)
	if err := os.WriteFile(file, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := newConfiguredWebApp("en", a.state.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/snapshot"
	fresh := pairedFor(b)
	defer b.auth.shutdown()
	briefStatus(t, webRequest(b, path, fresh), 200)
	briefStatus(t, webRequest(b, path, client), 401)
	for key, value := range map[string]string{"Authorization": "Bearer " + old, "X-Tongtou-Token": old, "X-Tongtou-Peer-Token": old} {
		for _, c := range []*testWebClient{nil, fresh} {
			r := waveRequest(b, c, "GET", path)
			r.Header.Set(key, value)
			briefStatus(t, recordBrief(b, r), 401)
		}
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != old {
		t.Fatal("legacy file modified")
	}
}

func TestWaveCOriginAndPeer(t *testing.T) {
	a, _ := waveApp(t)
	c := pairedFor(a)
	for _, ref := range []string{"", a.listenOrigin + "/other", a.listenOrigin + ".invalid/", "http://localhost:17788/", a.listenOrigin + "/"} {
		r := waveRequest(a, c, "GET", "/api/v1/snapshot")
		r.Header.Del("Origin")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Referer", ref)
		want := 403
		if ref == a.listenOrigin+"/" {
			want = 200
		}
		briefStatus(t, recordBrief(a, r), want)
	}
	for _, key := range []string{"Origin", "Cookie", "X-Tongtou-CSRF", "Sec-Fetch-Mode", "Authorization", "Referer", "X-Tongtou-Instance", "X-Tongtou-Request"} {
		r := waveRequest(a, nil, "POST", peerPath)
		r.Header.Del("Origin")
		r.Header.Set("X-Tongtou-Peer-Token", strings.Repeat("b", 64))
		r.Header.Set(key, "x")
		briefStatus(t, recordBrief(a, r), 403)
	}
	for _, path := range []string{"/api//v1/events", "/api/v1/../events", "/api/v1%2fevents", "/api/v1/events?token=old"} {
		w := recordBrief(a, waveRequest(a, c, "GET", path))
		if w.Code != 401 && w.Code != 403 {
			t.Fatal("noncanonical request", w.Code)
		}
	}
}
