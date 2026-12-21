package adapter

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const anthropicMaxResponseBytes = 1 << 20

// BreakerChecker is satisfied structurally by safety.Breaker without an L3->L3 import.
type BreakerChecker interface {
	Check(hops, spentMicroUSD, repeatedErrors int64, now time.Time) error
}

// AnthropicAPIConfig configures the direct HTTPS Anthropic Messages API adapter.
type AnthropicAPIConfig struct {
	BaseURL, Model, APIKeyEnv, APIVersion    string
	MaxTokens                                int
	MaxRisk                                  protocol.RiskLevel
	Timeout                                  time.Duration
	Pricing                                  *OpenAICompatPricing
	EnvLookup                                func(string) (string, bool)
	Client                                   HTTPDoer
	ControlledProxyURL, ControlledProxyToken string
	testDoer                                 HTTPDoer
	Breaker                                  BreakerChecker
}

// DefaultAnthropicAPIConfig returns the official Anthropic Messages API defaults.
func DefaultAnthropicAPIConfig() AnthropicAPIConfig {
	return AnthropicAPIConfig{BaseURL: "https://api.anthropic.com", Model: "claude-sonnet-5-5", APIKeyEnv: "TONGTOU_ANTHROPIC_API_KEY", APIVersion: "2023-06-01", MaxTokens: 4096, MaxRisk: protocol.RiskR0, Timeout: 30 * time.Second}
}

// AnthropicAPIAdapter implements SeatAdapter over the official Anthropic Messages API (separate from cli.go ClaudeAdapter).
type AnthropicAPIAdapter struct {
	mu                            sync.Mutex
	cfg                           AnthropicAPIConfig
	endpoint, boundCredFP         string
	client                        HTTPDoer
	receipts                      map[string]Receipt
	inflight                      map[string]context.CancelFunc
	stopped                       bool
	backoff                       time.Time
	hops, spentMicroUSD, repeatEr int64
}

func hardenAnthropicHTTPClient(c HTTPDoer, timeout time.Duration) (HTTPDoer, error) {
	hardened, err := hardenedClient(c, timeout)
	if err != nil {
		return nil, err
	}
	tr := hardened.(*http.Client).Transport.(*http.Transport)
	if tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify {
		return nil, fmt.Errorf("insecure TLS forbidden")
	}
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else if tr.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		tr.TLSClientConfig = tr.TLSClientConfig.Clone()
		tr.TLSClientConfig.MinVersion = tls.VersionTLS12
	}
	return hardened, nil
}

// NewAnthropicAPIAdapter validates config and constructs an official Anthropic Messages API adapter.
func NewAnthropicAPIAdapter(cfg AnthropicAPIConfig) (*AnthropicAPIAdapter, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.APIVersion == "" {
		cfg.APIVersion = "2023-06-01"
	}
	if cfg.MaxTokens == 0 {
		cfg.MaxTokens = 4096
	}
	if cfg.MaxRisk == "" {
		cfg.MaxRisk = protocol.RiskR0
	}
	if cfg.MaxTokens < 0 || (cfg.MaxRisk != protocol.RiskR0 && cfg.MaxRisk != protocol.RiskR1) {
		return nil, fmt.Errorf("invalid anthropic max_tokens or risk")
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Port() == "15721" ||
		!IsOfficialProviderHost(u.Hostname()) || !providerMatchesOfficialHost("anthropic", u.Hostname()) {
		return nil, fmt.Errorf("official https anthropic base URL required")
	}
	if cfg.Model == "" {
		cfg.Model = "claude-sonnet-5-5"
	}
	if strings.ContainsAny(cfg.Model, "\r\n") || strings.ContainsAny(cfg.APIVersion, "\r\n") || cfg.APIKeyEnv == "" || !strings.HasPrefix(cfg.APIKeyEnv, "TONGTOU_") {
		return nil, fmt.Errorf("invalid anthropic model, version, or scoped TONGTOU_ API key")
	}
	if cfg.Pricing != nil && (cfg.Pricing.PromptMicroUSDPer1M < 0 || cfg.Pricing.CompletionMicroUSDPer1M < 0) {
		return nil, ErrCostOverflow
	}
	var client HTTPDoer
	if cfg.testDoer != nil && cfg.Client == nil {
		client = cfg.testDoer
	} else {
		client, err = hardenAnthropicHTTPClient(cfg.Client, cfg.Timeout)
		if err != nil {
			return nil, err
		}
		if err := controlledProxyTransport(client.(*http.Client).Transport.(*http.Transport), cfg.ControlledProxyURL, cfg.ControlledProxyToken, cfg.Timeout); err != nil {
			return nil, err
		}
	}
	boundFP := ""
	if cfg.EnvLookup != nil {
		if key, ok := cfg.EnvLookup(cfg.APIKeyEnv); ok && key != "" {
			boundFP = CredentialFingerprint(key)
		}
	}
	return &AnthropicAPIAdapter{
		cfg: cfg, endpoint: strings.TrimRight(u.String(), "/") + "/v1/messages", boundCredFP: boundFP,
		client: client, receipts: map[string]Receipt{}, inflight: map[string]context.CancelFunc{},
	}, nil
}

func (a *AnthropicAPIAdapter) Capabilities(context.Context) (CapManifest, error) {
	if a == nil {
		return CapManifest{}, ErrAdapterUnavailable
	}
	return CapManifest{
		Provider: "anthropic", DispatchMode: "anthropic_messages", EffectiveMaxRisk: a.cfg.MaxRisk,
		TransportKind: TransportCompatHTTP, AuthBinding: AuthAPIKey, Destination: a.endpoint,
		CredFingerprint: a.boundCredFP, BillingMode: BillingAPIMicroUSD, CapabilityVersion: "v1",
		ProviderAtMostOnceGuaranteed: false, RequiresNetwork: true, ReachableProviders: []string{"anthropic"},
		ProviderTrust: "official", VerifiedAt: time.Now().UTC(),
	}, nil
}

type anthropicMessagesResponse struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Usage *struct {
		InputTokens  *int64 `json:"input_tokens"`
		OutputTokens *int64 `json:"output_tokens"`
	} `json:"usage"`
}

func (a *AnthropicAPIAdapter) measuredCost(r anthropicMessagesResponse) (int64, bool, error) {
	if a.cfg.Pricing == nil || r.Usage == nil || r.Usage.InputTokens == nil || r.Usage.OutputTokens == nil {
		return 0, false, nil
	}
	inCost, err := ceilCost(*r.Usage.InputTokens, a.cfg.Pricing.PromptMicroUSDPer1M)
	if err != nil {
		return 0, false, err
	}
	outCost, err := ceilCost(*r.Usage.OutputTokens, a.cfg.Pricing.CompletionMicroUSDPer1M)
	if err != nil || inCost > math.MaxInt64-outCost {
		return 0, false, ErrCostOverflow
	}
	return inCost + outCost, true, nil
}

func (a *AnthropicAPIAdapter) lookupBoundKey() (string, error) {
	if a.cfg.EnvLookup == nil {
		return "", fmt.Errorf("scoped API key unavailable")
	}
	key, ok := a.cfg.EnvLookup(a.cfg.APIKeyEnv)
	if !ok || key == "" {
		return "", fmt.Errorf("scoped API key unavailable")
	}
	if a.boundCredFP == "" || subtle.ConstantTimeCompare([]byte(CredentialFingerprint(key)), []byte(a.boundCredFP)) != 1 {
		return "", ErrCredentialRevoked
	}
	return key, nil
}

func decodeAnthropicBody(raw []byte) (anthropicMessagesResponse, string, error) {
	var parsed anthropicMessagesResponse
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&parsed); err != nil {
		return parsed, "", fmt.Errorf("invalid provider JSON")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return parsed, "", fmt.Errorf("invalid provider JSON trailing data")
	}
	var out strings.Builder
	for _, b := range parsed.Content {
		if b.Type == "text" && b.Text != "" {
			out.WriteString(b.Text)
		}
	}
	if out.Len() == 0 {
		return parsed, "", fmt.Errorf("empty provider response")
	}
	return parsed, out.String(), nil
}

func (a *AnthropicAPIAdapter) Dispatch(ctx context.Context, env protocol.Envelope) (DispatchResult, error) {
	if !hasDispatchPermit(ctx) {
		return DispatchResult{}, ErrDispatchPermitRequired
	}
	if err := env.Validate(); err != nil {
		return DispatchResult{}, err
	}
	a.mu.Lock()
	blocked := a.stopped || time.Now().Before(a.backoff) || (a.cfg.Breaker != nil && a.cfg.Breaker.Check(a.hops, a.spentMicroUSD, a.repeatEr, time.Now()) != nil)
	a.mu.Unlock()
	if blocked {
		return DispatchResult{}, ErrAdapterUnavailable
	}
	key, err := a.lookupBoundKey()
	if err != nil {
		return DispatchResult{}, err
	}
	body, err := json.Marshal(map[string]any{"model": a.cfg.Model, "max_tokens": a.cfg.MaxTokens, "messages": []map[string]string{{"role": "user", "content": env.Summary}}})
	if err != nil {
		return DispatchResult{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, a.endpoint, bytes.NewReader(body))
	if err != nil {
		return DispatchResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", a.cfg.APIVersion)
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return DispatchResult{}, ErrAdapterUnavailable
	}
	a.inflight[env.EnvelopeID] = cancel
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.inflight, env.EnvelopeID); a.mu.Unlock() }()
	resp, err := a.client.Do(req)
	if err != nil || resp == nil || resp.Body == nil {
		a.mu.Lock()
		a.repeatEr++
		a.mu.Unlock()
		if err != nil {
			return DispatchResult{}, fmt.Errorf("provider transport failed: %w", err)
		}
		return DispatchResult{}, fmt.Errorf("invalid provider response")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return DispatchResult{}, ErrRedirectForbidden
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		a.markBreaker(resp)
		return DispatchResult{}, ProviderStatusError{StatusCode: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, anthropicMaxResponseBytes+1))
	if err != nil || len(raw) > anthropicMaxResponseBytes {
		return DispatchResult{}, fmt.Errorf("provider response exceeds limit")
	}
	parsed, text, err := decodeAnthropicBody(raw)
	if err != nil {
		return DispatchResult{}, err
	}
	cost, known, err := a.measuredCost(parsed)
	if err != nil {
		return DispatchResult{}, err
	}
	// The HTTP body is bounded above. Preserve the full response in the
	// receipt so a later correction or contrary verdict cannot disappear.
	receipt := Receipt{ExternalID: env.EnvelopeID, Phase: "receipt", Summary: text, ActualMicroUSD: cost, CostKnown: known, At: time.Now().UTC()}
	a.mu.Lock()
	a.hops++
	if known && a.spentMicroUSD <= math.MaxInt64-cost {
		a.spentMicroUSD += cost
	}
	a.repeatEr = 0
	a.receipts[env.EnvelopeID] = receipt
	a.mu.Unlock()
	return DispatchResult{ExternalID: env.EnvelopeID, Phase: "receipt", Receipt: receipt}, nil
}

func (a *AnthropicAPIAdapter) markBreaker(resp *http.Response) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.repeatEr++
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		a.stopped = true
		return
	}
	if resp.StatusCode != 429 {
		return
	}
	delay := time.Minute
	if seconds, err := strconv.ParseInt(resp.Header.Get("Retry-After"), 10, 64); err == nil && seconds > 0 {
		delay = time.Duration(min(seconds, 60)) * time.Second
	}
	a.backoff = time.Now().Add(delay)
}

func (a *AnthropicAPIAdapter) PollReceipt(ctx context.Context, id string) (Receipt, error) {
	if !hasDispatchPermit(ctx) {
		return Receipt{}, ErrDispatchPermitRequired
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.receipts[id]
	if !ok {
		return Receipt{}, ErrExternalIndeterminate
	}
	return r, nil
}

func (a *AnthropicAPIAdapter) Interrupt(context.Context, bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = true
	for _, cancel := range a.inflight {
		cancel()
	}
	return nil
}
