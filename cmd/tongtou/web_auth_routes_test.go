package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type routeInventory map[string]bool

func (m routeInventory) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	if m[pattern] {
		panic("duplicate registered route: " + pattern)
	}
	m[pattern] = true
}

func browserInventory() routeInventory {
	routes := routeInventory{}
	for method, list := range map[string]string{
		"GET": `ledger/unclosed snapshot diff events catalog models lineup charter quotas models/gateways security/selfcheck mcp-snippet
 workspace workspace/files workspace/browse studio/git/hunks threads threads/get history briefs briefs/get briefs/providers
 processes tests/evidence worktrees autonomous`,
		"POST": `ledger/pending ledger/seat-report stream crossexam handoff synthesize demo/run demo/tamper redact provenance/check run/preview run/commit run/seal
 mcp/selfcheck pack verify workspace workspace/revert studio/git/hunk/revert studio/editor/open studio/pr-reply/draft worktrees
 seat/swap models/cli-bind models/gateways session/keys security/panic-wipe threads/delete threads/clear-seat stream/stop decompose lifecycle/close-step
 transcript/export transcript/purge-preview transcript/purge briefs/preview briefs/commit processes/kill tests/run autonomous
 autonomous/kill-all ollama/confirm auth/logout auth/tab-ticket`,
		"DELETE": "worktrees models/gateways session/keys",
	} {
		for _, p := range strings.Fields(list) {
			routes[method+" /api/v1/"+p] = true
		}
	}
	for method, list := range map[string]string{
		"GET":    "processes tests/evidence worktrees autonomous",
		"POST":   "processes/kill tests/run worktrees autonomous autonomous/kill-all studio/pr-reply/draft",
		"DELETE": "worktrees",
	} {
		for _, p := range strings.Fields(list) {
			routes[method+" /api/"+p] = true
		}
	}
	return routes
}

func TestWaveCAllRegisteredRoutes(t *testing.T) {
	a, _ := waveApp(t)
	got := routeInventory{}
	a.registerAPI(got)
	want := browserInventory()
	for pattern := range got {
		if !want[pattern] {
			t.Errorf("unclassified %s", pattern)
		}
	}
	t.Logf("%d browser routes", len(got))
	c := pairedFor(a)
	for pattern := range want {
		t.Run(pattern, func(t *testing.T) {
			if !got[pattern] {
				t.Fatal("missing registered route")
			}
			method, path, _ := strings.Cut(pattern, " ")
			checkRoute(t, a, c, method, path)
		})
	}
}

func checkRoute(t *testing.T, a *webApp, c *testWebClient, method, path string) {
	t.Helper()
	calls := 0
	h := a.guardAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if webIdentityFrom(r.Context()).life == nil {
			t.Error("no page identity")
		}
		w.WriteHeader(204)
	}))
	check := func(r *http.Request, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("guard status %d want %d", w.Code, want)
		}
	}
	req := func() *http.Request { return waveRequest(a, c, method, path) }
	for _, name := range []string{"Cookie", "X-Tongtou-CSRF", "X-Tongtou-Request", "X-Tongtou-Instance", "Origin"} {
		status := 401
		if name == "Origin" {
			status = 403
		}
		r := req()
		r.Header.Del(name)
		check(r, status)
		r = req()
		r.Header.Add(name, r.Header.Get(name))
		check(r, status)
		r = req()
		r.Header.Set(name, "wrong")
		check(r, status)
	}
	for _, host := range []string{"", "localhost:17788", "127.0.0.1:1234"} {
		r := req()
		r.Host = host
		check(r, 403)
	}
	r := req()
	r.RemoteAddr = "192.0.2.1:12345"
	check(r, 403)
	r = req()
	check(r, 204)
	check(r, 409)
	if calls != 1 {
		t.Fatal("business handler entered", calls)
	}
}

func TestWaveCSessionStreams(t *testing.T) {
	a, _ := waveApp(t)
	for _, path := range []string{"events", "stream", "handoff", "crossexam", "synthesize"} {
		t.Run(path, func(t *testing.T) {
			c := pairTestClient(a)
			started := make(chan struct{})
			finished := make(chan struct{})
			h := a.guardAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte("first"))
				close(started)
				<-r.Context().Done()
				w.Write([]byte("late"))
			}))
			method := "POST"
			if path == "events" {
				method = "GET"
			}
			r := waveRequest(a, c, method, "/api/v1/"+path)
			w := httptest.NewRecorder()
			go func() { defer close(finished); h.ServeHTTP(w, r) }()
			awaitStream(t, started)
			briefStatus(t, workbenchRequest(a, "POST", logoutPath, "{}", c), 200)
			awaitStream(t, finished)
			if w.Body.String() != "first" {
				t.Fatal("late frame after logout")
			}
		})
	}
}

func awaitStream(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stream transition timed out")
	}
}

func TestWaveCPageScopedApprovals(t *testing.T) {
	a, _ := waveApp(t)
	c := pairedFor(a)
	child := tabClient(t, a, c, tabTicket(t, a, c), 200)
	input := runInput{Route: "sim:offline", Prompt: "Sample"}
	card := runCard(t, a, input)
	raw, err := json.Marshal(commitRequest{input, card.ID, true})
	if err != nil {
		t.Fatal(err)
	}
	briefStatus(t, workbenchRequest(a, "POST", "run/commit", string(raw), child), 409)
	briefStatus(t, workbenchRequest(a, "POST", "run/commit", string(raw), c), 200)
}
