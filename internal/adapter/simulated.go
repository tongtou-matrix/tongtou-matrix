package adapter

import (
	"context"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// SimulatedAdapter is the zero-network transport for the Slice 3 offline suite.
type SimulatedAdapter struct {
	mu       sync.Mutex
	receipts map[string]Receipt
	count    int
	stopped  bool
}

func NewSimulatedAdapter() *SimulatedAdapter {
	return &SimulatedAdapter{receipts: make(map[string]Receipt)}
}

func (a *SimulatedAdapter) Capabilities(context.Context) (CapManifest, error) {
	return CapManifest{Provider: "simulated", DispatchMode: "offline", EffectiveMaxRisk: protocol.RiskR0,
		ProviderAtMostOnceGuaranteed: true, ReachableProviders: nil, VerifiedAt: time.Now().UTC()}, nil
}

func (a *SimulatedAdapter) Dispatch(ctx context.Context, env protocol.Envelope) (DispatchResult, error) {
	if err := env.Validate(); err != nil {
		return DispatchResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return DispatchResult{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped {
		return DispatchResult{}, ErrAdapterUnavailable
	}
	if _, exists := a.receipts[env.EnvelopeID]; exists {
		return DispatchResult{}, ErrExternalIndeterminate
	}
	r := Receipt{ExternalID: env.EnvelopeID, Phase: "receipt", Summary: "simulated offline response", CostKnown: true, At: time.Now().UTC()}
	a.receipts[env.EnvelopeID] = r
	a.count++
	return DispatchResult{ExternalID: env.EnvelopeID, Phase: "receipt", Receipt: r}, nil
}

func (a *SimulatedAdapter) PollReceipt(_ context.Context, extID string) (Receipt, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.receipts[extID]
	if !ok {
		return Receipt{}, ErrExternalIndeterminate
	}
	return r, nil
}

func (a *SimulatedAdapter) Interrupt(context.Context, bool) error {
	a.mu.Lock()
	a.stopped = true
	a.mu.Unlock()
	return nil
}

func (a *SimulatedAdapter) DispatchCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.count
}
