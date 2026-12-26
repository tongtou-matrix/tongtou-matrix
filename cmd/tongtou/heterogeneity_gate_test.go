package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

func TestS207CrossChannelHeterogeneityFullChain(t *testing.T) {
	app, _ := waveApp(t)
	mux := http.NewServeMux()
	app.registerAPI(mux)

	post := func(path string, body any) *httptest.ResponseRecorder {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Catalog exposes canonical vendor_family and versioned catalog_version.
	models := app.studio.models()
	var agyClaude, claude, agy, apiGemini studioModel
	for _, m := range models {
		switch m.Route {
		case "cli:agy-claude":
			agyClaude = m
		case "cli:claude":
			claude = m
		case "cli:agy":
			agy = m
		case "api:gemini":
			apiGemini = m
		}
	}
	if agyClaude.VendorFamily != "anthropic" || claude.VendorFamily != "anthropic" ||
		agy.VendorFamily != "google" || apiGemini.VendorFamily != "google" ||
		agyClaude.CatalogVersion != provenance.VendorCatalogVersion {
		t.Fatalf("unexpected catalog vendor families: agy-claude=%+v claude=%+v agy=%+v api-gemini=%+v",
			agyClaude.VendorFamily, claude.VendorFamily, agy.VendorFamily, apiGemini.VendorFamily)
	}

	// 2. Provenance check: "" and "default" resolve identically to studio active model (B06).
	for _, modelVal := range []string{"", "default", "gemini-4-neon"} {
		pRec := post("/api/v1/provenance/check", map[string]any{
			"seats": []streamSeatReq{
				{Role: "lead", Route: "cli:agy", Model: modelVal},
				{Role: "deputy_a", Route: "api:gemini", Model: "gemini-3.5-pro"},
				{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"},
			},
		})
		if pRec.Code != http.StatusOK || !strings.Contains(pRec.Body.String(), `"allowed":false`) || !strings.Contains(pRec.Body.String(), "SAME_VENDOR_FAMILY_COLLISION") {
			t.Fatalf("model=%q expected collision report, got %d: %s", modelVal, pRec.Code, pRec.Body.String())
		}
	}

	// 3. B01: Merged seats + peer_seats collision (including 1+1 and 1+2 and contradictory role).
	b01Cases := []streamRequest{
		{
			Prompt: "hello",
			Seats:  []streamSeatReq{{Role: "lead", Route: "cli:claude", Model: "claude-sonnet-5-5"}},
			PeerSeats: []streamSeatReq{
				{Role: "deputy_a", Route: "cli:agy-claude", Model: "claude-opus-5-5"},
				{Role: "deputy_b", Route: "cli:grok", Model: "grok-4.7"},
			},
		},
		{
			Prompt:    "hello",
			Seats:     []streamSeatReq{{Role: "lead", Route: "cli:codex", Model: "gpt-6.3-astra"}},
			PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "api:openai", Model: "gpt-6.3"}},
		},
		{
			Prompt:    "hello",
			Seats:     []streamSeatReq{{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"}},
			PeerSeats: []streamSeatReq{{Role: "lead", Route: "cli:grok", Model: "grok-4.7"}},
		},
		{
			Prompt: "hello",
			Seats: []streamSeatReq{
				{Role: "lead", Route: "cli:agy", Model: "gemini-claude"},
				{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"},
			},
		},
		{
			Prompt: "hello",
			Seats: []streamSeatReq{
				{Role: "lead", Route: "cli:grok", Model: "offline"},
				{Role: "deputy_a", Route: "cli:codex", Model: "gpt-6.3-astra"},
			},
		},
	}
	for i, req := range b01Cases {
		if rec := post("/api/v1/stream", req); rec.Code != http.StatusConflict {
			t.Fatalf("case %d expected 409 stream rejection, got %d: %s", i, rec.Code, rec.Body.String())
		}
	}

	// 4. B03: Existing multi-seat thread rejects swap to colliding vendor even when in.Seats is omitted.
	thSwap := "th-s207swap1"
	app.studio.upsertTurn(thSwap, "trio", threadTurn{
		ID: "turn-1", RunID: "run-s207swap1", Prompt: "audit", Mode: "trio",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "cli:codex", Model: "gpt-6.3-astra", Status: "done", Output: "ok"},
			{Role: "deputy_a", Route: "api:gemini", Model: "gemini-3.5-pro", Status: "done", Output: "ok"},
			{Role: "deputy_b", Route: "cli:grok", Model: "grok-4.7", Status: "done", Output: "ok"},
		},
	})
	swapOmit := post("/api/v1/seat/swap", seatSwapRequest{
		ThreadID:  thSwap,
		Role:      "lead",
		FromRoute: "cli:codex",
		ToRoute:   "cli:agy",
		ToModel:   "gemini-4-neon",
	})
	if swapOmit.Code != http.StatusConflict || !strings.Contains(swapOmit.Body.String(), "SAME_VENDOR_FAMILY_COLLISION") {
		t.Fatalf("expected 409 on omitted-seats colliding thread swap, got %d: %s", swapOmit.Code, swapOmit.Body.String())
	}
	if th := app.studio.getThread(thSwap); th.PendingLead != nil {
		t.Fatalf("expected PendingLead untouched after rejected swap, got %+v", th.PendingLead)
	}

	// 5. B07: Cross-seat handoff rejects same-vendor source -> target on existing thread.
	handoffRec := post("/api/v1/handoff", map[string]any{
		"thread_id": thSwap,
		"from_role": "deputy_a",
		"to_role":   "lead",
		"to_route":  "cli:agy",
		"to_model":  "gemini-4-neon",
		"content":   "review this",
	})
	if handoffRec.Code != http.StatusConflict || !strings.Contains(handoffRec.Body.String(), "SAME_VENDOR_FAMILY_COLLISION") {
		t.Fatalf("expected 409 on same-vendor handoff, got %d: %s", handoffRec.Code, handoffRec.Body.String())
	}

	// 6. B04 + T01: Seed REAL run candidate in a.runs; verify 409 seal rejection BOTH before and AFTER deleting thread!
	thSeal, runColliding, runClean := "th-s207seal1", "run-s207colliding", "run-s207clean"
	collidingSeats := []threadSeatTurn{
		{Role: "lead", Route: "api:deepseek", Model: "deepseek-chat", Provider: "deepseek", Status: "done", Output: "d1"},
		{Role: "deputy_a", Route: "sub:doubao-coding", Model: "deepseek-v3", Provider: "doubao", Status: "done", Output: "d2"},
		{Role: "deputy_b", Route: "cli:grok", Model: "grok-4.7", Provider: "xai", Status: "done", Output: "d3"},
	}
	cleanSeats := []threadSeatTurn{
		{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon", Provider: "google", Status: "done", Output: "d1"},
		{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7", Provider: "xai", Status: "done", Output: "d2"},
		{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra", Provider: "openai", Status: "done", Output: "d3"},
	}
	app.studio.upsertTurn(thSeal, "trio", threadTurn{ID: "turn-1", RunID: runColliding, Prompt: "audit", Mode: "trio", Seats: collidingSeats})
	seedCandidate := func(id string, seats []threadSeatTurn) {
		raw, _ := json.Marshal(map[string]any{"run_id": id, "complete": true, "seats": seats})
		app.runs.mu.Lock()
		app.runs.results[id] = sealedCandidate{data: raw, expires: time.Now().Add(time.Hour)}
		app.runs.mu.Unlock()
	}
	seedCandidate(runColliding, collidingSeats)
	seedCandidate(runClean, cleanSeats)

	if rec := post("/api/v1/run/seal", map[string]any{"run_id": runColliding}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on colliding candidate with thread present, got %d: %s", rec.Code, rec.Body.String())
	}
	// Delete thread so only the 2h candidate cache remains — seal MUST STILL reject with 409!
	_ = app.studio.deleteThread(thSeal)
	if rec := post("/api/v1/run/seal", map[string]any{"run_id": runColliding}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on colliding candidate after thread deletion, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := post("/api/v1/run/seal", map[string]any{"run_id": runClean}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid 3-vendor candidate seal control group, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. B02 + T01: Complete votes with valid 16-hex digest — agy(claude) + claude rejected, control 3-vendor accepted!
	const sha = "0123456789abcdef"
	agyClaudeCollision := []seatVoteRecord{
		{Role: "lead", Route: "cli:codex", Model: "gpt-6.3-astra", Provider: "openai", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha, AuthorAdopt: true},
		{Role: "deputy_a", Route: "cli:agy", Model: "claude-sonnet-5-5", Provider: "google", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha},
		{Role: "deputy_b", Route: "cli:claude", Model: "claude-opus-5-5", Provider: "anthropic", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha},
	}
	if voteIdentitiesAllow(agyClaudeCollision, []string{"lead", "openai", "cli:codex"}) {
		t.Fatal("expected voteIdentitiesAllow to reject cli:agy(claude) + cli:claude collision")
	}
	if votesMatchFrozenSeats(agyClaudeCollision, []threadSeatTurn{
		{Role: "lead", Route: "cli:codex", Model: "gpt-6.3-astra", Provider: "openai"},
		{Role: "deputy_a", Route: "cli:agy", Model: "claude-sonnet-5-5", Provider: "google"},
		{Role: "deputy_b", Route: "cli:claude", Model: "claude-opus-5-5", Provider: "anthropic"},
	}) {
		t.Fatal("expected votesMatchFrozenSeats to reject cli:agy(claude) + cli:claude collision")
	}
	validVotes := []seatVoteRecord{
		{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon", Provider: "google", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha, AuthorAdopt: true},
		{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7", Provider: "xai", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha},
		{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra", Provider: "openai", Verdict: "ACCEPT", Blockers: 0, SHA25616: sha},
	}
	if !voteIdentitiesAllow(validVotes, []string{"lead", "google", "cli:agy"}) {
		t.Fatal("expected valid 3-vendor control group to pass voteIdentitiesAllow")
	}

	// 8. B08: All-pairs brief grade must NOT award cross_vendor_blind when deepseek + doubao/deepseek + qwen collide.
	b08Grade := briefGrade([]briefSeatDispatch{
		{briefSeat: briefSeat{Role: "lead", Route: "api:deepseek", Model: "deepseek-chat"}, Provider: "deepseek", ProviderTrust: provenance.ProviderTrustOfficial},
		{briefSeat: briefSeat{Role: "deputy_a", Route: "sub:doubao-coding", Model: "deepseek-v3"}, Provider: "doubao", ProviderTrust: provenance.ProviderTrustOfficial},
		{briefSeat: briefSeat{Role: "deputy_b", Route: "api:qwen", Model: "qwen-plus"}, Provider: "qwen", ProviderTrust: provenance.ProviderTrustOfficial},
	})
	if b08Grade != "same_vendor_warning" {
		t.Fatalf("expected same_vendor_warning for deepseek + doubao/deepseek + qwen, got %q", b08Grade)
	}
}
