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

	// 8. B08: All-pairs brief grade & pre-dispatch gate reject deepseek + doubao/deepseek + qwen with 0 calls.
	b08Reqs := []briefSeatDispatch{
		{briefSeat: briefSeat{Role: "lead", Route: "api:deepseek", Model: "deepseek-chat"}, Provider: "deepseek", ProviderTrust: provenance.ProviderTrustOfficial},
		{briefSeat: briefSeat{Role: "deputy_a", Route: "sub:doubao-coding", Model: "deepseek-v3"}, Provider: "doubao", ProviderTrust: provenance.ProviderTrustOfficial},
		{briefSeat: briefSeat{Role: "deputy_b", Route: "api:qwen", Model: "qwen-plus"}, Provider: "qwen", ProviderTrust: provenance.ProviderTrustOfficial},
	}
	if b08Grade := briefGrade(b08Reqs); b08Grade != "same_vendor_warning" {
		t.Fatalf("expected same_vendor_warning for deepseek + doubao/deepseek + qwen, got %q", b08Grade)
	}
	if rep := checkBriefRequestsHeterogeneity(b08Reqs); rep.Allowed {
		t.Fatalf("expected pre-dispatch brief check to block deepseek + doubao/deepseek + qwen, got %+v", rep)
	}

	// 9. R3 closures: spoofed swap in.Seats cannot overwrite server lead; single-seat follow-up turn keeps trio peers;
	// tampered VendorFamilies/CatalogVersion rejected; agy(claude)+api:gemini+codex allowed; explicit historical run_id handoff blocked; DEFAULT frozen.
	thSpoof := "th-s207spoof"
	app.studio.upsertTurn(thSpoof, "trio", threadTurn{
		ID: "t1", RunID: "run-hist-1", Prompt: "p1", Mode: "trio",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "ok"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7", Status: "done", Output: "ok"},
			{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra", Status: "done", Output: "ok"},
		},
	})
	app.studio.upsertTurn(thSpoof, "trio", threadTurn{
		ID: "t2", RunID: "run-hist-2", Prompt: "p2", Mode: "trio",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "cli:claude", Model: "claude-sonnet-5-5", Status: "done", Output: "solo lead followup"},
		},
	})
	if rec := post("/api/v1/seat/swap", seatSwapRequest{
		ThreadID: thSpoof, Role: "deputy_b", FromRoute: "cli:codex", ToRoute: "cli:agy-claude", ToModel: "claude-opus-5-5",
		Seats: []streamSeatReq{{Role: "lead", Route: "cli:grok", Model: "grok-4.7"}, {Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"}, {Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"}},
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when swap request spoofs lead seat, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := post("/api/v1/seat/swap", seatSwapRequest{
		ThreadID: thSpoof, Role: "deputy_b", FromRoute: "cli:codex", ToRoute: "cli:agy-claude", ToModel: "claude-opus-5-5",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on trio thread after 1-seat followup turn, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := post("/api/v1/handoff", map[string]any{
		"thread_id": thSpoof, "run_id": "run-hist-1", "from_role": "lead", "to_role": "deputy_b",
		"to_route": "cli:agy-claude", "to_model": "claude-opus-5-5", "content": "check",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on explicit historical run_id same-vendor handoff, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := post("/api/v1/handoff", map[string]any{
		"thread_id": "th-missing-99", "run_id": "run-missing-99", "from_role": "lead", "to_role": "deputy_b",
		"to_route": "cli:grok", "to_model": "grok-4.7", "content": "check",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on nonexistent explicit run_id handoff, got %d: %s", rec.Code, rec.Body.String())
	}
	// B05: agy(claude) + api:gemini + codex is genuinely 3 distinct families (anthropic, google, openai)!
	if rep := checkStudioHeterogeneity(models, []streamSeatReq{
		{Role: "lead", Route: "cli:agy", Model: "claude-sonnet-5-5"},
		{Role: "deputy_a", Route: "api:gemini", Model: "gemini-2.5-pro"},
		{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"},
	}); !rep.Allowed || rep.Grade != "cross_vendor_independent" {
		t.Fatalf("expected agy(claude)+api:gemini+codex allowed, got %+v", rep)
	}
	// B02: tampered VendorFamilies or CatalogVersion rejected!
	tamperedFam := append([]seatVoteRecord(nil), validVotes...)
	tamperedFam[2].VendorFamilies = []string{"google"}
	if voteIdentitiesAllow(tamperedFam, []string{"lead", "google", "cli:agy"}) {
		t.Fatal("expected voteIdentitiesAllow to reject tampered VendorFamilies")
	}
	tamperedVer := append([]seatVoteRecord(nil), validVotes...)
	tamperedVer[2].CatalogVersion = "unknown-version"
	if voteIdentitiesAllow(tamperedVer, []string{"lead", "google", "cli:agy"}) {
		t.Fatal("expected voteIdentitiesAllow to reject tampered CatalogVersion")
	}
	// B06: uppercase DEFAULT normalized identically!
	if got := normalizeModelChoice("DEFAULT", "deepseek-chat"); got != "deepseek-chat" {
		t.Fatalf("expected DEFAULT -> deepseek-chat, got %q", got)
	}

	// 10. R4 closures:
	// (a) B03 sequential swap: deputy_a swapped to api:deepseek, then lead swapped to cli:agy(gemini) (allowed!) and sub:doubao-coding(deepseek-v3) (409!).
	thSeq := "th-s207seq01"
	app.studio.upsertTurn(thSeq, "trio", threadTurn{
		ID: "t1", RunID: "run-seq-1", Prompt: "p1", Mode: "trio",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "cli:codex", Model: "gpt-6.3-astra", Status: "done", Output: "ok"},
			{Role: "deputy_a", Route: "api:gemini", Model: "gemini-3.5-pro", Status: "done", Output: "ok"},
			{Role: "deputy_b", Route: "cli:grok", Model: "grok-4.7", Status: "done", Output: "ok"},
		},
	})
	if rec := post("/api/v1/seat/swap", seatSwapRequest{
		ThreadID: thSeq, Role: "deputy_a", FromRoute: "api:gemini", ToRoute: "api:deepseek", ToModel: "deepseek-chat",
	}); rec.Code != http.StatusOK {
		t.Fatalf("first sequential swap failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post("/api/v1/seat/swap", seatSwapRequest{
		ThreadID: thSeq, Role: "lead", FromRoute: "cli:codex", ToRoute: "sub:doubao-coding", ToModel: "deepseek-v3",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on sequential colliding swap against pending deputy_a=api:deepseek, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := post("/api/v1/seat/swap", seatSwapRequest{
		ThreadID: thSeq, Role: "lead", FromRoute: "cli:codex", ToRoute: "cli:agy", ToModel: "gemini-4-neon",
		Seats: []streamSeatReq{
			{Role: "lead", Route: "cli:codex", Model: "gpt-6.3-astra"},
			{Role: "deputy_a", Route: "api:deepseek", Model: "deepseek-chat"},
			{Role: "deputy_b", Route: "cli:grok", Model: "grok-4.7"},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on sequential non-colliding swap with updated pending deputy_a, got %d: %s", rec.Code, rec.Body.String())
	}

	// (b) B02 clearing single frozen field (VendorFamilies or CatalogVersion) fails closed.
	modernVotes := []seatVoteRecord{
		{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon", Provider: "google", VendorFamilies: []string{"google"}, CatalogVersion: provenance.VendorCatalogVersion, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha, AuthorAdopt: true},
		{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7", Provider: "xai", VendorFamilies: []string{"xai"}, CatalogVersion: provenance.VendorCatalogVersion, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha},
		{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra", Provider: "openai", VendorFamilies: []string{"openai"}, CatalogVersion: provenance.VendorCatalogVersion, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha},
	}
	clearedFam := append([]seatVoteRecord(nil), modernVotes...)
	clearedFam[2].VendorFamilies = nil
	if voteIdentitiesAllow(clearedFam, []string{"lead", "google", "cli:agy"}) {
		t.Fatal("expected clearing VendorFamilies on modern vote to fail closed")
	}
	clearedVer := append([]seatVoteRecord(nil), modernVotes...)
	clearedVer[2].CatalogVersion = ""
	if voteIdentitiesAllow(clearedVer, []string{"lead", "google", "cli:agy"}) {
		t.Fatal("expected clearing CatalogVersion on modern vote to fail closed")
	}

	// (c) B05 formal vote counting accepts cli:agy(claude) + api:gemini + cli:codex (2 independent accepts).
	agyClaudeTurn := threadTurn{
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "cli:agy", Model: "claude-sonnet-5-5", Provider: "anthropic"},
			{Role: "deputy_a", Route: "api:gemini", Model: "gemini-2.5-pro", Provider: "google"},
			{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra", Provider: "openai"},
		},
	}
	agyClaudeVotes := []seatVoteRecord{
		{Role: "lead", Route: "cli:agy", Model: "claude-sonnet-5-5", Provider: "anthropic", VendorFamilies: []string{"anthropic"}, CatalogVersion: provenance.VendorCatalogVersion, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha, AuthorAdopt: true},
		{Role: "deputy_a", Route: "api:gemini", Model: "gemini-2.5-pro", Provider: "google", VendorFamilies: []string{"google"}, CatalogVersion: provenance.VendorCatalogVersion, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha},
		{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra", Provider: "openai", VendorFamilies: []string{"openai"}, CatalogVersion: provenance.VendorCatalogVersion, Verdict: "ACCEPT", Blockers: 0, SHA25616: sha},
	}
	if !voteIdentitiesAllow(agyClaudeVotes, writerIdentitySet(agyClaudeTurn)) || !votesMatchFrozenSeats(agyClaudeVotes, agyClaudeTurn.Seats) {
		t.Fatal("expected cli:agy(claude)+api:gemini+cli:codex to count 2 independent accepts and match frozen seats")
	}
}
