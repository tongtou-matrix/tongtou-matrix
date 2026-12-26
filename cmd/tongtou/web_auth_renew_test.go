package main

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestW5ActionInventory(t *testing.T) {
	for pattern := range browserInventory() {
		method, path, _ := strings.Cut(pattern, " ")
		want := method != "GET" && path != ticketPath && path != logoutPath
		if webBusinessAction(method, path) != want {
			t.Errorf("renewal policy for %s", pattern)
		}
	}
	for _, p := range []string{peerPath, pairPath, tabPath, "/api/v1/events", "/api/v1/heartbeat", "/api/v1/unregistered"} {
		if webBusinessAction("POST", p) {
			t.Errorf("unexpected action %s", p)
		}
	}
}

func checkRenewed(t *testing.T, w *httptest.ResponseRecorder, c *testWebClient, end time.Time, age int) {
	t.Helper()
	res := w.Result()
	got, err := time.Parse(time.RFC3339Nano, res.Header.Get("X-Tongtou-Session-Expires"))
	if w.Code/100 != 2 || err != nil || !got.Equal(end) {
		t.Fatalf("status %d expiry %s, want %s", w.Code, got, end)
	}
	cs := res.Cookies()
	if len(cs) != 1 || cs[0].Name != c.cookie.Name || cs[0].Value != c.cookie.Value ||
		cs[0].MaxAge != age || cs[0].Path != "/" || cs[0].Domain != "" || !cs[0].HttpOnly ||
		cs[0].SameSite != http.SameSiteStrictMode || cs[0].Secure != c.cookie.Secure {
		t.Fatal("incorrect renewal cookie")
	}
}

func TestW5DelayedActionCannotSupersedeOrRevive(t *testing.T) {
	a, now := waveApp(t)
	c := pairedFor(a)
	for _, logout := range []bool{false, true} {
		*now = now.Add(time.Minute)
		slow := httptest.NewRecorder()
		h := a.guardAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// A second signed request finishes before the first response.
			*now = now.Add(time.Minute)
			if logout {
				briefStatus(t, workbenchRequest(a, "POST", logoutPath, "{}", c), 200)
			} else {
				fast := httptest.NewRecorder()
				a.guardAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusNoContent)
				})).ServeHTTP(fast, waveRequest(a, c, "DELETE", "/api/v1/session/keys"))
				briefStatus(t, fast, http.StatusNoContent)
				checkRenewed(t, fast, c, now.Add(30*time.Minute), 1800)
			}
			w.WriteHeader(200)
		}))
		h.ServeHTTP(slow, waveRequest(a, c, "POST", "/api/v1/pack"))
		if slow.Header().Get(webExpiryHeader) != "" || slow.Header().Get("Set-Cookie") != "" {
			t.Fatal("late response reissued session credentials")
		}
	}
	briefStatus(t, webRequest(a, "/api/v1/snapshot", c), 401)
}

func TestSlidingIdleAndHardCap(t *testing.T) {
	a, now := waveApp(t)
	parent := pairedFor(a)
	child := tabClient(t, a, parent, tabTicket(t, a, parent), 200)
	if !parent.CreatedAt.Equal(*now) || !child.CreatedAt.Equal(parent.CreatedAt) ||
		!child.ExpiresAt.Equal(now.Add(30*time.Minute)) {
		t.Fatal("incorrect initial grant")
	}
	hard := now.Add(12 * time.Hour)
	for i := range 35 {
		*now = now.Add(20 * time.Minute)
		c := []*testWebClient{parent, child}[i%2]
		w := workbenchRequest(a, "POST", "redact", `{"text":"sample"}`, c)
		// At 11h40m, the final extension has only 20 minutes left.
		end := now.Add(30 * time.Minute)
		if end.After(hard) {
			end = hard
		}
		checkRenewed(t, w, c, end, int(end.Sub(*now)/time.Second))
	}
	*now = hard.Add(-time.Second)
	briefStatus(t, webRequest(a, "/api/v1/snapshot", child), 200)
	ticket := tabTicket(t, a, child)
	*now = hard
	for _, c := range []*testWebClient{parent, child} {
		briefStatus(t, workbenchRequest(a, "POST", "redact", `{"text":"late"}`, c), 401)
	}
	tabClient(t, a, parent, ticket, 401)
}

func TestW5RejectAndPollNeverRenew(t *testing.T) {
	a, now := waveApp(t)
	c := pairedFor(a)
	*now = now.Add(29 * time.Minute)
	check := func(w *httptest.ResponseRecorder, status int) {
		t.Helper()
		briefStatus(t, w, status)
		if w.Header().Get(webExpiryHeader) != "" || w.Header().Get("Set-Cookie") != "" {
			t.Fatal("unexpected renewal")
		}
	}
	h := a.guardAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		if r.URL.Path == "/api/v1/events" {
			w.Write([]byte(": heartbeat\n\n"))
			w.(http.Flusher).Flush()
		}
	}))
	for _, name := range []string{"quotas", "snapshot", "events", "processes", "models"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, waveRequest(a, c, "GET", "/api/v1/"+name))
		check(w, 200)
	}
	passive := waveRequest(a, c, "POST", "/api/v1/workspace")
	passive.Header.Set("X-Tongtou-User-Initiated", "0")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, passive)
	check(w, 200)
	check(workbenchRequest(a, "POST", ticketPath, "{}", c), 200)
	check(workbenchRequest(a, "POST", "stream", "{}", c), 400)
	check(workbenchRequest(a, "POST", "missing", "{}", c), 404)
	r := waveRequest(a, c, "POST", "/api/v1/redact")
	r.Header.Set("Content-Type", "text/plain")
	check(recordBrief(a, r), 415)
	check(recordBrief(a, r), 409)
	for field, status := range map[string]int{"Origin": 403, "X-Tongtou-CSRF": 401, "X-Tongtou-Request": 401} {
		r := waveRequest(a, c, "POST", "/api/v1/redact")
		r.Header.Del(field)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		check(w, status)
	}
	*now = c.ExpiresAt
	check(webRequest(a, "/api/v1/snapshot", c), 401)
}

func TestW5StreamRenewsOnce(t *testing.T) {
	a, now := waveApp(t)
	c := pairedFor(a)
	*now = now.Add(15 * time.Minute)
	deadline := now.Add(30 * time.Minute)
	h := a.guardAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("event: meta\n\n"))
		w.(http.Flusher).Flush()
		*now = now.Add(20 * time.Minute)
		w.Write([]byte(": heartbeat\n\n"))
		w.(http.Flusher).Flush()
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, waveRequest(a, c, "POST", "/api/v1/stream"))
	checkRenewed(t, w, c, deadline, 1800)
	briefStatus(t, webRequest(a, "/api/v1/snapshot", c), 200)
	*now = deadline
	briefStatus(t, webRequest(a, "/api/v1/snapshot", c), 401)
}

func TestW5SessionTimerCancelsEveryPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, err := newWebAuth(time.Now, rand.Reader, true)
		if err != nil {
			t.Fatal(err)
		}
		defer g.shutdown()
		cookie, grant, status := g.exchange(issueCode(t, g))
		if status != 200 {
			t.Fatal(status)
		}
		c := &testWebClient{cookie, grant}
		auth := func(c *testWebClient) webIdentity {
			r := httptest.NewRequest("POST", "/api/v1/pack", nil)
			c.sign(r)
			id, status := g.authenticate(r)
			if status != 200 {
				t.Fatal(status)
			}
			return id
		}
		parent := auth(c)
		ticket, _ := g.issueTab(parent)
		childGrant, _ := g.redeemTab(cookie.Value, ticket)
		child := auth(&testWebClient{cookie, childGrant})
		time.Sleep(20 * time.Minute)
		w := httptest.NewRecorder()
		g.renew(w, child, cookie.Value, time.Now())
		checkRenewed(t, w, c, time.Now().Add(30*time.Minute), 1800)
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if parent.life.Err() != nil || child.life.Err() != nil {
			t.Fatal("old page timeout survived session renewal")
		}
		time.Sleep(20 * time.Minute)
		synctest.Wait()
		if parent.life.Err() == nil || child.life.Err() == nil || len(g.sessions) != 0 {
			t.Fatal("expiry without traffic left live pages")
		}
	})
}
