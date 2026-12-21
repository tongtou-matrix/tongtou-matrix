package adapter

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var ErrRedirectForbidden = errors.New("provider redirect forbidden")
var ErrCostOverflow = errors.New("provider cost overflow or invalid usage")

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}
type OpenAICompatPricing struct{ PromptMicroUSDPer1M, CompletionMicroUSDPer1M int64 }
type OpenAICompatConfig struct {
	Provider, BaseURL, Model, APIKeyEnv      string
	RequiresAPIKey, ZeroCostLocal            bool
	allowLoopbackFixture                     bool `json:"-"`
	Pricing                                  *OpenAICompatPricing
	MaxRisk                                  protocol.RiskLevel
	Timeout                                  time.Duration
	EnvLookup                                func(string) (string, bool)
	Client                                   HTTPDoer
	ControlledProxyURL, ControlledProxyToken string
}
type OpenAICompatAdapter struct {
	mu          sync.Mutex
	cfg         OpenAICompatConfig
	endpoint    string
	boundCredFP string
	client      HTTPDoer
	receipts    map[string]Receipt
	inflight    map[string]context.CancelFunc
	stopped     bool
	backoff     time.Time
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func NewOpenAICompatFromPreset(name, modelOverride string, pricing *OpenAICompatPricing, envLookup func(string) (string, bool), client HTTPDoer) (*OpenAICompatAdapter, error) {
	p, ok := LookupOpenAICompatPreset(name)
	if !ok {
		return nil, fmt.Errorf("unknown provider preset")
	}
	model := p.DefaultModel
	if modelOverride != "" {
		model = modelOverride
	}
	return NewOpenAICompatAdapter(OpenAICompatConfig{Provider: p.Provider, BaseURL: p.BaseURL, Model: model,
		APIKeyEnv: p.APIKeyEnv, RequiresAPIKey: p.RequiresAPIKey, ZeroCostLocal: p.ZeroCostLocal,
		Pricing: pricing, MaxRisk: protocol.RiskR0, Timeout: 30 * time.Second, EnvLookup: envLookup, Client: client})
}

func hardenedClient(c HTTPDoer, timeout time.Duration) (HTTPDoer, error) {
	return hardenedClientWithFixture(c, timeout, false)
}

func hardenedClientWithFixture(c HTTPDoer, timeout time.Duration, allowFixture bool) (HTTPDoer, error) {
	if c == nil {
		c = &http.Client{}
	}
	h, ok := c.(*http.Client)
	if !ok {
		return nil, fmt.Errorf("unsupported HTTP client")
	}
	copyClient := *h
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if timeout > 0 {
		copyClient.Timeout = timeout
	}
	var transport *http.Transport
	if h.Transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
		transport.DialContext = nil
	} else {
		var ok bool
		transport, ok = h.Transport.(*http.Transport)
		if !ok {
			return nil, fmt.Errorf("unsupported HTTP transport")
		}
		transport = transport.Clone()
		if h.Transport == http.DefaultTransport {
			transport.DialContext = nil
		}
	}
	if err := applyTransportHardening(transport, timeout, allowFixture); err != nil {
		return nil, err
	}
	copyClient.Transport = transport
	return &copyClient, nil
}

func NewOpenAICompatAdapter(cfg OpenAICompatConfig) (*OpenAICompatAdapter, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("invalid provider URL")
	}
	local := isLoopbackHost(u.Hostname())
	trust := classifyProviderTrust(cfg.BaseURL, "")
	if trust == "invalid_forbidden" {
		return nil, fmt.Errorf("forbidden provider URL")
	}
	if local && cfg.ZeroCostLocal && cfg.Provider != "ollama" && !cfg.allowLoopbackFixture {
		return nil, fmt.Errorf("local zero-cost provider must be ollama")
	}
	if trust == "official" && !providerMatchesOfficialHost(cfg.Provider, u.Hostname()) {
		return nil, fmt.Errorf("official provider host mismatch")
	}
	if !local && u.Scheme != "https" {
		return nil, fmt.Errorf("remote provider requires HTTPS")
	}
	if cfg.ZeroCostLocal && !local {
		return nil, fmt.Errorf("zero-cost mode requires loopback")
	}
	if cfg.Provider == "" || cfg.Model == "" || strings.ContainsAny(cfg.Model, "\r\n") {
		return nil, fmt.Errorf("provider and model required")
	}
	if cfg.MaxRisk != protocol.RiskR0 && cfg.MaxRisk != protocol.RiskR1 {
		return nil, fmt.Errorf("unsupported adapter risk")
	}
	if cfg.RequiresAPIKey && cfg.APIKeyEnv == "" {
		return nil, fmt.Errorf("scoped API key name required")
	}
	if cfg.APIKeyEnv != "" && !strings.HasPrefix(cfg.APIKeyEnv, "TONGTOU_") {
		return nil, fmt.Errorf("unscoped API key name")
	}
	if !local && !cfg.RequiresAPIKey {
		return nil, fmt.Errorf("remote API key required")
	}
	if cfg.Pricing != nil && (cfg.Pricing.PromptMicroUSDPer1M < 0 || cfg.Pricing.CompletionMicroUSDPer1M < 0) {
		return nil, ErrCostOverflow
	}
	client, err := compatClient(cfg)
	if err != nil {
		return nil, err
	}
	if trust == relayTrust && !local {
		if err := validateRelayDestination(cfg.BaseURL); err != nil {
			return nil, err
		}
		h := client.(*http.Client)
		transport, err := NewRelayHardenedTransport(u.Hostname(), h.Transport.(*http.Transport), nil)
		if err != nil {
			return nil, err
		}
		h.Transport = transport
	}
	if cfg.ControlledProxyURL != "" || cfg.ControlledProxyToken != "" {
		if !strings.HasPrefix(cfg.BaseURL, "https://") {
			return nil, fmt.Errorf("controlled proxy requires HTTPS destination")
		}
		if err := controlledProxyTransport(client.(*http.Client).Transport.(*http.Transport), cfg.ControlledProxyURL, cfg.ControlledProxyToken, cfg.Timeout); err != nil {
			return nil, err
		}
	}
	base := strings.TrimRight(u.String(), "/")
	boundFP := ""
	if !cfg.ZeroCostLocal && cfg.RequiresAPIKey && cfg.EnvLookup != nil {
		if key, ok := cfg.EnvLookup(cfg.APIKeyEnv); ok {
			boundFP = CredentialFingerprint(key)
		}
	}
	return &OpenAICompatAdapter{cfg: cfg, endpoint: base + "/chat/completions", boundCredFP: boundFP, client: client,
		receipts: map[string]Receipt{}, inflight: map[string]context.CancelFunc{}}, nil
}

func (a *OpenAICompatAdapter) Capabilities(context.Context) (CapManifest, error) {
	if a == nil {
		return CapManifest{}, ErrAdapterUnavailable
	}
	u, _ := url.Parse(a.endpoint)
	billing := BillingAPIMicroUSD
	auth := AuthAPIKey
	if a.cfg.ZeroCostLocal {
		billing, auth = BillingZeroLocal, AuthNone
	}
	trust := classifyProviderTrust(a.endpoint, "")
	if a.cfg.allowLoopbackFixture {
		trust = "official"
	} else if a.cfg.ZeroCostLocal && a.cfg.Provider == "ollama" {
		trust = "local_loopback"
	}
	reachable := []string{a.cfg.Provider}
	ownership := ""
	if trust == relayTrust {
		reachable = nil
		ownership = "unverified"
	}
	return CapManifest{Provider: a.cfg.Provider, DispatchMode: "openai_compat_http", EffectiveMaxRisk: a.cfg.MaxRisk,
		TransportKind: TransportCompatHTTP, AuthBinding: auth, Destination: a.endpoint, CredFingerprint: a.boundCredFP,
		BillingMode: billing, CapabilityVersion: "v1",
		ProviderAtMostOnceGuaranteed: false, RequiresNetwork: !isLoopbackHost(u.Hostname()),
		ReachableProviders: reachable, ProviderTrust: trust, RemoteAccountOwnership: ownership, VerifiedAt: time.Now().UTC()}, nil
}

type openAIResponse struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     *int64 `json:"prompt_tokens"`
		CompletionTokens *int64 `json:"completion_tokens"`
	} `json:"usage"`
}

func ceilCost(tokens, rate int64) (int64, error) {
	if tokens < 0 || rate < 0 {
		return 0, ErrCostOverflow
	}
	hi, lo := bits.Mul64(uint64(tokens), uint64(rate))
	if hi != 0 {
		return 0, ErrCostOverflow
	}
	lo, carry := bits.Add64(lo, 999999, 0)
	if carry != 0 || lo/1000000 > math.MaxInt64 {
		return 0, ErrCostOverflow
	}
	return int64(lo / 1000000), nil
}

func (a *OpenAICompatAdapter) measuredCost(r openAIResponse) (int64, bool, error) {
	if a.cfg.ZeroCostLocal {
		return 0, true, nil
	}
	if a.cfg.Pricing == nil || r.Usage == nil || r.Usage.PromptTokens == nil || r.Usage.CompletionTokens == nil {
		return 0, false, nil
	}
	p, e := ceilCost(*r.Usage.PromptTokens, a.cfg.Pricing.PromptMicroUSDPer1M)
	if e != nil {
		return 0, false, e
	}
	c, e := ceilCost(*r.Usage.CompletionTokens, a.cfg.Pricing.CompletionMicroUSDPer1M)
	if e != nil || p > math.MaxInt64-c {
		return 0, false, ErrCostOverflow
	}
	return p + c, true, nil
}

func (a *OpenAICompatAdapter) Dispatch(ctx context.Context, env protocol.Envelope) (DispatchResult, error) {
	if !hasDispatchPermit(ctx) {
		return DispatchResult{}, ErrDispatchPermitRequired
	}
	if err := env.Validate(); err != nil {
		return DispatchResult{}, err
	}
	a.mu.Lock()
	blocked := a.stopped || time.Now().Before(a.backoff)
	a.mu.Unlock()
	if blocked {
		return DispatchResult{}, ErrAdapterUnavailable
	}
	key := ""
	if a.cfg.RequiresAPIKey {
		if a.cfg.EnvLookup == nil {
			return DispatchResult{}, fmt.Errorf("scoped API key unavailable")
		}
		v, ok := a.cfg.EnvLookup(a.cfg.APIKeyEnv)
		if !ok || v == "" {
			return DispatchResult{}, fmt.Errorf("scoped API key unavailable")
		}
		key = v
		if !a.cfg.ZeroCostLocal && (a.boundCredFP == "" || subtle.ConstantTimeCompare([]byte(CredentialFingerprint(key)), []byte(a.boundCredFP)) != 1) {
			return DispatchResult{}, ErrCredentialRevoked
		}
	}
	var body []byte
	var err error
	if a.cfg.Provider == "ollama" {
		body, err = a.localBody(ctx, env)
	} else if classifyProviderTrust(a.endpoint, "") == relayTrust && !a.cfg.allowLoopbackFixture {
		body, err = relayBodyFromContext(ctx)
	} else {
		body, err = json.Marshal(map[string]any{"model": a.cfg.Model, "messages": []map[string]string{{"role": "user", "content": env.Summary}}, "metadata": map[string]string{"stage_id": env.StageID}})
	}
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
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return DispatchResult{}, ErrAdapterUnavailable
	}
	a.inflight[env.EnvelopeID] = cancel
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.inflight, env.EnvelopeID); a.mu.Unlock() }()
	resp, err := a.client.Do(req)
	if err != nil {
		return DispatchResult{}, fmt.Errorf("provider transport failed: %w", err)
	}
	if resp == nil || resp.Body == nil {
		return DispatchResult{}, fmt.Errorf("invalid provider response")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return DispatchResult{}, ErrRedirectForbidden
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 429 {
		a.markBreaker(resp)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return DispatchResult{}, ProviderStatusError{StatusCode: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(raw) > 1<<20 {
		return DispatchResult{}, fmt.Errorf("provider response exceeds limit")
	}
	var parsed openAIResponse
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&parsed); err != nil {
		return DispatchResult{}, fmt.Errorf("invalid provider JSON")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return DispatchResult{}, fmt.Errorf("invalid provider JSON trailing data")
	}
	if len(parsed.Choices) == 0 || parsed.Choices[0].Message.Content == "" {
		return DispatchResult{}, fmt.Errorf("empty provider response")
	}
	if a.cfg.Provider == "ollama" && !completeLocalReply(parsed) {
		return DispatchResult{}, errors.New("OLLAMA_PARTIAL_RESPONSE")
	}
	cost, known, err := a.measuredCost(parsed)
	if err != nil {
		return DispatchResult{}, err
	}
	summary := parsed.Choices[0].Message.Content
	summary = truncateUTF8Bytes(summary, protocol.MaxSummaryBytes)
	receipt := Receipt{ExternalID: env.EnvelopeID, Phase: "receipt", Summary: summary, ActualMicroUSD: cost, CostKnown: known, At: time.Now().UTC()}
	a.mu.Lock()
	a.receipts[env.EnvelopeID] = receipt
	a.mu.Unlock()
	return DispatchResult{ExternalID: env.EnvelopeID, Phase: "receipt", Receipt: receipt}, nil
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	var b strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && n == 1 {
			s = s[1:]
			continue
		}
		if b.Len()+n > maxBytes {
			break
		}
		b.WriteString(s[:n])
		s = s[n:]
	}
	return b.String()
}

func (a *OpenAICompatAdapter) markBreaker(resp *http.Response) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		a.stopped = true
		return
	}
	delay := time.Minute
	if seconds, err := strconv.ParseInt(resp.Header.Get("Retry-After"), 10, 64); err == nil && seconds > 0 {
		if seconds > 60 {
			seconds = 60
		}
		delay = time.Duration(seconds) * time.Second
	}
	a.backoff = time.Now().Add(delay)
}

func (a *OpenAICompatAdapter) PollReceipt(ctx context.Context, id string) (Receipt, error) {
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

func (a *OpenAICompatAdapter) Interrupt(context.Context, bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = true
	for _, cancel := range a.inflight {
		cancel()
	}
	return nil
}
