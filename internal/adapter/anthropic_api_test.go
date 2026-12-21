package adapter

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type stubBreaker struct{ repeatErrCap int64 }

func (s stubBreaker) Check(_, _, repeatedErrors int64, _ time.Time) error {
	if repeatedErrors > s.repeatErrCap {
		return errors.New("breaker hard cap exceeded")
	}
	return nil
}

type mockAnthropicDoer struct {
	calls atomic.Int64
	fn    func(*http.Request) (*http.Response, error)
}

func (m *mockAnthropicDoer) Do(req *http.Request) (*http.Response, error) {
	m.calls.Add(1)
	return m.fn(req)
}

func mockHTTPResponse(status int, body string, headers map[string]string) *http.Response {
	h := make(http.Header)
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestAnthropicAPI_CapabilitiesPassRouteValidate(t *testing.T) {
	cfg := DefaultAnthropicAPIConfig()
	cfg.EnvLookup = func(k string) (string, bool) {
		if k == "TONGTOU_ANTHROPIC_API_KEY" {
			return "sk-ant-test-secret-001", true
		}
		return "", false
	}
	a, err := NewAnthropicAPIAdapter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	hc, ok := a.client.(*http.Client)
	if !ok || hc.CheckRedirect == nil {
		t.Fatal("default client not hardened")
	}
	tr, ok := hc.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil || tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		t.Fatal("default transport missing proxy/TLS hardening")
	}
	cap, err := a.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cap.Provider != "anthropic" || cap.DispatchMode != "anthropic_messages" || cap.TransportKind != TransportCompatHTTP ||
		cap.AuthBinding != AuthAPIKey || cap.BillingMode != BillingAPIMicroUSD || cap.ProviderTrust != "official" ||
		!cap.RequiresNetwork || len(cap.ReachableProviders) != 1 || cap.ReachableProviders[0] != "anthropic" ||
		cap.Destination != "https://api.anthropic.com/v1/messages" {
		t.Fatalf("unexpected capabilities: %+v", cap)
	}
	route := Route{
		SeatID:            "claude-api",
		ProviderFamily:    cap.Provider,
		TransportKind:     cap.TransportKind,
		AuthBinding:       cap.AuthBinding,
		CapabilityVersion: cap.CapabilityVersion,
		Destination:       cap.Destination,
		CredFingerprint:   cap.CredFingerprint,
		BillingMode:       cap.BillingMode,
		ProviderTrust:     cap.ProviderTrust,
	}
	if err := route.Validate(); err != nil {
		t.Fatalf("route validation failed: %v", err)
	}
}

func TestAnthropicAPI_DispatchSuccessHeadersAndCost(t *testing.T) {
	var gotPath, gotKey, gotVer, gotCT string
	var gotPayload map[string]any
	doer := &mockAnthropicDoer{fn: func(req *http.Request) (*http.Response, error) {
		gotPath = req.URL.Scheme + "://" + req.URL.Host + req.URL.Path
		gotKey = req.Header.Get("x-api-key")
		gotVer = req.Header.Get("anthropic-version")
		gotCT = req.Header.Get("Content-Type")
		raw, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(raw, &gotPayload)
		return mockHTTPResponse(http.StatusOK, `{"content":[{"type":"thinking","text":"skip"},{"type":"text","text":"verified reply"}],"usage":{"input_tokens":1000,"output_tokens":500}}`, nil), nil
	}}
	cfg := DefaultAnthropicAPIConfig()
	cfg.Pricing = &OpenAICompatPricing{PromptMicroUSDPer1M: 3000000, CompletionMicroUSDPer1M: 15000000}
	cfg.testDoer = doer
	cfg.EnvLookup = func(k string) (string, bool) {
		if k == "TONGTOU_ANTHROPIC_API_KEY" {
			return "sk-ant-valid-key", true
		}
		return "", false
	}
	a, err := NewAnthropicAPIAdapter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnvelope("anthropic-ok-1")
	if _, err := a.Dispatch(context.Background(), env); !errors.Is(err, ErrDispatchPermitRequired) || doer.calls.Load() != 0 {
		t.Fatalf("missing permit bypassed: err=%v calls=%d", err, doer.calls.Load())
	}
	env.DataClass = protocol.DataClassP3
	if _, err := a.Dispatch(authorizedContext(context.Background()), env); err == nil || doer.calls.Load() != 0 {
		t.Fatalf("P3 reached HTTP: err=%v calls=%d", err, doer.calls.Load())
	}
	env.DataClass = protocol.DataClassP0
	res, err := a.Dispatch(authorizedContext(context.Background()), env)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "https://api.anthropic.com/v1/messages" || gotKey != "sk-ant-valid-key" || gotVer != "2023-06-01" || gotCT != "application/json" {
		t.Fatalf("headers/path mismatch: path=%q key=%q ver=%q ct=%q", gotPath, gotKey, gotVer, gotCT)
	}
	if gotPayload["model"] != "claude-sonnet-5-5" || gotPayload["max_tokens"] != float64(4096) {
		t.Fatalf("unexpected payload: %+v", gotPayload)
	}
	if res.Receipt.Summary != "verified reply" || !res.Receipt.CostKnown || res.Receipt.ActualMicroUSD != 10500 {
		t.Fatalf("unexpected receipt: %+v", res.Receipt)
	}
	polled, err := a.PollReceipt(authorizedContext(context.Background()), env.EnvelopeID)
	if err != nil || polled.Summary != "verified reply" {
		t.Fatalf("poll failed: %+v %v", polled, err)
	}
	if _, err := a.PollReceipt(context.Background(), env.EnvelopeID); !errors.Is(err, ErrDispatchPermitRequired) {
		t.Fatalf("poll permit bypass: %v", err)
	}
}

func TestAnthropicAPI_CredentialSwapAndHostPolicy(t *testing.T) {
	currentKey := "sk-ant-initial"
	doer := &mockAnthropicDoer{fn: func(*http.Request) (*http.Response, error) {
		return mockHTTPResponse(http.StatusOK, `{"content":[{"type":"text","text":"ok"}]}`, nil), nil
	}}
	cfg := DefaultAnthropicAPIConfig()
	cfg.testDoer = doer
	cfg.EnvLookup = func(k string) (string, bool) {
		if k == "TONGTOU_ANTHROPIC_API_KEY" {
			return currentKey, true
		}
		return "", false
	}
	a, err := NewAnthropicAPIAdapter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	currentKey = "sk-ant-swapped"
	if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("anthropic-swap-1")); !errors.Is(err, ErrCredentialRevoked) || doer.calls.Load() != 0 {
		t.Fatalf("credential swap allowed: err=%v calls=%d", err, doer.calls.Load())
	}

	for _, badURL := range []string{
		"https://api.anthropic.com.evil.example",
		"http://api.anthropic.com",
		"https://api.openai.com",
		"http://127.0.0.1:8080",
	} {
		bad := DefaultAnthropicAPIConfig()
		bad.BaseURL = badURL
		if _, err := NewAnthropicAPIAdapter(bad); err == nil {
			t.Fatalf("host policy accepted forbidden URL: %s", badURL)
		}
	}
	badKey := DefaultAnthropicAPIConfig()
	badKey.APIKeyEnv = "ANTHROPIC_API_KEY"
	if _, err := NewAnthropicAPIAdapter(badKey); err == nil {
		t.Fatal("unscoped ANTHROPIC_API_KEY accepted")
	}
}

func TestAnthropicAPI_RedirectBreaker401429AndMalformedBodies(t *testing.T) {
	envLookup := func(k string) (string, bool) { return "sk-ant-k", k == "TONGTOU_ANTHROPIC_API_KEY" }

	t.Run("redirect_302_rejected", func(t *testing.T) {
		doer := &mockAnthropicDoer{fn: func(*http.Request) (*http.Response, error) {
			return mockHTTPResponse(http.StatusFound, "", map[string]string{"Location": "https://evil.example"}), nil
		}}
		cfg := DefaultAnthropicAPIConfig()
		cfg.testDoer, cfg.EnvLookup = doer, envLookup
		a, err := NewAnthropicAPIAdapter(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("anthropic-redir-1")); !errors.Is(err, ErrRedirectForbidden) || doer.calls.Load() != 1 {
			t.Fatalf("expected ErrRedirectForbidden, got %v calls=%d", err, doer.calls.Load())
		}
	})

	for _, status := range []int{401, 429} {
		t.Run("status_"+http.StatusText(status), func(t *testing.T) {
			doer := &mockAnthropicDoer{fn: func(*http.Request) (*http.Response, error) {
				return mockHTTPResponse(status, `{"error":"denied"}`, map[string]string{"Retry-After": "30"}), nil
			}}
			cfg := DefaultAnthropicAPIConfig()
			cfg.testDoer, cfg.EnvLookup = doer, envLookup
			cfg.Breaker = stubBreaker{repeatErrCap: 0}
			a, err := NewAnthropicAPIAdapter(cfg)
			if err != nil {
				t.Fatal(err)
			}
			_, err = a.Dispatch(authorizedContext(context.Background()), testEnvelope("anthropic-err-1"))
			var statusErr ProviderStatusError
			if !errors.As(err, &statusErr) || statusErr.StatusCode != status || doer.calls.Load() != 1 {
				t.Fatalf("status=%d err=%v calls=%d", status, err, doer.calls.Load())
			}
			if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("anthropic-err-2")); !errors.Is(err, ErrAdapterUnavailable) || doer.calls.Load() != 1 {
				t.Fatalf("status=%d breaker did not stop/backoff: err=%v calls=%d", status, err, doer.calls.Load())
			}
		})
	}

	t.Run("trailing_json_and_oversize_rejected", func(t *testing.T) {
		bodies := []string{
			`{"content":[{"type":"text","text":"ok"}]}{"extra":1}`,
			`{"content":[{"type":"text","text":"` + string(bytes.Repeat([]byte("a"), 1<<20+32)) + `"}]}`,
		}
		for i, body := range bodies {
			doer := &mockAnthropicDoer{fn: func(*http.Request) (*http.Response, error) {
				return mockHTTPResponse(http.StatusOK, body, nil), nil
			}}
			cfg := DefaultAnthropicAPIConfig()
			cfg.testDoer, cfg.EnvLookup = doer, envLookup
			a, err := NewAnthropicAPIAdapter(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("anthropic-bad-body-"+string(rune('0'+i)))); err == nil || doer.calls.Load() != 1 {
				t.Fatalf("case %d invalid body check failed: err=%v calls=%d", i, err, doer.calls.Load())
			}
		}
	})

	t.Run("foreign_http_doer_rejected_on_public_client", func(t *testing.T) {
		bad := DefaultAnthropicAPIConfig()
		bad.EnvLookup = envLookup
		bad.Client = &mockAnthropicDoer{fn: func(*http.Request) (*http.Response, error) {
			return mockHTTPResponse(http.StatusOK, `{"content":[{"type":"text","text":"ok"}]}`, nil), nil
		}}
		if _, err := NewAnthropicAPIAdapter(bad); err == nil {
			t.Fatal("expected non-*http.Client on public Client field to be rejected")
		}
	})

	t.Run("interrupt_stops_adapter", func(t *testing.T) {
		doer := &mockAnthropicDoer{fn: func(*http.Request) (*http.Response, error) {
			return mockHTTPResponse(http.StatusOK, `{"content":[{"type":"text","text":"ok"}]}`, nil), nil
		}}
		cfg := DefaultAnthropicAPIConfig()
		cfg.testDoer, cfg.EnvLookup = doer, envLookup
		a, err := NewAnthropicAPIAdapter(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Interrupt(context.Background(), true); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("anthropic-int-1")); !errors.Is(err, ErrAdapterUnavailable) || doer.calls.Load() != 0 {
			t.Fatalf("interrupt failed: err=%v calls=%d", err, doer.calls.Load())
		}
	})
}

func TestAnthropicVerbatimBlocksAndLongReceipt(t *testing.T) {
	first := "中文\r\n  VERDICT: ACCEP"
	tail := "T\r\n" + strings.Repeat("验证", protocol.MaxSummaryBytes) + "\r\nVERDICT: CONTEST  \t"
	blocks := []map[string]string{}
	for _, s := range []string{"中", "文\r", "\n  VERDICT: ACCEP", "T", tail[1:]} {
		blocks = append(blocks, map[string]string{"type": "text", "text": s})
	}
	data, err := json.Marshal(map[string]any{"content": blocks})
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultAnthropicAPIConfig()
	cfg.EnvLookup = func(k string) (string, bool) { return "fixture", k == cfg.APIKeyEnv }
	cfg.testDoer = &mockAnthropicDoer{fn: func(*http.Request) (*http.Response, error) {
		return mockHTTPResponse(200, string(data), nil), nil
	}}
	a, err := NewAnthropicAPIAdapter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := authorizedContext(context.Background())
	res, err := a.Dispatch(ctx, testEnvelope("long-blocks"))
	if err != nil || res.Receipt.Summary != first+tail {
		t.Fatalf("dispatch lost verdict: %v", err)
	}
	r, err := a.PollReceipt(ctx, res.ExternalID)
	if err != nil || r.Summary != first+tail {
		t.Fatalf("poll lost verdict: %v", err)
	}
}
