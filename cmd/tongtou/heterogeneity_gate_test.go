package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

	// 2. Provenance lineup validation detects cli:agy-claude + cli:claude and cli:agy + api:gemini.
	pRec := post("/api/v1/provenance/check", map[string]any{
		"seats": []streamSeatReq{
			{Role: "lead", Route: "cli:agy-claude", Model: "claude-sonnet-5-5"},
			{Role: "deputy_a", Route: "cli:claude", Model: "claude-opus-5-5"},
			{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"},
		},
	})
	if pRec.Code != http.StatusOK || !strings.Contains(pRec.Body.String(), "SAME_VENDOR_FAMILY_COLLISION") || !strings.Contains(pRec.Body.String(), `"allowed":false`) {
		t.Fatalf("expected provenance check collision report, got %d: %s", pRec.Code, pRec.Body.String())
	}

	// 3. Seat swap rejects swapping deputy_b to api:gemini while lead is cli:agy (google collision).
	swapRec := post("/api/v1/seat/swap", seatSwapRequest{
		Role:      "deputy_b",
		FromRoute: "cli:codex",
		FromModel: "gpt-6.3-astra",
		ToRoute:   "api:gemini",
		ToModel:   "gemini-3.5-pro",
		Seats: []streamSeatReq{
			{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"},
			{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"},
		},
	})
	if swapRec.Code != http.StatusConflict || !strings.Contains(swapRec.Body.String(), "SAME_VENDOR_FAMILY_COLLISION") {
		t.Fatalf("expected 409 on cli:agy + api:gemini swap, got %d: %s", swapRec.Code, swapRec.Body.String())
	}

	// 4. Stream dispatch rejects cli:agy-claude + cli:claude and cli:agy + api:gemini with 409.
	for _, seats := range [][]streamSeatReq{
		{
			{Role: "lead", Route: "cli:agy-claude", Model: "claude-sonnet-5-5"},
			{Role: "deputy_a", Route: "cli:claude", Model: "claude-sonnet-5-5"},
			{Role: "deputy_b", Route: "cli:grok", Model: "grok-4.7"},
		},
		{
			{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"},
			{Role: "deputy_b", Route: "api:gemini", Model: "gemini-3.5-pro"},
		},
		{
			{Role: "lead", Route: "cli:agy", Model: "mystery-unlisted-model"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"},
		},
	} {
		rec := post("/api/v1/stream", streamRequest{Prompt: "hello", Seats: seats})
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409 stream rejection for %+v, got %d: %s", seats, rec.Code, rec.Body.String())
		}
	}

	// 5. Cross-exam & run seal reject turns with same-vendor seats.
	thID, runID := "th-s207het01", "run-s207het01"
	app.studio.upsertTurn(thID, "trio", threadTurn{
		ID: "turn-1", RunID: runID, Prompt: "audit", Mode: "trio",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "cli:agy-claude", Model: "claude-sonnet-5-5", Status: "done", Output: "lead draft"},
			{Role: "deputy_a", Route: "cli:claude", Model: "claude-opus-5-5", Status: "done", Output: "deputy draft"},
			{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra", Status: "done", Output: "codex draft"},
		},
	})
	cxRec := post("/api/v1/crossexam", map[string]any{"thread_id": thID, "run_id": runID})
	if cxRec.Code != http.StatusConflict || !strings.Contains(cxRec.Body.String(), "SAME_VENDOR_FAMILY_COLLISION") {
		t.Fatalf("expected 409 crossexam rejection, got %d: %s", cxRec.Code, cxRec.Body.String())
	}
	sealRec := post("/api/v1/run/seal", map[string]any{"run_id": runID})
	if sealRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 run/seal rejection on same-vendor run, got %d: %s", sealRec.Code, sealRec.Body.String())
	}

	// 6. Vote counting rejects cross-channel same-vendor voters (cli:agy-claude + cli:claude).
	sameVendorVotes := []seatVoteRecord{
		{Role: "lead", Provider: "cli:codex", Verdict: "ACCEPT", Blockers: 0, AuthorAdopt: true},
		{Role: "deputy_a", Provider: "cli:agy-claude", Verdict: "ACCEPT", Blockers: 0},
		{Role: "deputy_b", Provider: "cli:claude", Verdict: "ACCEPT", Blockers: 0},
	}
	if voteIdentitiesAllow(sameVendorVotes, []string{"lead", "openai", "cli:codex"}) {
		t.Fatal("expected voteIdentitiesAllow to reject cli:agy-claude + cli:claude collision")
	}

	// 7. Bus voter family check blocks agy + gemini and agy-claude + claude.
	if err := checkBusVoterFamilies([]string{"deputy_a", "deputy_b"}, map[string]string{"deputy_a": "agy-claude", "deputy_b": "claude"}); err == nil {
		t.Fatal("expected checkBusVoterFamilies to reject agy-claude + claude")
	}
	if err := checkBusVoterFamilies([]string{"deputy_a", "deputy_b"}, map[string]string{"deputy_a": "agy", "deputy_b": "gemini"}); err == nil {
		t.Fatal("expected checkBusVoterFamilies to reject agy + gemini")
	}
	if err := checkBusVoterFamilies([]string{"deputy_a", "deputy_b"}, map[string]string{"deputy_a": "grok", "deputy_b": "codex"}); err != nil {
		t.Fatalf("expected grok + codex allowed, got %v", err)
	}
}
