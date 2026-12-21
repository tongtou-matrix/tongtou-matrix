package adapter

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var ErrGateUnavailable = errors.New("required safety gate unavailable")

type DispatchRequest struct {
	Envelope                 protocol.Envelope
	Risk                     protocol.RiskLevel
	RequiresNetwork          bool
	EgressGrantID            string
	Destination              string
	IdempotencyKey           string
	ExternalActionID         string
	Provenance               provenance.Record
	Reviewer                 provenance.Reviewer
	RequireIndependentReview bool
	EstimatedTokens          int64
	RouteKey                 string
	QuotaOverrideApprovalID  string
	RelayArtifactIDs         []string
	RelayMaxCompletionTokens int
	RelayR1SandboxAuthID     string
	RelayDeclaredSharedCred  bool
}

type CostBoundVerifier func(context.Context, DispatchRequest) (int64, error)

type boundSeat struct {
	adapter         SeatAdapter
	expected        CapManifest
	rebinding       bool
	checkpointHeld  bool
	checkpointID    uint64
	frozen          bool
	revoked         bool
	inflightCount   int
	revocationEpoch uint64
}

// Dispatcher is the L3 policy gate; all mutable external actions are ledgered first.
type Dispatcher struct {
	seatLifecycleMu            sync.Mutex
	mu                         sync.Mutex
	Store                      DispatchStore
	R1WriteGate                func() error
	UsageBillingGate           func() error
	CostBoundVerifier          CostBoundVerifier
	OnLeadHalt                 func() error
	OwnerReassignVerifier      func(string, string) error
	OwnerACKVerifier           OwnerACKVerifier
	OfficialCLISandboxGate     OfficialCLISandboxGate
	RelayR1SandboxAuthVerifier func(context.Context, string) error
	relayPricingVerifier       func(SeatAdapter, int) error
	RelayRegistry              *RelayArtifactRegistry
	relayEnabled               map[string]relayEnableBinding
	relayCostAttesters         map[string]ed25519.PublicKey
	QuotaPolicy                QuotaPolicy
	checkpointSeq              uint64
	seats                      map[string]boundSeat
	inflight                   map[string]inflightDispatch
	leadUnavailable            bool
	openBlockers               []string
}

func NewDispatcher(st DispatchStore) *Dispatcher {
	return &Dispatcher{Store: st, seats: make(map[string]boundSeat), inflight: make(map[string]inflightDispatch), relayEnabled: make(map[string]relayEnableBinding), relayCostAttesters: make(map[string]ed25519.PublicKey), QuotaPolicy: DefaultQuotaPolicy()}
}

func (d *Dispatcher) RebindSeat(ctx context.Context, taskID, seat string, a SeatAdapter, next CapManifest, approvalID string) error {
	return d.rebindSeat(ctx, CheckpointToken{}, taskID, seat, a, next, approvalID, false)
}

func (d *Dispatcher) RebindSeatWithCheckpoint(ctx context.Context, token CheckpointToken, taskID, seat string, a SeatAdapter, next CapManifest, approvalID string) error {
	return d.rebindSeat(ctx, token, taskID, seat, a, next, approvalID, true)
}

func (d *Dispatcher) rebindSeat(ctx context.Context, token CheckpointToken, taskID, seat string, a SeatAdapter, next CapManifest, approvalID string, withCheckpoint bool) error {
	if a == nil || next.Provider == "" || taskID == "" || approvalID == "" {
		return ErrGateUnavailable
	}
	d.mu.Lock()
	b, ok := d.seats[seat]
	if !ok || d.OwnerACKVerifier == nil || b.inflightCount != 0 || b.rebinding || (withCheckpoint && (!b.checkpointHeld || b.checkpointID != token.ID || token.Seat != seat || token.ID == 0)) || (!withCheckpoint && b.checkpointHeld) {
		d.mu.Unlock()
		return ErrCheckpointRequired
	}
	startEpoch, old := b.revocationEpoch, b.expected
	b.rebinding = true
	d.seats[seat] = b
	d.mu.Unlock()
	fail := func(err error) error {
		d.mu.Lock()
		b := d.seats[seat]
		b.frozen = true
		b.rebinding = false
		b.checkpointHeld = false
		b.checkpointID = 0
		d.seats[seat] = b
		d.mu.Unlock()
		return err
	}
	digest, err := CanonicalRebindDigest(taskID, seat, old, next)
	if err != nil {
		return fail(err)
	}
	if err := d.OwnerACKVerifier(ctx, approvalID, "route.rebind", digest); err != nil {
		return fail(err)
	}
	d.seatLifecycleMu.Lock()
	defer d.seatLifecycleMu.Unlock()
	d.mu.Lock()
	b = d.seats[seat]
	if b.revocationEpoch != startEpoch || b.revoked {
		b.frozen, b.revoked, b.rebinding, b.checkpointHeld, b.checkpointID = true, true, false, false, 0
		d.seats[seat] = b
		d.mu.Unlock()
		return ErrCredentialRevoked
	}
	d.mu.Unlock()
	if d.Store == nil {
		return fail(ErrGateUnavailable)
	}
	if _, err := d.Store.AppendEventAndAudit(taskID, "route.rebind", "dispatcher", `{"owner_ack":true}`, "", ""); err != nil {
		return fail(err)
	}
	d.mu.Lock()
	b = d.seats[seat]
	b.adapter, b.expected = a, next
	delete(d.relayEnabled, seat)
	b.rebinding, b.checkpointHeld, b.checkpointID, b.frozen, b.revoked = false, false, 0, false, false
	d.seats[seat] = b
	d.mu.Unlock()
	return nil
}

func (d *Dispatcher) RevokeCredential(ctx context.Context, taskID, seat, grantID, reason string) error {
	d.seatLifecycleMu.Lock()
	defer d.seatLifecycleMu.Unlock()
	d.mu.Lock()
	b, ok := d.seats[seat]
	if !ok {
		d.mu.Unlock()
		return ErrAdapterUnavailable
	}
	b.revocationEpoch++
	b.revoked = true
	delete(d.relayEnabled, seat)
	b.frozen = true
	b.checkpointHeld = false
	b.checkpointID = 0
	d.seats[seat] = b
	for _, flight := range d.inflight {
		if flight.seat == seat {
			flight.cancel()
		}
	}
	d.mu.Unlock()
	if d.Store == nil {
		return ErrGateUnavailable
	}
	if grantID != "" {
		if err := d.Store.RevokeEgressGrantContext(ctx, grantID, "dispatcher", time.Now().Unix()); err != nil {
			return err
		}
	}
	_, err := d.Store.AppendEventAndAudit(taskID, "credential.revoked", "dispatcher", `{"revoked":true}`, "", "")
	return err
}

func (d *Dispatcher) BindSeat(seat string, a SeatAdapter, expected CapManifest) error {
	if seat == "" || a == nil || expected.Provider == "" {
		return ErrAdapterUnavailable
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.seats[seat]; ok {
		return fmt.Errorf("seat %s already bound", seat)
	}
	d.seats[seat] = boundSeat{adapter: a, expected: expected}
	return nil
}

func (d *Dispatcher) SetOpenBlockers(items []string) {
	d.mu.Lock()
	d.openBlockers = append([]string(nil), items...)
	d.mu.Unlock()
}

func (d *Dispatcher) OpenBlockers() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.openBlockers...)
}

func (d *Dispatcher) IsLeadUnavailable() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.leadUnavailable
}

// MarkLeadUnavailable synchronously stops dispatch before revoking active egress.
func (d *Dispatcher) MarkLeadUnavailable() error {
	d.mu.Lock()
	d.leadUnavailable = true
	halt := d.OnLeadHalt
	for _, flight := range d.inflight {
		flight.cancel()
	}
	d.mu.Unlock()
	if halt == nil {
		return ErrGateUnavailable
	}
	return halt()
}

// ReassignLead is the only recovery path; both Owner decision and ACK are required.
func (d *Dispatcher) ReassignLead(actor, ack string) error {
	if actor != "owner" || ack != "ACK" {
		return ErrLeadUnavailable
	}
	if d.OwnerReassignVerifier == nil {
		return ErrGateUnavailable
	}
	if err := d.OwnerReassignVerifier(actor, ack); err != nil {
		return err
	}
	d.mu.Lock()
	d.leadUnavailable = false
	d.mu.Unlock()
	return nil
}

func (d *Dispatcher) indeterminate(extID string, cause error) error {
	if err := d.Store.MarkExternalIndeterminate(extID, "dispatcher"); err != nil {
		return errors.Join(cause, fmt.Errorf("persist indeterminate: %w", err))
	}
	return cause
}

func (d *Dispatcher) Dispatch(ctx context.Context, req DispatchRequest) (DispatchResult, error) {
	d.mu.Lock()
	if d.leadUnavailable {
		d.mu.Unlock()
		return DispatchResult{}, ErrLeadUnavailable
	}
	seat, exists := d.seats[req.Envelope.ToSeat]
	if !exists || seat.adapter == nil || d.Store == nil {
		d.mu.Unlock()
		return DispatchResult{}, ErrAdapterUnavailable
	}
	if seat.revoked {
		d.mu.Unlock()
		return DispatchResult{}, ErrCredentialRevoked
	}
	if seat.rebinding || seat.checkpointHeld || seat.frozen {
		d.mu.Unlock()
		return DispatchResult{}, ErrCheckpointRequired
	}
	seat.inflightCount++
	d.seats[req.Envelope.ToSeat] = seat
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		b := d.seats[req.Envelope.ToSeat]
		b.inflightCount--
		d.seats[req.Envelope.ToSeat] = b
		d.mu.Unlock()
	}()
	task, err := d.Store.GetTask(req.Envelope.TaskID)
	if err != nil {
		return DispatchResult{}, err
	}
	if task.State != "ACTIVE" {
		return DispatchResult{}, ErrGateUnavailable
	}
	cap, err := seat.adapter.Capabilities(ctx)
	if err != nil {
		return DispatchResult{}, err
	}
	riskExpansion := cap.EffectiveMaxRisk != seat.expected.EffectiveMaxRisk && !(cap.EffectiveMaxRisk == protocol.RiskR0 && seat.expected.EffectiveMaxRisk == protocol.RiskR1)
	identityDrift := riskExpansion || cap.Provider != seat.expected.Provider || cap.DispatchMode != seat.expected.DispatchMode ||
		cap.RequiresNetwork != seat.expected.RequiresNetwork || cap.ProviderAtMostOnceGuaranteed != seat.expected.ProviderAtMostOnceGuaranteed ||
		!slices.Equal(cap.ReachableProviders, seat.expected.ReachableProviders) ||
		(seat.expected.TransportKind != "" && cap.TransportKind != seat.expected.TransportKind) ||
		(seat.expected.AuthBinding != "" && cap.AuthBinding != seat.expected.AuthBinding) ||
		(seat.expected.Destination != "" && cap.Destination != seat.expected.Destination) ||
		(seat.expected.CredFingerprint != "" && cap.CredFingerprint != seat.expected.CredFingerprint) ||
		(seat.expected.CapabilityVersion != "" && cap.CapabilityVersion != seat.expected.CapabilityVersion) ||
		(seat.expected.BillingMode != "" && cap.BillingMode != seat.expected.BillingMode) ||
		(seat.expected.ProviderTrust != "" && cap.ProviderTrust != seat.expected.ProviderTrust) ||
		(seat.expected.RemoteAccountOwnership != "" && cap.RemoteAccountOwnership != seat.expected.RemoteAccountOwnership)
	if identityDrift {
		d.mu.Lock()
		b := d.seats[req.Envelope.ToSeat]
		b.frozen = true
		d.seats[req.Envelope.ToSeat] = b
		d.mu.Unlock()
		if req.EgressGrantID != "" {
			if err := d.Store.RevokeEgressGrantContext(ctx, req.EgressGrantID, "dispatcher", time.Now().Unix()); err != nil {
				return DispatchResult{}, errors.Join(ErrCapabilityDrift, err)
			}
		}
		if _, err := d.Store.AppendEventAndAudit(req.Envelope.TaskID, "capability.drift.halt", "dispatcher", `{"frozen":true}`, "", ""); err != nil {
			return DispatchResult{}, errors.Join(ErrCapabilityDrift, err)
		}
		if cap.RequiresNetwork != seat.expected.RequiresNetwork {
			return DispatchResult{}, errors.Join(ErrCapabilityDrift, ErrNetworkGrantRequired)
		}
		return DispatchResult{}, ErrCapabilityDrift
	}
	if cap.EffectiveMaxRisk != seat.expected.EffectiveMaxRisk {
		if _, err := d.Store.AppendEventAndAudit(req.Envelope.TaskID, "capability.drift.narrowed", "dispatcher", `{"effective_max_risk":"R0"}`, "", ""); err != nil {
			return DispatchResult{}, err
		}
	}
	if cap.TransportKind == TransportOfficialCLI || cap.TransportKind == TransportOAuthSession {
		if d.OfficialCLISandboxGate == nil {
			if req.EgressGrantID == "" || req.Destination == "" {
				return DispatchResult{}, errors.Join(ErrCLISandboxRequired, ErrNetworkGrantRequired)
			}
			return DispatchResult{}, ErrCLISandboxRequired
		}
		if err := d.OfficialCLISandboxGate(ctx, req.Envelope.ToSeat); err != nil {
			return DispatchResult{}, errors.Join(ErrCLISandboxRequired, err)
		}
	}
	// A provider cannot relax the assembly-time network classification via drift.
	cap.RequiresNetwork = cap.RequiresNetwork || seat.expected.RequiresNetwork
	if !isLoopbackFixtureAdapter(seat.adapter) && cap.ProviderTrust != "local_loopback" && (cap.ProviderTrust == relayTrust || seat.expected.ProviderTrust == relayTrust ||
		((cap.TransportKind == TransportCompatHTTP || seat.expected.TransportKind == TransportCompatHTTP) &&
			(classifyProviderTrust(cap.Destination, cap.ProviderTrust) == relayTrust || classifyProviderTrust(seat.expected.Destination, seat.expected.ProviderTrust) == relayTrust))) {
		ctx, err = d.checkRelayPreflight(ctx, req, cap, seat.adapter)
		if err != nil {
			return DispatchResult{}, err
		}
	}
	reserved, err := d.checkPolicy(ctx, req, cap)
	if err != nil {
		return DispatchResult{}, err
	}
	if req.ExternalActionID == "" || req.IdempotencyKey == "" {
		return DispatchResult{}, ErrGateUnavailable
	}
	if local, ok := seat.adapter.(interface {
		preflightLocal(context.Context, protocol.Envelope) (context.Context, error)
	}); ok {
		ctx, err = local.preflightLocal(ctx, req.Envelope)
		if err != nil {
			return DispatchResult{}, err
		}
	}
	if err := d.prepareDispatchAction(ctx, req, cap, reserved); err != nil {
		return DispatchResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return DispatchResult{}, errors.Join(err, d.Store.AbortPreparedActionTx(req.ExternalActionID))
	}
	if err := d.Store.MarkExternalDispatchedStrict(req.ExternalActionID, "dispatcher", req.RequiresNetwork || cap.RequiresNetwork); err != nil {
		return DispatchResult{}, errors.Join(err, d.Store.AbortPreparedActionTx(req.ExternalActionID))
	}
	dispatchCtx, cancel := context.WithCancel(ctx)
	d.mu.Lock()
	if d.leadUnavailable || d.seats[req.Envelope.ToSeat].revoked || d.seats[req.Envelope.ToSeat].frozen {
		cause := ErrCredentialRevoked
		if d.leadUnavailable {
			cause = ErrLeadUnavailable
		}
		d.mu.Unlock()
		cancel()
		return DispatchResult{}, d.indeterminate(req.ExternalActionID, cause)
	}
	d.inflight[req.ExternalActionID] = inflightDispatch{seat: req.Envelope.ToSeat, cancel: cancel}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.inflight, req.ExternalActionID)
		d.mu.Unlock()
		cancel()
	}()
	result, err := seat.adapter.Dispatch(authorizedContext(dispatchCtx), req.Envelope)
	if err != nil {
		if gate, ok := errors.AsType[*OllamaError](err); ok {
			return DispatchResult{}, d.indeterminate(req.ExternalActionID, errors.Join(ErrExternalIndeterminate, gate))
		}
		if errors.Is(err, ErrCredentialRevoked) {
			revokeErr := d.RevokeCredential(ctx, req.Envelope.TaskID, req.Envelope.ToSeat, req.EgressGrantID, "adapter credential changed")
			return DispatchResult{}, errors.Join(d.indeterminate(req.ExternalActionID, errors.Join(ErrCredentialRevoked, ErrExternalIndeterminate)), revokeErr)
		}
		return DispatchResult{}, d.indeterminate(req.ExternalActionID, fmt.Errorf("%w: %v", ErrExternalIndeterminate, err))
	}
	d.mu.Lock()
	stopped := d.leadUnavailable || d.seats[req.Envelope.ToSeat].revoked
	d.mu.Unlock()
	if stopped {
		return DispatchResult{}, d.indeterminate(req.ExternalActionID, ErrLeadUnavailable)
	}
	if result.Receipt.Phase != "receipt" || (cap.BillingMode != BillingSubscriptionQuota && !result.Receipt.CostKnown) {
		return DispatchResult{}, d.indeterminate(req.ExternalActionID, ErrExternalIndeterminate)
	}
	if cap.BillingMode == BillingSubscriptionQuota {
		if err := d.Store.SettleSubscriptionQuotaTx(req.ExternalActionID, `{"billing":"subscription_quota"}`); err != nil {
			return DispatchResult{}, d.indeterminate(req.ExternalActionID, err)
		}
		return result, nil
	}
	if err := d.Store.SettleBudgetTx(req.ExternalActionID, result.Receipt.ActualMicroUSD, true); err != nil {
		return DispatchResult{}, d.indeterminate(req.ExternalActionID, err)
	}
	return result, nil
}
