package adapter

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// ToolCallAssembler merges incremental ToolCallDelta events into completed ToolCalls.
type ToolCallAssembler struct {
	byIdx map[int]*ToolCall
}

// Add appends a delta chunk.
func (a *ToolCallAssembler) Add(d *ToolCallDelta) {
	if d == nil || d.Index < 0 || d.Index >= maxToolCallsPerMsg {
		return
	}
	if a.byIdx == nil {
		a.byIdx = map[int]*ToolCall{}
	}
	cur, ok := a.byIdx[d.Index]
	if !ok {
		if len(a.byIdx) >= maxToolCallsPerMsg {
			return
		}
		cur = &ToolCall{Type: "function"}
		a.byIdx[d.Index] = cur
	}
	if d.ID != "" {
		cur.ID = d.ID
	}
	if d.Type != "" {
		cur.Type = d.Type
	}
	if d.Name != "" && len(cur.Name) < 128 {
		cur.Name += d.Name
	}
	if d.ArgumentsDelta != "" && len(cur.Arguments)+len(d.ArgumentsDelta) <= maxToolArgBytes {
		cur.Arguments += d.ArgumentsDelta
	}
}

// Calls returns assembled tool calls ordered by index.
func (a *ToolCallAssembler) Calls() []ToolCall {
	if len(a.byIdx) == 0 {
		return nil
	}
	keys := make([]int, 0, len(a.byIdx))
	for k := range a.byIdx {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	out := make([]ToolCall, 0, len(keys))
	for _, k := range keys {
		if tc := a.byIdx[k]; tc != nil && tc.Name != "" {
			out = append(out, *tc)
		}
	}
	return out
}

// TransportSeatConfig configures a SeatAdapter backed by the unified ChatTransport layer.
type TransportSeatConfig struct {
	Spec       ProviderSpec
	Model      string
	Pricing    *OpenAICompatPricing
	Timeout    time.Duration
	EnvLookup  func(string) (string, bool)
	BaseClient *http.Client
}

// TransportSeatAdapter bridges ChatTransport into the frozen SeatAdapter interface.
type TransportSeatAdapter struct {
	mu          sync.Mutex
	spec        ProviderSpec
	model       string
	pricing     *OpenAICompatPricing
	timeout     time.Duration
	envLookup   func(string) (string, bool)
	transport   ChatTransport
	boundCredFP string
	receipts    map[string]Receipt
	inflight    map[string]context.CancelFunc
	stopped     bool
}

// NewTransportSeatAdapter validates cfg and constructs a ChatTransport-backed SeatAdapter.
func NewTransportSeatAdapter(cfg TransportSeatConfig) (*TransportSeatAdapter, error) {
	spec := NormalizeProviderSpec(cfg.Spec)
	if err := ValidateProviderSpec(spec); err != nil {
		return nil, err
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = spec.DefaultModel
	}
	if model == "" || strings.ContainsAny(model, "\r\n") {
		return nil, errors.New("model required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	tr, err := NewChatTransport(spec.Protocol, cfg.BaseClient)
	if err != nil {
		return nil, err
	}
	boundFP := ""
	if spec.RequiresAPIKey && cfg.EnvLookup != nil && spec.APIKeyEnv != "" {
		if k, ok := cfg.EnvLookup(spec.APIKeyEnv); ok && strings.TrimSpace(k) != "" {
			boundFP = CredentialFingerprint(strings.TrimSpace(k))
		}
	}
	return &TransportSeatAdapter{
		spec:        spec,
		model:       model,
		pricing:     cfg.Pricing,
		timeout:     cfg.Timeout,
		envLookup:   cfg.EnvLookup,
		transport:   tr,
		boundCredFP: boundFP,
		receipts:    map[string]Receipt{},
		inflight:    map[string]context.CancelFunc{},
	}, nil
}

func (a *TransportSeatAdapter) Capabilities(context.Context) (CapManifest, error) {
	if a == nil {
		return CapManifest{}, ErrAdapterUnavailable
	}
	u, _ := url.Parse(a.spec.BaseURL)
	local := u != nil && isLoopbackHost(u.Hostname())
	billing := BillingAPIMicroUSD
	auth := AuthAPIKey
	if local && !a.spec.RequiresAPIKey {
		billing, auth = BillingZeroLocal, AuthNone
	}
	trust := a.spec.Trust
	if a.spec.Source == SourceCustom && !local {
		trust = TrustCustomRemote
	}
	return CapManifest{
		Provider:          InferVendorFamily(a.spec, a.model),
		DispatchMode:      a.spec.Protocol,
		TransportKind:     TransportCompatHTTP,
		AuthBinding:       auth,
		Destination:       a.spec.BaseURL,
		CredFingerprint:   a.boundCredFP,
		BillingMode:       billing,
		CapabilityVersion: "v1",
		EffectiveMaxRisk:  protocol.RiskR0,
		RequiresNetwork:   !local,
		ProviderTrust:     trust,
		VerifiedAt:        time.Now().UTC(),
	}, nil
}

func (a *TransportSeatAdapter) Dispatch(ctx context.Context, env protocol.Envelope) (DispatchResult, error) {
	if !hasDispatchPermit(ctx) {
		return DispatchResult{}, ErrDispatchPermitRequired
	}
	if err := env.Validate(); err != nil {
		return DispatchResult{}, err
	}
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return DispatchResult{}, ErrAdapterUnavailable
	}
	a.mu.Unlock()

	key := ""
	if a.spec.RequiresAPIKey {
		if a.envLookup == nil || a.spec.APIKeyEnv == "" {
			return DispatchResult{}, errors.New("scoped API key unavailable")
		}
		v, ok := a.envLookup(a.spec.APIKeyEnv)
		v = strings.TrimSpace(v)
		if !ok || v == "" {
			return DispatchResult{}, errors.New("scoped API key unavailable")
		}
		if a.boundCredFP != "" && subtle.ConstantTimeCompare([]byte(CredentialFingerprint(v)), []byte(a.boundCredFP)) != 1 {
			return DispatchResult{}, ErrCredentialRevoked
		}
		key = v
	}
	callCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return DispatchResult{}, ErrAdapterUnavailable
	}
	a.inflight[env.EnvelopeID] = cancel
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.inflight, env.EnvelopeID); a.mu.Unlock() }()

	resp, err := a.transport.Complete(callCtx, ChatRequest{
		Provider: a.spec,
		APIKey:   key,
		Model:    a.model,
		Messages: []ChatMessage{{Role: "user", Content: env.Summary}},
	})
	if err != nil {
		return DispatchResult{}, err
	}
	summary := strings.TrimSpace(resp.Text)
	if summary == "" {
		return DispatchResult{}, errors.New("empty provider response")
	}
	var cost int64
	var costKnown bool
	if a.spec.Trust == TrustCustomLocal && !a.spec.RequiresAPIKey {
		costKnown = true
	} else if a.pricing != nil && resp.Usage != nil {
		p, e1 := ceilCost(int64(resp.Usage.InputTokens), a.pricing.PromptMicroUSDPer1M)
		c, e2 := ceilCost(int64(resp.Usage.OutputTokens), a.pricing.CompletionMicroUSDPer1M)
		if e1 != nil || e2 != nil {
			return DispatchResult{}, fmt.Errorf("%w", ErrCostOverflow)
		}
		cost, costKnown = p+c, true
	}
	receipt := Receipt{
		ExternalID:     env.EnvelopeID,
		Phase:          "receipt",
		Summary:        truncateUTF8Bytes(summary, protocol.MaxSummaryBytes),
		ActualMicroUSD: cost,
		CostKnown:      costKnown,
		At:             time.Now().UTC(),
	}
	a.mu.Lock()
	a.receipts[env.EnvelopeID] = receipt
	a.mu.Unlock()
	return DispatchResult{ExternalID: env.EnvelopeID, Phase: "receipt", Receipt: receipt}, nil
}

func (a *TransportSeatAdapter) PollReceipt(ctx context.Context, id string) (Receipt, error) {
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

func (a *TransportSeatAdapter) Interrupt(context.Context, bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = true
	for _, cancel := range a.inflight {
		cancel()
	}
	return nil
}
