package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var errB02Fault = errors.New("injected B-02 WAL sync failure")

func b02Fault(t *testing.T, nth int) func() {
	t.Helper()
	var n atomic.Int32
	return brand.SetDurabilityHooks(brand.DurabilityHooks{BeforeFileSync: func(p string) error {
		if strings.HasSuffix(p, ".wal") && filepath.Base(filepath.Dir(p)) == b02Folder && n.Add(1) == int32(nth) {
			return errB02Fault
		}
		return nil
	}})
}

func b02TestEntry(t *testing.T, dir, kind string, hook func()) {
	t.Helper()
	if b02OtherEntry(t, dir, kind, hook) {
		return
	}
	a := parityApp(t, dir)
	a.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
		hook()
		emit("confirmed response", false)
		return nil
	}
	if kind == "peer" {
		b02TestDelegate(t, a)
		return
	}
	path := "/api/v1/stream"
	body := `{"thread_id":"th-guard","command_id":"turn","prompt":"review this","seats":[{"role":"lead","route":"cli:grok"}]}`
	handler := a.serveStream
	switch kind {
	case "desktop":
		handler = desktopBusinessRoutes(a)[path][http.MethodPost]
	case "handoff":
		path, handler = "/api/v1/handoff", a.serveHandoff
		body = `{"thread_id":"th-guard","command_id":"turn","from_role":"lead","to_role":"deputy_a","to_route":"cli:grok","content":"review this"}`
	}
	if rec := postJSON(handler, path, body); rec.Code != 200 {
		t.Fatalf("entry rejected: %d %s", rec.Code, rec.Body)
	}
}

func b02TestDelegate(t *testing.T, a *webApp) {
	t.Helper()
	a.listenAddr = "127.0.0.1:17788"
	byRoute := map[string]studioModel{}
	for _, m := range a.studio.models() {
		byRoute[m.Route] = m
	}
	rec := httptest.NewRecorder()
	in := streamRequest{
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "sim:offline"}},
	}
	s := a.maybeOpenLeadPeerBridge(t.Context(), &sseWriter{w: rec, flush: rec}, "th-guard", "run-guard", "en", "", in, byRoute, nil)
	if s == nil {
		t.Fatal("missing bridge")
	}
	defer a.closeLeadPeerBridge(s)
	if _, code, err := s.dispatchPeers(t.Context(), "deputy_a", "review this"); code != 200 || err != nil {
		t.Fatalf("bridge: %d %v", code, err)
	}
}

func TestB02InvalidRequestNeverDispatched(t *testing.T) {
	dir := testStateDir(t)
	never := func() (b02Result, error) { t.Fatal("invalid request dispatched"); return b02Result{}, nil }
	for _, e := range []b02Effect{
		{Dir: dir, Entry: "cli", Target: "seat"},
		{Dir: dir, Entry: "cli", Target: "seat", Payload: make(chan int)},
		{Dir: dir, Entry: "cli", Session: "bad\nname", Target: "seat", Payload: "prompt"},
		{Dir: "relative", Entry: "cli", Target: "seat", Payload: "prompt"},
	} {
		if err := b02Dispatch(e, never); err == nil {
			t.Fatal("invalid request accepted")
		}
	}
	if err := b02Dispatch(b02Effect{}, nil); err == nil {
		t.Fatal("nil callback accepted")
	}
	if rows, err := b02Scan(dir); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected entries: %v %v", rows, err)
	}
}

func TestB02DispatchEntryDurability(t *testing.T) {
	for _, kind := range []string{"web", "desktop", "handoff", "peer"} {
		for n := range 4 {
			t.Run(fmt.Sprintf("%s/sync%d", kind, n), func(t *testing.T) {
				dir := testStateDir(t)
				var calls atomic.Int32
				hook := func() {
					calls.Add(1)
					rows, err := b02Scan(dir)
					if err != nil || len(rows) != 1 || rows[0].Effect != protocol.PhaseUnknown {
						t.Errorf("external call before durable start: %+v %v", rows, err)
					}
				}
				restore := b02Fault(t, n)
				defer restore()
				b02TestEntry(t, dir, kind, hook)
				checkB02RunJournal(t, dir, "th-guard", n)
				rows, err := b02Scan(dir)
				wantRows, wantCalls := 0, int32(0)
				if n >= 2 {
					wantRows = 1
				}
				if n == 0 || n == 3 {
					wantCalls = 1
				}
				if err != nil || len(rows) != wantRows {
					t.Fatalf("unresolved: %+v %v", rows, err)
				}
				if n != 1 {
					b02TestEntry(t, dir, kind, hook)
				}
				if calls.Load() != wantCalls {
					t.Fatalf("external calls: %d", calls.Load())
				}
			})
		}
	}
}
