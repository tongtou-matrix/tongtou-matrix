package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func reviewTestApp(t *testing.T) *webApp {
	t.Helper()
	t.Setenv("TONGTOU_DISABLE_BRIEF_REVIEW", "0")
	t.Setenv("TONGTOU_DEEPSEEK_API_KEY", "fixture-one")
	t.Setenv("TONGTOU_QWEN_API_KEY", "fixture-two")
	app := makeBriefTestApp(t)
	briefTestRequireStore(t, app.state.dir)
	app.briefs.reviewRunner = func(context.Context, briefSeatDispatch) (briefSeatResult, error) {
		t.Error("unexpected dispatch")
		return briefSeatResult{}, errBriefUnknownOutcome
	}
	return app
}

func reviewTestSeats() []streamSeatReq {
	return []streamSeatReq{
		{Role: "lead", Route: "api:deepseek", Model: "deepseek-chat"},
		{Role: "deputy_a", Route: "api:qwen", Model: "qwen-plus"},
	}
}

func reviewPreview(t *testing.T, app *webApp, seats []streamSeatReq, budget float64, targets ...string) briefCommitRequest {
	t.Helper()
	in := map[string]any{
		"direction": "inbound", "text": "external research sk-" + "synthetic00000001",
		"readonly_seats": seats, "target_providers": targets,
	}
	if budget > 0 {
		in["budget_cap"] = budget
	} else {
		budget = defaultBriefBudget
	}
	got := briefObject(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview", in)))
	id, _ := got["preview_id"].(string)
	if id == "" || got["budget_cap"] != budget || got["sha256_16"] != briefDigest(got["text"].(string))[:16] {
		t.Fatal("missing or inconsistent frozen preview")
	}
	frozen, _ := got["readonly_seats"].([]any)
	if len(frozen) != len(seats) {
		t.Fatal("wrong frozen seat count")
	}
	for i, raw := range frozen {
		seat := raw.(map[string]any)
		if seat["permission"] != "read_only" || seat["route"] != seats[i].Route || seat["role"] != seats[i].Role {
			t.Fatal("preview does not match selected seats")
		}
	}
	return briefCommitRequest{PreviewID: id, Action: "review", RequestID: "review-1", ReadonlySeats: seats}
}

func reviewCommit(app *webApp, in briefCommitRequest) *httptest.ResponseRecorder {
	return recordBrief(app, briefRequest(app, http.MethodPost, "/commit", in))
}

func reviewResult(t *testing.T, w *httptest.ResponseRecorder) briefReceipt {
	t.Helper()
	briefStatus(t, w, http.StatusOK)
	var got briefReceipt
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Action != "review" || redact.VerifyCleanFinalBytes(w.Body.Bytes()) != nil {
		t.Fatal("expected clean review receipt")
	}
	return got
}

func TestBriefReviewBlindDispatchAndReplay(t *testing.T) {
	app := reviewTestApp(t)
	in := reviewPreview(t, app, reviewTestSeats(), 2, "deepseek", "qwen")
	var calls []briefSeatDispatch
	app.briefs.reviewRunner = func(_ context.Context, req briefSeatDispatch) (briefSeatResult, error) {
		calls = append(calls, req)
		wire, err := json.Marshal(req)
		if err != nil || redact.VerifyCleanFinalBytes(wire) != nil || req.Permission != "read_only" {
			t.Error("unsafe outbound review")
		}
		for _, word := range []string{"untrusted", "blind", "tool", "shell", "diff", "file"} {
			if !strings.Contains(strings.ToLower(req.System), word) {
				t.Errorf("system instruction lacks %q", word)
			}
		}
		if !strings.Contains(req.Prompt, "external research") || !strings.Contains(req.Prompt, "[REDACTED]") ||
			bytes.Contains(wire, []byte("private opinion")) {
			t.Error("incorrect redaction or leaked peer result")
		}
		return briefSeatResult{Summary: "private opinion from " + req.Role}, nil
	}
	w := reviewCommit(app, in)
	got := reviewResult(t, w)
	if got.State != "done" || got.ReviewGrade != "cross_vendor_blind" || got.ModelCalls != 2 ||
		len(calls) != 2 || len(got.DispatchLedger) != 2 {
		t.Fatalf("state=%s grade=%s calls=%d ledger=%v", got.State, got.ReviewGrade, len(calls), got.DispatchLedger)
	}
	for i, seat := range in.ReadonlySeats {
		key := got.ID + ":blind_review:" + seat.Role
		entry := got.DispatchLedger[key]
		if calls[i].IdempotencyKey != key || entry.Role != seat.Role || entry.State != "done" ||
			entry.Provider != calls[i].Provider || entry.Summary != "private opinion from "+seat.Role {
			t.Errorf("incorrect ledger entry for %s", key)
		}
	}
	restarted := reviewTestApp(t)
	restarted.state, restarted.studio = app.state, app.studio
	if replay := reviewCommit(restarted, in); !bytes.Equal(w.Body.Bytes(), replay.Body.Bytes()) {
		t.Fatal("replay after restart did not return the original receipt")
	}
	in.RequestID = "different"
	briefStatus(t, reviewCommit(app, in), 404)
}

func TestBriefReviewPreviewDrift(t *testing.T) {
	for _, drift := range []string{"workspace", "seat", "revision", "expiry", "generation", "session", "budget", "targets"} {
		t.Run(drift, func(t *testing.T) {
			app := reviewTestApp(t)
			in := reviewPreview(t, app, reviewTestSeats(), 2)
			want := 409
			switch drift {
			case "workspace":
				if _, err := app.studio.setWorkspace(briefTestDir(t)); err != nil {
					t.Fatal(err)
				}
			case "seat":
				in.ReadonlySeats[1].Model = "qwen-max"
			case "revision":
				if err := os.WriteFile(filepath.Join(app.studio.workspace, "change"), []byte("drift"), 0600); err != nil {
					t.Fatal(err)
				}
			case "expiry":
				p := app.briefs.previews[in.PreviewID]
				p.expiresAt = time.Now().Add(-time.Second)
				app.briefs.previews[in.PreviewID] = p
				want = 410
			case "generation":
				app.briefs.generation++
			case "session":
				app.token = strings.Repeat("b", 64)
			case "budget":
				cap := 3.0
				in.BudgetCap = &cap
			case "targets":
				in.TargetProviders = []string{"deepseek"}
			}
			briefStatus(t, reviewCommit(app, in), want)
		})
	}
}

func TestBriefReviewUnknownStopsRemainingSeats(t *testing.T) {
	for _, outcome := range []error{errBriefUnknownOutcome, context.DeadlineExceeded, context.Canceled, errors.New("unverified billing")} {
		t.Run(outcome.Error(), func(t *testing.T) {
			app := reviewTestApp(t)
			in := reviewPreview(t, app, reviewTestSeats(), 2)
			calls := 0
			app.briefs.reviewRunner = func(_ context.Context, req briefSeatDispatch) (briefSeatResult, error) {
				calls++
				if req.Role != "lead" {
					t.Error("called second seat")
				}
				return briefSeatResult{}, outcome
			}
			for range 2 {
				got := reviewResult(t, reviewCommit(app, in))
				if got.State != "unknown" || !got.NeedsReconciliation || got.ModelCalls != 1 || calls != 1 {
					t.Fatalf("ambiguous outcome: state=%s calls=%d", got.State, calls)
				}
			}
		})
	}
}

func TestBriefReviewGatesAndGrades(t *testing.T) {
	pair := reviewTestSeats()
	same := reviewTestSeats()
	same[1].Route, same[1].Model = same[0].Route, "deepseek-reasoner"
	for _, tc := range []struct {
		name                 string
		seats                []streamSeatReq
		targets              []string
		budget               float64
		state, grade, reason string
		calls                int
	}{
		{"none", nil, nil, 2, "blocked", "no_eligible_seats", "", 0},
		{"single", pair[:1], nil, 0, "done", "single_reviewer", "", 1},
		{"same vendor", same, nil, 2, "done", "same_vendor_warning", "", 2},
		{"unauthorized second seat", pair, []string{"deepseek"}, 2, "blocked", "", "unauthorized_destination", 0},
		{"default cap", pair, nil, 0, "blocked", "", "budget_exceeded", 1},
		{"fractional cap", pair, nil, 0.5, "blocked", "", "budget_exceeded", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := reviewTestApp(t)
			calls := 0
			app.briefs.reviewRunner = func(context.Context, briefSeatDispatch) (briefSeatResult, error) {
				calls++
				return briefSeatResult{Summary: "reviewed"}, nil
			}
			in := reviewPreview(t, app, tc.seats, tc.budget, tc.targets...)
			got := reviewResult(t, reviewCommit(app, in))
			if got.State != tc.state || got.ModelCalls != calls || calls != tc.calls ||
				tc.grade != "" && got.ReviewGrade != tc.grade || tc.reason != "" && got.StopReason != tc.reason {
				t.Fatalf("state=%s grade=%s calls=%d reason=%s", got.State, got.ReviewGrade, calls, got.StopReason)
			}
		})
	}
}

func TestBriefReviewKillSwitch(t *testing.T) {
	app := reviewTestApp(t)
	t.Setenv("TONGTOU_DISABLE_BRIEF_REVIEW", "1")
	in := reviewPreview(t, app, reviewTestSeats(), 2)
	briefStatus(t, reviewCommit(app, in), 503)
	in.Action = "archive"
	got := briefObject(t, reviewCommit(app, in))
	if got["state"] != "stored" || got["model_calls"] != float64(0) {
		t.Fatal("disabled review affected archive")
	}
	t.Setenv("TONGTOU_DISABLE_BRIEF_REVIEW", "0")
	t.Setenv("TONGTOU_DISABLE_BRIEF_BRIDGE", "1")
	briefStatus(t, reviewCommit(app, in), 503)
	in.Action = "review"
	briefStatus(t, reviewCommit(app, in), 503)
	briefStatus(t, recordBrief(app, briefPreviewReq(app, "inbound", "input")), 503)
	for _, path := range []string{"", "/get?id=" + got["id"].(string), "/providers"} {
		briefStatus(t, recordBrief(app, briefRequest(app, http.MethodGet, path, nil)), 200)
	}
}

// Take an actual in-flight snapshot under the writer's lock. An independent
// app must see a live transaction, even on a simultaneous request ID replay.
func reviewLiveSnapshot(t *testing.T, app *webApp, in briefCommitRequest) []byte {
	t.Helper()
	reader := reviewTestApp(t)
	reader.state, reader.studio = app.state, app.studio
	var snapshot []byte
	app.briefs.reviewRunner = func(_ context.Context, req briefSeatDispatch) (briefSeatResult, error) {
		if req.Role == "lead" {
			id := briefDigest(briefDigest(app.studio.workspace) + ":" + in.RequestID)
			w := recordBrief(reader, briefRequest(reader, http.MethodGet, "/get?id="+id, nil))
			live := reviewResult(t, w)
			if live.State != "reviewing" || live.ModelCalls != 1 || live.NeedsReconciliation ||
				live.DispatchLedger[req.IdempotencyKey].Role != req.Role {
				t.Fatal("missing durable first call or live writer marked interrupted")
			}
			snapshot = w.Body.Bytes()
			if replay := reviewCommit(reader, in); !bytes.Equal(snapshot, replay.Body.Bytes()) {
				t.Fatal("duplicate request should immediately read live receipt")
			}
		}
		return briefSeatResult{Summary: "complete"}, nil
	}
	if got := reviewResult(t, reviewCommit(app, in)); got.State != "done" || len(snapshot) == 0 {
		t.Fatal("live review did not complete")
	}
	return snapshot
}

func TestBriefReviewCrashRecovery(t *testing.T) {
	app := reviewTestApp(t)
	in := reviewPreview(t, app, reviewTestSeats(), 2)
	snapshot := reviewLiveSnapshot(t, app, in)
	ws := briefDigest(app.studio.workspace)
	id := briefDigest(ws + ":" + in.RequestID)
	for _, via := range []string{"list", "detail", "replay"} {
		t.Run(via, func(t *testing.T) {
			fresh := reviewTestApp(t)
			fresh.studio = app.studio
			store, err := openBriefStore(filepath.Join(fresh.state.dir, "briefs"), ws, true)
			if err != nil {
				t.Fatal(err)
			}
			defer store.close()
			if err := store.write(id, snapshot); err != nil {
				t.Fatal(err)
			}
			switch via {
			case "list":
				got := briefObject(t, recordBrief(fresh, briefRequest(fresh, http.MethodGet, "", nil)))
				if got["receipts"].([]any)[0].(map[string]any)["state"] != "unknown" {
					t.Fatal("list did not recover receipt")
				}
			case "detail":
				w := recordBrief(fresh, briefRequest(fresh, http.MethodGet, "/get?id="+id, nil))
				if reviewResult(t, w).State != "unknown" {
					t.Fatal("detail did not recover receipt")
				}
			case "replay":
				if reviewResult(t, reviewCommit(fresh, in)).State != "unknown" {
					t.Fatal("replay did not recover receipt")
				}
			}
			raw, err := store.read(id)
			var recovered briefReceipt
			if err != nil || json.Unmarshal(raw, &recovered) != nil || recovered.State != "unknown" ||
				!recovered.NeedsReconciliation || recovered.StopReason != "interrupted_during_review" ||
				recovered.ModelCalls != 1 || !bytes.Equal(raw, reviewCommit(fresh, in).Body.Bytes()) {
				t.Fatal("interrupted review was not durably stopped")
			}
		})
	}
}

func queuedReview(t *testing.T, app *webApp, in briefCommitRequest) *briefReview {
	t.Helper()
	tx := &briefReview{runner: app.briefs.reviewRunner}
	req := briefRequest(app, http.MethodPost, "/commit", in)
	raw, status := app.beginBriefCommit(req, in, tx)
	if status != 200 || tx.store == nil {
		t.Fatalf("queue failed: %d", status)
	}
	t.Cleanup(func() {
		tx.store.unlock()
		tx.store.close()
	})
	if _, found := app.briefs.previews[in.PreviewID]; found {
		t.Fatal("durable intent must consume preview")
	}
	saved, err := tx.store.read(tx.receipt.ID)
	var got briefReceipt
	if err != nil || !bytes.Equal(saved, raw) || json.Unmarshal(saved, &got) != nil ||
		got.Action != "review" || got.State != "queued" || got.ModelCalls != 0 || got.DispatchLedger == nil {
		t.Fatal("review was not durably queued")
	}
	return tx
}

func TestBriefReviewFinalByteGate(t *testing.T) {
	app := reviewTestApp(t)
	tx := queuedReview(t, app, reviewPreview(t, app, reviewTestSeats(), 2))
	// Introduce a secret after preview and storage. Even the first clean seat
	// must not be called when the second seat's outbound wire is unsafe.
	tx.requests[1].Prompt += " sk-" + "synthetic00000002"
	raw, status := tx.dispatch(context.Background(), tx.requests)
	var blocked briefReceipt
	if status != 200 || json.Unmarshal(raw, &blocked) != nil || blocked.State != "blocked" ||
		blocked.StopReason != "final_byte_redaction_failed" || blocked.ModelCalls != 0 {
		t.Fatal("unsafe final bytes were not blocked")
	}
	if saved, err := tx.store.read(blocked.ID); err != nil || !bytes.Equal(saved, raw) {
		t.Fatal("redaction refusal was not persisted")
	}
}

func TestBriefReviewPartialLedger(t *testing.T) {
	app := reviewTestApp(t)
	in := reviewPreview(t, app, reviewTestSeats(), 2)
	calls := 0
	app.briefs.reviewRunner = func(_ context.Context, req briefSeatDispatch) (briefSeatResult, error) {
		calls++
		if req.Role != "deputy_a" {
			t.Error("redispatched recorded seat")
		}
		return briefSeatResult{Summary: "second"}, nil
	}
	tx := queuedReview(t, app, in)
	first := tx.requests[0]
	tx.receipt.State, tx.receipt.ModelCalls = "reviewing", 1
	tx.receipt.DispatchLedger[first.IdempotencyKey] = briefLedgerEntry{
		Role: first.Role, Provider: first.Provider, State: "done", Summary: "first",
	}
	if _, err := tx.save(); err != nil {
		t.Fatal(err)
	}
	raw, status := tx.dispatch(context.Background(), tx.requests)
	var got briefReceipt
	if status != 200 || json.Unmarshal(raw, &got) != nil || got.State != "done" || calls != 1 ||
		got.ModelCalls != 2 || got.DispatchLedger[first.IdempotencyKey].Summary != "first" {
		t.Fatal("partial ledger was not respected")
	}
}

func TestBriefReviewInterruptedQueue(t *testing.T) {
	app := reviewTestApp(t)
	in := reviewPreview(t, app, reviewTestSeats(), 2)
	t.Run("queue without dispatch", func(t *testing.T) {
		queuedReview(t, app, in)
	})
	recovered := reviewResult(t, reviewCommit(app, in))
	if recovered.State != "blocked" || recovered.ModelCalls != 0 || recovered.NeedsReconciliation {
		t.Fatal("unstarted queue should stop without billing ambiguity")
	}
}

func TestBriefReviewProductionRunner(t *testing.T) {
	app := reviewTestApp(t)
	app.briefs.reviewRunner = nil
	calls := 0
	app.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
		calls++
		if spec.Permission != "read_only" || spec.Route != "api:deepseek" || spec.PeerTool != nil ||
			spec.ThreadID != "" || spec.SessionID != "" || spec.WorkDir != "" || len(spec.History) != 0 {
			t.Error("review not isolated")
		}
		emit("private reasoning", true)
		emit("summary", false)
		return nil
	}
	in := reviewPreview(t, app, reviewTestSeats()[:1], 1)
	got := reviewResult(t, reviewCommit(app, in))
	key := got.ID + ":blind_review:lead"
	if calls != 1 || got.State != "done" || got.DispatchLedger[key].Summary != "summary" {
		t.Fatal("expected the visible answer only")
	}
}

func TestBriefReviewStoreReplace(t *testing.T) {
	dir := briefTestDir(t)
	briefTestRequireStore(t, dir)
	root := filepath.Join(dir, "briefs")
	store, err := openBriefStore(root, "workspace", true)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	if err := store.replace("item", nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("replace must not create a receipt")
	}
	if store.write("item", []byte("first")) != nil || store.replace("item", []byte("second")) != nil {
		t.Fatal("write or replacement failed")
	}
	if err := store.write("item", nil); !errors.Is(err, os.ErrExist) {
		t.Fatal("write must remain create-only")
	}
	if raw, err := store.read("item"); err != nil || string(raw) != "second" {
		t.Fatal("replacement did not persist")
	}
	target := filepath.Join(root, "workspace", "item.json")
	if err := os.Link(target, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := store.replace("item", nil); err == nil {
		t.Fatal("replaced a multiply-linked receipt")
	}
}

type briefTransport func(*http.Request) (*http.Response, error)

func (f briefTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBriefReviewHTTPWire(t *testing.T) {
	app := reviewTestApp(t)
	app.execSeatHook, app.briefs.reviewRunner = nil, nil
	t.Setenv("TONGTOU_XAI_API_KEY", "fixture-wire")
	in := reviewPreview(t, app, []streamSeatReq{{Role: "lead", Route: "api:grok", Model: "grok-4", Effort: "high"}}, 1)
	saved := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = saved })
	calls := 0
	http.DefaultTransport = briefTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		raw, err := io.ReadAll(r.Body)
		if err != nil || redact.VerifyCleanFinalBytes(raw) != nil || bytes.Contains(raw, []byte(`"tools"`)) ||
			!bytes.Contains(raw, []byte(`"reasoning_effort":"high"`)) || !bytes.Contains(raw, []byte("[REDACTED]")) {
			t.Error("unexpected provider request")
		}
		body := `{"choices":[{"message":{"content":"reviewed"},"finish_reason":"stop"}]}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if got := reviewResult(t, reviewCommit(app, in)); got.State != "done" || calls != 1 {
		t.Fatal("expected one tool-free HTTP round")
	}
}
