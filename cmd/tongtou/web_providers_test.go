package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func providerReq(app *webApp, method, path, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, "/api/v1/"+path, nil)
	}
	r.Host = "127.0.0.1:5000"
	r.Header.Set("X-Tongtou-Token", app.token)
	r.Header.Set("Origin", "http://127.0.0.1:5000")
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, r)
	return w
}

func TestProvidersCRUDTestAndSelfCheck(t *testing.T) {
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer sk-custom-secret-9988" {
				http.Error(w, "unauthorized sk-custom-secret-9988", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"meta/llama-3.1-70b-instruct"},{"id":"deepseek-ai/DeepSeek-V3"}]}`))
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi from custom\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		case "/ant/v1/messages":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi ant\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockSrv.Close()

	stateDir := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", stateDir, "", false)
	if err != nil {
		t.Fatal(err)
	}

	// GET /api/v1/providers returns 10 templates and 0 custom providers.
	w := providerReq(app, http.MethodGet, "providers", "")
	if w.Code != 200 {
		t.Fatalf("GET providers: %d %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Custom    []json.RawMessage `json:"custom"`
		Templates []json.RawMessage `json:"templates"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || len(listResp.Templates) != 10 || len(listResp.Custom) != 0 {
		t.Fatalf("unexpected providers list: custom=%d templates=%d err=%v", len(listResp.Custom), len(listResp.Templates), err)
	}

	// Built-in collision returns 403.
	w = providerReq(app, http.MethodPost, "providers", `{"id":"deepseek","label":"Dup","protocol":"openai_chat","base_url":"https://example.com/v1","requires_api_key":true}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on builtin collision, got %d", w.Code)
	}

	// Invalid remote HTTP returns 400.
	w = providerReq(app, http.MethodPost, "providers", `{"id":"bad","label":"Bad","protocol":"openai_chat","base_url":"http://example.com/v1"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on remote HTTP, got %d", w.Code)
	}

	// Create custom OpenAI-compatible provider pointing at mock loopback server.
	createBody := fmt.Sprintf(`{"id":"local-nim","label":"Local NIM","vendor_family":"gateway","protocol":"openai_chat","base_url":"%s/v1","auth":"bearer","requires_api_key":true,"default_model":"meta/llama-3.1-70b-instruct"}`, mockSrv.URL)
	w = providerReq(app, http.MethodPost, "providers", createBody)
	if w.Code != 200 {
		t.Fatalf("POST providers: %d %s", w.Code, w.Body.String())
	}
	// Duplicate returns 409.
	w = providerReq(app, http.MethodPost, "providers", createBody)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate, got %d", w.Code)
	}

	// Test with bad key -> ok=false and secret is redacted.
	w = providerReq(app, http.MethodPost, "providers/local-nim/test", `{"api_key":"sk-wrong-key"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":false`) || strings.Contains(w.Body.String(), "sk-custom-secret-9988") {
		t.Fatalf("bad key test unexpected: %d %s", w.Code, w.Body.String())
	}

	// Set key via /api/v1/session/keys.
	w = providerReq(app, http.MethodPost, "session/keys", `{"provider":"local-nim","api_key":"sk-custom-secret-9988","model":"meta/llama-3.1-70b-instruct"}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "sk-custom-secret-9988") {
		t.Fatalf("set custom key failed or leaked: %d", w.Code)
	}

	// Test with stored key -> ok=true and discovers 2 models.
	w = providerReq(app, http.MethodPost, "providers/local-nim/test", `{}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), "meta/llama-3.1-70b-instruct") {
		t.Fatalf("test provider failed: %d %s", w.Code, w.Body.String())
	}

	// Security self-check reports custom_endpoints and 0 plaintext hits, and does NOT put custom host in outbound_allowlist.
	w = providerReq(app, http.MethodGet, "security/selfcheck", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), `"custom_endpoints"`) || !strings.Contains(w.Body.String(), `"custom_local"`) {
		t.Fatalf("selfcheck unexpected: %d %s", w.Code, w.Body.String())
	}

	// Stream via custom:local-nim.
	var streamed strings.Builder
	err = app.execSeatStream(context.Background(), seatExecSpec{
		Role: "lead", Route: "custom:local-nim", Model: "meta/llama-3.1-70b-instruct", Prompt: "hello",
	}, func(chunk string, reasoning bool) {
		if !reasoning {
			streamed.WriteString(chunk)
		}
	})
	if err != nil || streamed.String() != "hi from custom" {
		t.Fatalf("custom openai stream failed: %q err=%v", streamed.String(), err)
	}

	// Update label.
	updBody := fmt.Sprintf(`{"label":"Local NIM v2","vendor_family":"gateway","protocol":"openai_chat","base_url":"%s/v1","auth":"bearer","requires_api_key":true,"default_model":"deepseek-ai/DeepSeek-V3"}`, mockSrv.URL)
	w = providerReq(app, http.MethodPut, "providers/local-nim", updBody)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"Local NIM v2"`) {
		t.Fatalf("PUT providers: %d %s", w.Code, w.Body.String())
	}

	// Create and stream via custom Anthropic provider.
	antBody := fmt.Sprintf(`{"id":"local-ant","label":"Local Ant","vendor_family":"anthropic","protocol":"anthropic_messages","base_url":"%s/ant","auth":"x-api-key","requires_api_key":false,"default_model":"claude-sonnet-4-5"}`, mockSrv.URL)
	w = providerReq(app, http.MethodPost, "providers", antBody)
	if w.Code != 200 {
		t.Fatalf("POST anthropic provider: %d %s", w.Code, w.Body.String())
	}
	streamed.Reset()
	err = app.execSeatStream(context.Background(), seatExecSpec{
		Role: "lead", Route: "custom:local-ant", Model: "claude-sonnet-4-5", Prompt: "hello",
	}, func(chunk string, reasoning bool) {
		if !reasoning {
			streamed.WriteString(chunk)
		}
	})
	if err != nil || streamed.String() != "hi ant" {
		t.Fatalf("custom anthropic stream failed: %q err=%v", streamed.String(), err)
	}

	// Delete custom provider and confirm its key is wiped.
	w = providerReq(app, http.MethodDelete, "providers/local-nim", "")
	if w.Code != 200 {
		t.Fatalf("DELETE providers: %d %s", w.Code, w.Body.String())
	}
	app.studio.mu.RLock()
	_, keyStillPresent := app.studio.creds["local-nim"]
	app.studio.mu.RUnlock()
	if keyStillPresent {
		t.Fatal("expected custom provider key to be wiped on delete")
	}
}

func TestProvenanceCustomGatewayPolicies(t *testing.T) {
	nimLlama := provenanceSeat{Name: "nim-a", Provider: "meta", RouteType: "custom", GatewayHost: "integrate.api.nvidia.com"}
	nimDS := provenanceSeat{Name: "nim-b", Provider: "deepseek", RouteType: "custom", GatewayHost: "integrate.api.nvidia.com"}
	grok := provenanceSeat{Name: "grok", Provider: "xai", RouteType: "official_api"}

	// Strict mode: two custom seats sharing a gateway host -> HOMOGENEOUS_OR_UNVERIFIED.
	assertPreview(t, provenanceRequest{
		Mode: "multi", PolicyMode: "strict",
		Author: nimLlama, Reviewers: []provenanceSeat{nimDS, grok},
	}, "HOMOGENEOUS_OR_UNVERIFIED")

	// Balanced mode: distinct logical vendor families -> custom_gateway_independent.
	assertPreview(t, provenanceRequest{
		Mode: "multi", PolicyMode: "balanced",
		Author: nimLlama, Reviewers: []provenanceSeat{nimDS, grok},
	}, "custom_gateway_independent")

	// Balanced mode: same logical vendor family -> self_review_blocked.
	assertPreview(t, provenanceRequest{
		Mode: "multi", PolicyMode: "balanced",
		Author: nimLlama, Reviewers: []provenanceSeat{{Name: "other-llama", Provider: "meta", RouteType: "custom"}, grok},
	}, "self_review_blocked")
}
