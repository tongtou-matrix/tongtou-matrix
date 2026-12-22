package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamModePersistExistingTrioOnTwoSeatOmit(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
		emit("draft "+spec.Role, false)
		return nil
	}

	tid := "th-k301exist01"
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "turn-seed", RunID: "run-seed", Prompt: "seed trio", Mode: "trio",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "sim:offline", Status: "done", Output: "lead seed"},
			{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "a seed"},
			{Role: "deputy_b", Route: "sim:offline", Status: "done", Output: "b seed"},
		},
	})

	twoSeatOmit := `{
		"thread_id":"` + tid + `",
		"prompt":"continue two speaking seats",
		"seats":[
			{"role":"lead","route":"sim:offline"},
			{"role":"deputy_a","route":"sim:offline"}
		]
	}`
	rec := httptest.NewRecorder()
	app.serveStream(rec, httptest.NewRequest(http.MethodPost, "/api/v1/stream", bytes.NewBufferString(twoSeatOmit)))
	if rec.Code != http.StatusOK {
		t.Fatalf("existing trio stream status %d: %s", rec.Code, rec.Body.String())
	}
	sseOut := rec.Body.String()
	metaMode := sseMetaMode(t, sseOut)
	if metaMode != "trio" {
		t.Fatalf("SSE meta.mode = %q, want trio; sse:\n%s", metaMode, sseOut)
	}

	live := app.studio.getThread(tid)
	if live == nil || live.Mode != "trio" {
		t.Fatalf("live thread.Mode = %+v, want trio", live)
	}
	if len(live.Turns) != 2 || live.Turns[1].Mode != "trio" {
		t.Fatalf("saved turn.Mode = %+v, want trio on second turn", live.Turns)
	}

	reloaded, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	reopened := reloaded.studio.getThread(tid)
	if reopened == nil || reopened.Mode != "trio" {
		t.Fatalf("reopened thread.Mode = %+v, want trio", reopened)
	}
	if len(reopened.Turns) != 2 || reopened.Turns[1].Mode != "trio" {
		t.Fatalf("reopened turn.Mode = %+v, want trio", reopened.Turns)
	}

	fresh := `{
		"prompt":"new two speaking seats",
		"seats":[
			{"role":"lead","route":"sim:offline"},
			{"role":"deputy_a","route":"sim:offline"}
		]
	}`
	freshRec := httptest.NewRecorder()
	app.serveStream(freshRec, httptest.NewRequest(http.MethodPost, "/api/v1/stream", bytes.NewBufferString(fresh)))
	if freshRec.Code != http.StatusOK {
		t.Fatalf("new session stream status %d: %s", freshRec.Code, freshRec.Body.String())
	}
	freshSSE := freshRec.Body.String()
	if got := sseMetaMode(t, freshSSE); got != "dual" {
		t.Fatalf("new-session SSE meta.mode = %q, want dual; sse:\n%s", got, freshSSE)
	}
	freshTID := sseMetaThreadID(t, freshSSE)
	freshTh := app.studio.getThread(freshTID)
	if freshTh == nil || freshTh.Mode != "dual" {
		t.Fatalf("new-session thread.Mode = %+v, want dual", freshTh)
	}
	if len(freshTh.Turns) != 1 || freshTh.Turns[0].Mode != "dual" {
		t.Fatalf("new-session turn.Mode = %+v, want dual", freshTh.Turns)
	}
}

func sseMetaMode(t *testing.T, raw string) string {
	t.Helper()
	var payload struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal([]byte(sseEventData(t, raw, "meta")), &payload); err != nil {
		t.Fatalf("decode meta: %v in %s", err, raw)
	}
	return payload.Mode
}

func sseMetaThreadID(t *testing.T, raw string) string {
	t.Helper()
	var payload struct {
		ThreadID string `json:"thread_id"`
	}
	if err := json.Unmarshal([]byte(sseEventData(t, raw, "meta")), &payload); err != nil {
		t.Fatalf("decode meta thread_id: %v in %s", err, raw)
	}
	return payload.ThreadID
}

func sseEventData(t *testing.T, raw, event string) string {
	t.Helper()
	marker := "event: " + event + "\ndata: "
	i := strings.Index(raw, marker)
	if i < 0 {
		t.Fatalf("missing SSE event %q in %s", event, raw)
	}
	rest := raw[i+len(marker):]
	if j := strings.Index(rest, "\n"); j >= 0 {
		return rest[:j]
	}
	return rest
}
