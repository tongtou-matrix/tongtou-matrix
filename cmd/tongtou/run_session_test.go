package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func runApp(t *testing.T, metered bool) *webApp {
	t.Helper()
	app, err := newConfiguredWebApp("en", testStateDir(t), "", metered)
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func runPost(t *testing.T, app *webApp, action string, body any, status int) string {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := workbenchRequest(app, "POST", "run/"+action, string(raw), app.token, "localhost", "http://localhost")
	if w.Code != status {
		t.Fatalf("%s status %d: %s", action, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func runCard(t *testing.T, app *webApp, in runInput) runPreview {
	t.Helper()
	body := runPost(t, app, "preview", in, 200)
	var card runPreview
	if json.Unmarshal([]byte(body), &card) != nil || card.ID == "" || time.Until(card.Expires) > 120*time.Second || time.Until(card.Expires) < 110*time.Second {
		t.Fatal("preview missing or bad TTL")
	}
	return card
}

func TestRunCatalogAndBoundaries(t *testing.T) {
	const fake = "synthetic-value-never-reveal"
	t.Setenv("TONGTOU_OPENAI_API_KEY", fake)
	a := runApp(t, false)
	var attempts atomic.Int32
	a.runs.factory = func(p runPlan) (adapter.SeatAdapter, error) {
		attempts.Add(1)
		return nil, adapter.ErrAdapterUnavailable
	}
	w := workbenchRequest(a, "GET", "catalog", "", a.token, "localhost", "http://localhost")
	var got struct {
		Routes []catalogRoute `json:"routes"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Routes) != 16 || strings.Contains(w.Body.String(), fake) {
		t.Fatal("catalog unavailable or secret exposed")
	}
	seen := map[string]bool{}
	for _, r := range got.Routes {
		if seen[r.Route] || r.Route == "" || r.Runnable != (r.Route == "sim:offline" || r.Route == "local:ollama") {
			t.Fatalf("unexpected row: %q", r.Route)
		}
		seen[r.Route] = true
		if r.Runnable {
			continue
		}
		in := runInput{Prompt: "brief", Route: r.Route}
		card := runCard(t, a, in)
		runPost(t, a, "commit", commitRequest{in, card.ID, true}, 403)
	}
	for _, field := range []string{"base_url", "api_key", "key", "authorization", "send_original"} {
		runPost(t, a, "preview", map[string]any{"prompt": "ok", "route": "sim:offline", field: "bad"}, 400)
		runPost(t, a, "commit", map[string]any{"prompt": "ok", "seats": []any{map[string]any{"route": "sim:offline", field: "bad"}}}, 400)
	}
	in := runInput{Prompt: "safe", Seats: []runSeat{{Route: "local:ollama"}, {Route: "sim:offline"}, {Route: "cli:codex"}}}
	runPost(t, a, "commit", commitRequest{in, runCard(t, a, in).ID, true}, 403)
	if attempts.Load() != 0 {
		t.Fatal("denied groups reached transport construction")
	}
	if _, err := (adapter.CodexAdapter{}).Dispatch(t.Context(), protocol.Envelope{}); !errors.Is(err, adapter.ErrCodexExecForbidden) {
		t.Fatal("Codex dispatch guard")
	}
}

func TestRunReplayAndBinding(t *testing.T) {
	a := runApp(t, false)
	s := a.runs
	var attempts atomic.Int32
	s.factory = func(p runPlan) (adapter.SeatAdapter, error) {
		attempts.Add(1)
		return nil, adapter.ErrAdapterUnavailable
	}
	in := runInput{Prompt: "sk-synthetic123456789", Route: "local:ollama", Model: "llama3"}
	for _, edit := range []func(*commitRequest){
		func(c *commitRequest) { c.Prompt += "x" }, func(c *commitRequest) { c.Model += "x" },
		func(c *commitRequest) { c.Route = "sim:offline" }, func(c *commitRequest) { c.Confirm = false },
		func(c *commitRequest) { c.Transcript = true },
	} {
		card := runCard(t, a, in)
		c := commitRequest{in, card.ID, true}
		edit(&c)
		runPost(t, a, "commit", c, 409)
		runPost(t, a, "commit", commitRequest{in, card.ID, true}, 409)
	}
	card := runCard(t, a, in)
	ticket := s.tickets[card.ID]
	ticket.expires = time.Now().Add(-time.Second)
	s.tickets[card.ID] = ticket
	runPost(t, a, "commit", commitRequest{in, card.ID, true}, 409)
	if attempts.Load() != 0 {
		t.Fatal("mismatch reached transport")
	}
}

func TestRunRedactionAndSeal(t *testing.T) {
	a := runApp(t, false)
	in := runInput{Prompt: "Review sk-synthetic123456789", Route: "sim:offline", Transcript: true}
	card := runCard(t, a, in)
	if !card.Changed || card.Clean != "Review [REDACTED]" || card.SHA != digestHex([]byte(card.Clean)) {
		t.Fatal("prompt was not masked")
	}
	req := commitRequest{in, card.ID, true}
	body := runPost(t, a, "commit", req, 200)
	var result runResult
	if json.Unmarshal([]byte(body), &result) != nil || !result.Persisted || !result.Complete || result.Stamped || result.OfficialPass || len(result.Seats) != 1 || result.Seats[0].Output != "simulated offline response" {
		t.Fatalf("invalid: %s", body)
	}
	runPost(t, a, "commit", req, 409)
	audit, err := os.ReadFile(filepath.Join(a.state.dir, "audit.jsonl"))
	if err != nil || strings.Contains(string(audit), "Review") || strings.Contains(string(audit), "synthetic123") || !strings.Contains(string(audit), card.SHA) {
		t.Fatal("audit leaked or lacked digest")
	}
	pack := runPost(t, a, "seal", map[string]string{"run_id": result.ID}, 200)
	if !strings.Contains(pack, `"official_pass":false`) || !strings.Contains(pack, `"anchor_sha256"`) {
		t.Fatal("invalid seal")
	}
	if clean, err := cleanRunText("P3 internal information"); err != nil || clean != "[REDACTED]" {
		t.Fatal("P3 was not withheld")
	}
}

func TestRunConcurrentReview(t *testing.T) {
	s := runApp(t, false).runs
	in := runInput{Prompt: "Brief", Seats: []runSeat{{Route: "sim:offline"}, {Route: "sim:offline"}, {Route: "sim:offline"}, {Route: "sim:offline"}}}
	card, err := s.preview(in)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var successes atomic.Int32
	for range 8 {
		wg.Go(func() {
			r, err := s.commit(t.Context(), card.ID, true, in)
			if errors.Is(err, errRunConflict) {
				return
			}
			if err != nil || !r.Complete || r.Grade != "simulated" || len(r.Seats) != 4 || r.Stamped || r.OfficialPass {
				t.Errorf("invalid review %v", err)
				return
			}
			successes.Add(1)
		})
	}
	wg.Wait()
	count, err := s.state.audit.VerifyAuditChain()
	if err != nil || count != 1 || successes.Load() != 1 {
		t.Fatal("ticket consumption is not atomic")
	}
}

// Exercise real preset construction and Dispatcher policy while replacing only
// the adapter side effect. No provider credentials or external service needed.
type testRunSeat struct {
	adapter.SeatAdapter
	sent  chan<- protocol.Envelope
	known bool
}

func (s testRunSeat) Dispatch(_ context.Context, e protocol.Envelope) (adapter.DispatchResult, error) {
	s.sent <- e
	var cost int64
	if c, err := s.Capabilities(context.Background()); err == nil && c.RequiresNetwork {
		cost = 1
	}
	return adapter.DispatchResult{Receipt: adapter.Receipt{Phase: "receipt", CostKnown: s.known, ActualMicroUSD: cost, Summary: "checked"}}, nil
}

func TestRunMeteredGrantAndPricing(t *testing.T) {
	t.Setenv("TONGTOU_OPENAI_API_KEY", "synthetic-test-value")
	a := runApp(t, true)
	s := a.runs
	sent := make(chan protocol.Envelope, 4)
	known := true
	s.factory = func(p runPlan) (adapter.SeatAdapter, error) {
		seat, err := makeRunAdapter(p)
		return testRunSeat{seat, sent, known}, err
	}
	in := runInput{Prompt: "Review sk-synthetic12345678", Route: "api:openai"}
	path := filepath.Join(a.state.dir, "rates.json")
	for _, price := range []string{`{}`, `{"prompt_micro_usd_per_1m":1}`, `{"prompt_micro_usd_per_1m":-1,"completion_micro_usd_per_1m":0}`} {
		packWrite(t, path, []byte(`{"api:openai":`+price+`}`))
		runPost(t, a, "commit", commitRequest{in, runCard(t, a, in).ID, true}, 403)
	}
	rates := `{"api:openai":{"prompt_micro_usd_per_1m":10000,"completion_micro_usd_per_1m":20000}}`
	packWrite(t, path, []byte(rates))
	card := runCard(t, a, in)
	packWrite(t, path, []byte(strings.Replace(rates, "10000", "20000", 1)))
	runPost(t, a, "commit", commitRequest{in, card.ID, true}, 409)
	if len(sent) != 0 {
		t.Fatal("missing or stale price permitted egress")
	}
	for _, wantKnown := range []bool{true, false} {
		known = wantKnown
		card = runCard(t, a, in)
		if card.Plans[0].Budget <= 0 || !card.Plans[0].Armed {
			t.Fatal("missing bound")
		}
		req := commitRequest{in, card.ID, true}
		var result runResult
		body := runPost(t, a, "commit", req, 200)
		if json.Unmarshal([]byte(body), &result) != nil || result.Complete != known || len(sent) != 1 || (<-sent).Summary != "Review [REDACTED]" {
			t.Fatalf("invalid dispatch: %s", body)
		}
		if !known && result.Seats[0].Phase != "indeterminate" {
			t.Fatal("unknown cost treated as final")
		}
		runPost(t, a, "commit", req, 409)
	}
}
