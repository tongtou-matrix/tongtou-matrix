package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func TestCLIBindTicket(t *testing.T) {
	var b bindingTickets
	models := []studioModel{{Route: "cli:codex", Group: "cli", installation: installation{DiscoveryState: "approval_required", Evidence: "fixture"}}}
	owner := [32]byte{1}
	issue := func() bindRequest {
		b.issue(owner, "workspace", models)
		return bindRequest{models[0].Route, models[0].CandidateID, models[0].Generation}
	}
	req := issue()
	if req.ID == "" || req.Generation == "" {
		t.Fatal("missing candidate")
	}
	if _, ok := b.consume([32]byte{2}, "workspace", req); ok {
		t.Fatal("page")
	}
	if _, ok := b.consume(owner, "other", req); ok {
		t.Fatal("workspace")
	}
	stale := req
	stale.Generation += "x"
	if _, ok := b.consume(owner, "workspace", stale); ok {
		t.Fatal("generation")
	}
	var n atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, ok := b.consume(owner, "workspace", req); ok {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatal("ticket consumption", n.Load())
	}
	req = issue()
	old := b.pending[req.ID]
	old.until = time.Now()
	b.pending[req.ID] = old
	if _, ok := b.consume(owner, "workspace", req); ok {
		t.Fatal("expired")
	}
}

func TestCLIBindHTTP(t *testing.T) {
	a, _ := waveApp(t)
	c := pairedFor(a)
	for _, tc := range []struct {
		body     string
		explicit int
		want     int
	}{
		{"{}", 0, 403}, {"{}", 2, 403}, {`{"path":"untrusted"}`, 1, 400}, {`{"sha256":"fake"}`, 1, 400},
		{`{"route":"cli:grok","candidate_id":"gone","generation":"old"}`, 1, 409},
	} {
		r := httptest.NewRequest("POST", "/api/v1/models/cli-bind", strings.NewReader(tc.body))
		testBrowserRequest(a, r, c)
		for range tc.explicit {
			r.Header.Add("X-Tongtou-User-Initiated", "1")
		}
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("got %d want %d", w.Code, tc.want)
		}
	}
}
func TestCLIBindDiscovery(t *testing.T) {
	for _, name := range []string{"agy", "grok", "claude", "kimi"} {
		if cmd := platformInstall(name, "windows", ""); !strings.HasPrefix(cmd, "irm https://") || !strings.HasSuffix(cmd, ".ps1 | iex") {
			t.Fatal(cmd)
		}
	}
	a, _ := waveApp(t)
	c := pairedFor(a)
	old := bladeExecStatus
	t.Cleanup(func() { bladeExecStatus = old })
	var calls atomic.Int32
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) { calls.Add(1); return "", 1, nil }
	for _, q := range []string{"", "?discovery=refresh", "?discovery=refresh&rescan=1"} {
		r := httptest.NewRequest("GET", "/api/v1/models"+q, nil)
		testBrowserRequest(a, r, c)
		r.Header.Set("X-Tongtou-User-Initiated", "1")
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		want := 200
		if strings.Contains(q, "rescan") {
			want = 400
		}
		if w.Code != want || calls.Load() != 0 {
			t.Fatal(w.Code, calls.Load())
		}
	}
}

func TestCLIBindPairedOnce(t *testing.T) {
	a, _ := waveApp(t)
	client := pairedFor(a)
	page := webIdentity{session: webFP("sid", client.cookie.Value), page: webFP("page", client.CSRFToken), life: t.Context()}
	ctx, stop := page.watch(t.Context())
	defer stop()
	dir := a.studio.getWorkspace()
	models := []studioModel{{Route: "cli:grok", Group: "cli", installation: installation{
		DiscoveryState: "approval_required", Evidence: "test", detail: adapter.Discovery{Fingerprint: "server-only"},
	}}}
	b := &a.studio.bindings
	b.issue(webOwner(ctx), dir, models)
	calls := 0
	b.persist = func(d adapter.Discovery, got string) error {
		if d.Fingerprint != "server-only" || got != dir {
			t.Fatal("lost server discovery")
		}
		calls++
		return nil
	}
	body, err := json.Marshal(bindRequest{models[0].Route, models[0].CandidateID, models[0].Generation})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{200, 409} {
		r := httptest.NewRequest("POST", "/api/v1/models/cli-bind", strings.NewReader(string(body)))
		testBrowserRequest(a, r, client)
		r.Header.Set("X-Tongtou-User-Initiated", "1")
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		if w.Code != want || calls != 1 {
			t.Fatal(w.Code, calls)
		}
	}
}

func TestCLIBindDirectedDispatch(t *testing.T) {
	a, _ := waveApp(t)
	a.execSeatHook = nil
	models := map[string]studioModel{"cli:agy": {Group: "cli", Installed: true, installation: installation{DiscoveryState: "available", Eligible: true}}, "cli:grok": {Group: "cli", installation: installation{DiscoveryState: "approval_required"}}}
	in := streamRequest{Mode: "dual", Seats: []streamSeatReq{{Role: "lead", Route: "cli:agy"}}, PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "cli:grok"}}}
	if !a.readyStreamSeats(httptest.NewRecorder(), models, in) {
		t.Fatal("directed turn refused")
	}
	in.Seats, in.PeerSeats = in.PeerSeats, in.Seats
	if a.readyStreamSeats(httptest.NewRecorder(), models, in) {
		t.Fatal("unapproved target")
	}
}
