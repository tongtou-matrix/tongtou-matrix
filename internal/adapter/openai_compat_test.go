package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func testHTTPAdapter(t *testing.T, base string, client HTTPDoer, pricing *OpenAICompatPricing) *OpenAICompatAdapter {
	t.Helper()
	a, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "fixture", BaseURL: base, Model: "fixture-model", MaxRisk: protocol.RiskR0, Client: client, Pricing: pricing, allowLoopbackFixture: true})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestOpenAICompatPresetIsolation(t *testing.T) {
	presets := OpenAICompatPresets()
	if len(presets) != 10 {
		t.Fatalf("preset count=%d", len(presets))
	}
	ollama, ok := LookupOpenAICompatPreset("ollama")
	if !ok || !ollama.LocalLoopback || ollama.RequiresAPIKey || !ollama.ZeroCostLocal {
		t.Fatalf("ollama preset altered: %+v ok=%t", ollama, ok)
	}
	for _, p := range presets {
		if p.Name != "ollama" && !strings.HasPrefix(p.APIKeyEnv, "TONGTOU_") {
			t.Fatalf("unscoped key: %+v", p)
		}
	}
	presets[0].APIKeyEnv = "mutated"
	if p, _ := LookupOpenAICompatPreset("deepseek"); p.APIKeyEnv != "TONGTOU_DEEPSEEK_API_KEY" {
		t.Fatal("mutable preset registry")
	}
	for _, key := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_API_KEY"} {
		_, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "x", BaseURL: "https://example.com/v1", Model: "x", MaxRisk: protocol.RiskR0, RequiresAPIKey: true, APIKeyEnv: key})
		if err == nil {
			t.Fatalf("unscoped key accepted: %s", key)
		}
	}
	if _, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "x", BaseURL: "http://api.example.com/v1", Model: "x", MaxRisk: protocol.RiskR0, RequiresAPIKey: true, APIKeyEnv: "TONGTOU_X"}); err == nil {
		t.Fatal("remote HTTP accepted")
	}
	if _, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "x", BaseURL: "https://api.example.com/v1", Model: "x", MaxRisk: protocol.RiskR0, ZeroCostLocal: true, RequiresAPIKey: true, APIKeyEnv: "TONGTOU_X"}); err == nil {
		t.Fatal("remote zero-cost accepted")
	}
}

type redirectingDoer struct{}

func (redirectingDoer) Do(*http.Request) (*http.Response, error) {
	return nil, errors.New("unreachable")
}

func TestOpenAICompatRejectsUnhardenableClient(t *testing.T) {
	_, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "fixture", BaseURL: "http://127.0.0.1:1234/v1", Model: "fixture", MaxRisk: protocol.RiskR0, Client: redirectingDoer{}})
	if err == nil {
		t.Fatal("custom Doer bypassed redirect and proxy hardening")
	}
}

func TestOpenAICompatPermitP3AndMeasuredCost(t *testing.T) {
	var calls atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":4}}`)
	}))
	defer s.Close()
	a := testHTTPAdapter(t, s.URL+"/v1", s.Client(), &OpenAICompatPricing{PromptMicroUSDPer1M: 500000, CompletionMicroUSDPer1M: 250000})
	env := testEnvelope("openai-envelope-1")
	if _, err := a.Dispatch(context.Background(), env); !errors.Is(err, ErrDispatchPermitRequired) {
		t.Fatalf("direct dispatch: %v", err)
	}
	env.DataClass = protocol.DataClassP3
	if _, err := a.Dispatch(authorizedContext(context.Background()), env); err == nil || calls.Load() != 0 {
		t.Fatal("P3 reached HTTP")
	}
	env.DataClass = protocol.DataClassP0
	r, err := a.Dispatch(authorizedContext(context.Background()), env)
	if err != nil || calls.Load() != 1 || !r.Receipt.CostKnown || r.Receipt.ActualMicroUSD != 3 {
		t.Fatalf("measured cost: %+v %v calls=%d", r, err, calls.Load())
	}
	if _, err := a.PollReceipt(authorizedContext(context.Background()), env.EnvelopeID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PollReceipt(context.Background(), env.EnvelopeID); !errors.Is(err, ErrDispatchPermitRequired) {
		t.Fatal("receipt permit bypass")
	}
}

func TestOpenAICompatRedirectAndProxyNoLeak(t *testing.T) {
	for _, status := range []int{302, 307, 308} {
		var secondHits, proxyHits atomic.Int64
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { secondHits.Add(1) }))
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxyHits.Add(1) }))
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, second.URL, status) }))
		t.Setenv("HTTP_PROXY", proxy.URL)
		t.Setenv("HTTPS_PROXY", proxy.URL)
		a := testHTTPAdapter(t, first.URL+"/v1", nil, nil)
		_, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope(fmt.Sprintf("redirect-%d", status)))
		if !errors.Is(err, ErrRedirectForbidden) || secondHits.Load() != 0 || proxyHits.Load() != 0 {
			t.Fatalf("status %d escaped: %v second=%d proxy=%d", status, err, secondHits.Load(), proxyHits.Load())
		}
		first.Close()
		second.Close()
		proxy.Close()
	}
}

func TestOpenAICompatFailuresAtMostOnce(t *testing.T) {
	for _, status := range []int{401, 429, 500} {
		var calls atomic.Int64
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(status) }))
		a := testHTTPAdapter(t, s.URL+"/v1", nil, nil)
		_, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope(fmt.Sprintf("status-%d", status)))
		if err == nil || calls.Load() != 1 {
			t.Fatalf("status=%d err=%v calls=%d", status, err, calls.Load())
		}
		if status == 401 || status == 429 {
			_, err = a.Dispatch(authorizedContext(context.Background()), testEnvelope(fmt.Sprintf("status-%d-again", status)))
			if !errors.Is(err, ErrAdapterUnavailable) {
				t.Fatal("breaker did not trip")
			}
		}
		s.Close()
	}
	var missingCalls atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { missingCalls.Add(1) }))
	defer s.Close()
	a, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "x", BaseURL: s.URL + "/v1", Model: "x", MaxRisk: protocol.RiskR0, RequiresAPIKey: true, APIKeyEnv: "TONGTOU_TEST", EnvLookup: os.LookupEnv, allowLoopbackFixture: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Dispatch(authorizedContext(context.Background()), testEnvelope("missing-key-1"))
	if err == nil || missingCalls.Load() != 0 {
		t.Fatal("missing key reached HTTP")
	}
	_ = a.Interrupt(context.Background(), true)
	_, err = a.Dispatch(authorizedContext(context.Background()), testEnvelope("stopped-1"))
	if !errors.Is(err, ErrAdapterUnavailable) {
		t.Fatal("interrupt failed")
	}
}

func TestOpenAICompatTimeoutAndTruncatedJSONAtMostOnce(t *testing.T) {
	for _, body := range []string{"{", `{"choices":[]}` + "{}"} {
		var calls atomic.Int64
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); fmt.Fprint(w, body) }))
		a := testHTTPAdapter(t, s.URL+"/v1", nil, nil)
		_, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("invalid-json-"+fmt.Sprint(len(body))))
		if err == nil || calls.Load() != 1 {
			t.Fatalf("invalid JSON: %v calls=%d", err, calls.Load())
		}
		s.Close()
	}
	var calls atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// Drain the POST body so net/http can detect the client disconnect.
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Errorf("read request body: %v", err)
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("client did not cancel the request")
		}
	}))
	defer s.Close()
	a, err := NewOpenAICompatAdapter(OpenAICompatConfig{
		Provider: "fixture", BaseURL: s.URL + "/v1", Model: "fixture",
		MaxRisk: protocol.RiskR0, Timeout: 200 * time.Millisecond, allowLoopbackFixture: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Dispatch(authorizedContext(context.Background()), testEnvelope("timeout-once"))
	if !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 1 {
		t.Fatalf("timeout: %v calls=%d", err, calls.Load())
	}
}

func TestOpenAICompatUTF8Boundaries(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int
	}{
		{strings.Repeat("a", 4095) + "中", 4095},
		{strings.Repeat("a", 4093) + "中", 4096},
		{strings.Repeat("a", 4093) + "😀", 4093},
		{strings.Repeat("a", 4096), 4096},
		{strings.Repeat("a", 4097), 4096},
		{"", 0},
		{"a\xffb", 2},
	} {
		got := truncateUTF8Bytes(tc.input, protocol.MaxSummaryBytes)
		if len(got) != tc.want || !utf8.ValidString(got) {
			t.Fatalf("input=%d got=%d valid=%t", len(tc.input), len(got), utf8.ValidString(got))
		}
	}
	content := strings.Repeat("a", 4095) + "中"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}, "usage": map[string]int{"prompt_tokens": 1, "completion_tokens": 1}})
	}))
	defer server.Close()
	a := testHTTPAdapter(t, server.URL+"/v1", server.Client(), nil)
	env := testEnvelope("utf8-http-1")
	result, err := a.Dispatch(authorizedContext(context.Background()), env)
	if err != nil || len(result.Receipt.Summary) != 4095 || !utf8.ValidString(result.Receipt.Summary) {
		t.Fatalf("dispatch %+v %v", result, err)
	}
	receipt, err := a.PollReceipt(authorizedContext(context.Background()), env.EnvelopeID)
	if err != nil || receipt.Summary != result.Receipt.Summary {
		t.Fatalf("poll %+v %v", receipt, err)
	}
}

func TestOpenAICompatUTF8DispatcherStoreRoundTrip(t *testing.T) {
	content := strings.Repeat("a", 4093) + "中"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}, "usage": map[string]int{"prompt_tokens": 1, "completion_tokens": 1}})
	}))
	defer server.Close()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	st := NewMemoryDispatchStore()
	if err := st.CreateTask("task", "fixture", "agy", "stage", 1000000, 5, 60); err != nil {
		t.Fatal(err)
	}
	a := testHTTPAdapter(t, server.URL+"/v1", server.Client(), &OpenAICompatPricing{PromptMicroUSDPer1M: 500000, CompletionMicroUSDPer1M: 500000})
	d := NewDispatcher(st)
	cap, err := a.Capabilities(context.Background())
	if err != nil || d.BindSeat("agy", a, cap) != nil {
		t.Fatal("bind failed", err)
	}
	req := DispatchRequest{Envelope: testEnvelope("utf8-dispatch-1"), Risk: protocol.RiskR0, ExternalActionID: "utf8-ext-1", IdempotencyKey: "utf8-idem-1"}
	result, err := d.Dispatch(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Receipt.Summary != content || len(result.Receipt.Summary) != 4096 || !utf8.ValidString(result.Receipt.Summary) {
		t.Fatal("dispatcher receipt UTF-8 boundary")
	}
	receipt, err := a.PollReceipt(authorizedContext(context.Background()), req.Envelope.EnvelopeID)
	if err != nil || receipt.Summary != content {
		t.Fatal("receipt roundtrip", err)
	}
	actions, err := st.ListExternalActions("task")
	if err != nil || len(actions) != 1 || actions[0].Phase != "receipt" {
		t.Fatalf("store readback %+v %v", actions, err)
	}
}

func TestV020_DomesticOfficialPresetsAndMinimaxHostPolicy(t *testing.T) {
	cases := []struct {
		name, provider, baseURL, host, model, keyEnv string
	}{
		{"glm", "glm", "https://open.bigmodel.cn/api/paas/v4", "open.bigmodel.cn", "glm-4-plus", "TONGTOU_GLM_API_KEY"},
		{"minimax", "minimax", "https://api.minimaxi.com/v1", "api.minimaxi.com", "MiniMax-M1", "TONGTOU_MINIMAX_API_KEY"},
		{"doubao", "doubao", "https://ark.cn-beijing.volces.com/api/v3", "ark.cn-beijing.volces.com", "doubao-1-5-pro-32k", "TONGTOU_DOUBAO_API_KEY"},
	}
	for _, tc := range cases {
		p, ok := LookupOpenAICompatPreset(tc.name)
		if !ok || p.Provider != tc.provider || p.BaseURL != tc.baseURL || p.DefaultModel != tc.model || p.APIKeyEnv != tc.keyEnv || p.LocalLoopback || !p.RequiresAPIKey || p.ZeroCostLocal {
			t.Fatalf("preset %s mismatch: %+v ok=%t", tc.name, p, ok)
		}
		if !IsOfficialProviderHost(tc.host) || !providerMatchesOfficialHost(tc.provider, tc.host) {
			t.Fatalf("official host check failed for %s/%s", tc.provider, tc.host)
		}
		if got := classifyProviderTrust(tc.baseURL, "official"); got != "official" {
			t.Fatalf("trust for %s = %q, want official", tc.baseURL, got)
		}
	}
	if !IsOfficialProviderHost("api.minimax.io") || !providerMatchesOfficialHost("minimax", "api.minimax.io") {
		t.Fatal("api.minimax.io international host must match minimax official")
	}
	if got := classifyProviderTrust("https://api.minimax.io/v1", "official"); got != "official" {
		t.Fatalf("api.minimax.io trust=%q, want official", got)
	}
	if IsOfficialProviderHost("api.minimax.chat") || providerMatchesOfficialHost("minimax", "api.minimax.chat") {
		t.Fatal("deprecated api.minimax.chat must not be official")
	}
	if got := classifyProviderTrust("https://api.minimax.chat/v1", "official"); got != relayTrust {
		t.Fatalf("api.minimax.chat trust=%q, want %q", got, relayTrust)
	}
}

func TestV022_OverseasOfficialPresetsCanonicalProviderIDs(t *testing.T) {
	cases := []struct {
		name, provider, baseURL, host, model, keyEnv string
	}{
		{"openai", "openai", "https://api.openai.com/v1", "api.openai.com", "gpt-4.1", "TONGTOU_OPENAI_API_KEY"},
		{"grok", "xai", "https://api.x.ai/v1", "api.x.ai", "grok-4", "TONGTOU_XAI_API_KEY"},
		{"gemini", "google", "https://generativelanguage.googleapis.com/v1beta/openai", "generativelanguage.googleapis.com", "gemini-2.5-pro", "TONGTOU_GEMINI_API_KEY"},
	}
	for _, tc := range cases {
		p, ok := LookupOpenAICompatPreset(tc.name)
		if !ok || p.Provider != tc.provider || p.BaseURL != tc.baseURL || p.DefaultModel != tc.model || p.APIKeyEnv != tc.keyEnv || p.LocalLoopback || !p.RequiresAPIKey || p.ZeroCostLocal {
			t.Fatalf("preset %s mismatch: %+v ok=%t", tc.name, p, ok)
		}
		if !IsOfficialProviderHost(tc.host) || !providerMatchesOfficialHost(tc.provider, tc.host) {
			t.Fatalf("official host check failed for %s/%s", tc.provider, tc.host)
		}
		if got := classifyProviderTrust(tc.baseURL, "official"); got != "official" {
			t.Fatalf("trust for %s = %q, want official", tc.baseURL, got)
		}
		env := func(k string) (string, bool) {
			if k == tc.keyEnv {
				return "tongtou-test-secret-" + tc.name, true
			}
			return "", false
		}
		a, err := NewOpenAICompatFromPreset(tc.name, "", nil, env, nil)
		if err != nil {
			t.Fatalf("construct preset %s: %v", tc.name, err)
		}
		cap, err := a.Capabilities(context.Background())
		if err != nil || cap.Provider != tc.provider || cap.ProviderTrust != "official" || cap.BillingMode != BillingAPIMicroUSD || cap.AuthBinding != AuthAPIKey {
			t.Fatalf("preset %s capabilities: %+v err=%v", tc.name, cap, err)
		}
	}
}
