package adapter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type inflightDispatch struct {
	seat   string
	cancel context.CancelFunc
}

type relayEnableBinding struct {
	taskID string
	digest string
}

func isLoopbackFixtureAdapter(a SeatAdapter) bool {
	compat, ok := a.(*OpenAICompatAdapter)
	return ok && compat.cfg.allowLoopbackFixture
}

// prepareDispatchAction atomically commits quota, override consumption and action
// reservation through DispatchStore before the external side effect can start.
func (d *Dispatcher) prepareDispatchAction(ctx context.Context, req DispatchRequest, cap CapManifest, reserved int64) error {
	var grant []DispatchGrant
	if req.EgressGrantID != "" {
		grant = []DispatchGrant{{ID: req.EgressGrantID, Destination: req.Destination, DataClass: string(req.Envelope.DataClass)}}
	}
	if cap.BillingMode != BillingSubscriptionQuota {
		if cap.ProviderTrust == relayTrust {
			err := d.Store.PrepareExternalActionWithRelayCredTx(req.ExternalActionID, req.Envelope.TaskID,
				req.Envelope.ToSeat, req.Envelope.Kind, req.IdempotencyKey, reserved,
				cap.CredFingerprint, req.RelayDeclaredSharedCred, grant...)
			if errors.Is(err, ErrRelaySharedCredential) {
				return errors.Join(ErrRelaySharedCredentialDenied, err)
			}
			return err
		}
		return d.Store.PrepareExternalActionStrictTx(req.ExternalActionID, req.Envelope.TaskID,
			req.Envelope.ToSeat, req.Envelope.Kind, req.IdempotencyKey, reserved, grant...)
	}
	policy := d.QuotaPolicy
	if policy.Window <= 0 || policy.MaxCalls <= 0 || policy.MaxEstimatedTokens <= 0 {
		policy = DefaultQuotaPolicy()
	}
	routeKey := req.RouteKey
	if routeKey == "" {
		routeKey = cap.Provider + ":" + cap.TransportKind
	}
	var override QuotaOverride
	if req.QuotaOverrideApprovalID != "" {
		if d.OwnerACKVerifier == nil {
			return ErrGateUnavailable
		}
		digest, err := CanonicalQuotaOverrideDigest(req.Envelope.TaskID, req.Envelope.ToSeat, routeKey, req.EstimatedTokens, int64(policy.Window.Seconds()), policy.MaxCalls, policy.MaxEstimatedTokens)
		if err != nil {
			return err
		}
		if err := d.OwnerACKVerifier(ctx, req.QuotaOverrideApprovalID, "route.quota_override", digest); err != nil {
			return err
		}
		override = QuotaOverride{approvalID: req.QuotaOverrideApprovalID, validated: true}
	}
	_, err := d.Store.PrepareExternalActionWithQuotaTx(req.ExternalActionID, req.Envelope.TaskID,
		req.Envelope.ToSeat, req.Envelope.Kind, req.IdempotencyKey, reserved, routeKey,
		req.EstimatedTokens, int64(policy.Window.Seconds()), policy.MaxCalls, policy.MaxEstimatedTokens,
		time.Now().Unix(), override, grant...)
	if errors.Is(err, ErrQuotaWindowExceeded) {
		return errors.Join(ErrQuotaLimitReached, err)
	}
	return err
}

func (d *Dispatcher) checkPolicy(ctx context.Context, req DispatchRequest, cap CapManifest) (int64, error) {
	if err := req.Envelope.Validate(); err != nil {
		return 0, err
	}
	if req.RequireIndependentReview {
		if req.Reviewer.Seat != req.Envelope.ToSeat || req.Reviewer.Provider != cap.Provider {
			return 0, ErrGateUnavailable
		}
		v := provenance.EvaluateReviewer(req.Provenance, req.Reviewer)
		if !v.Allowed || !v.CanStampIndependent {
			return 0, fmt.Errorf("independent review denied: %s", v.Reason)
		}
	}
	if req.Risk == protocol.RiskR2 {
		return 0, ErrHumanApprovalPending
	}
	if req.Risk != protocol.RiskR0 && req.Risk != protocol.RiskR1 {
		return 0, fmt.Errorf("unsupported risk %q", req.Risk)
	}
	if req.Risk == protocol.RiskR1 {
		if cap.EffectiveMaxRisk == protocol.RiskR0 || d.R1WriteGate == nil {
			return 0, ErrGateUnavailable
		}
		if err := d.R1WriteGate(); err != nil {
			return 0, err
		}
	}
	if !req.RequiresNetwork && !cap.RequiresNetwork {
		return 0, nil
	}
	if d.OnLeadHalt == nil {
		return 0, ErrGateUnavailable
	}
	if d.Store == nil || req.EgressGrantID == "" || req.Destination == "" {
		return 0, ErrNetworkGrantRequired
	}
	g, err := d.Store.GetActiveEgressGrant(req.EgressGrantID, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	classRank := map[string]int{"P0": 0, "P1": 1, "P2": 2}
	grantRank, grantOK := classRank[g.MaxDataClass]
	requestRank, requestOK := classRank[string(req.Envelope.DataClass)]
	if g.TaskID != req.Envelope.TaskID || g.Destination != req.Destination || g.MaxDataClass == string(protocol.DataClassP3) ||
		!strings.HasPrefix(g.Destination, g.Protocol+"://") || !grantOK || !requestOK || requestRank > grantRank ||
		(cap.Destination != "" && !sameRouteOrigin(cap.Destination, g.Destination)) {
		return 0, ErrNetworkGrantRequired
	}
	if cap.BillingMode == BillingSubscriptionQuota {
		return 0, nil
	}
	if d.UsageBillingGate == nil || d.CostBoundVerifier == nil {
		return 0, ErrGateUnavailable
	}
	if err := d.UsageBillingGate(); err != nil {
		return 0, err
	}
	bound, err := d.CostBoundVerifier(ctx, req)
	if err != nil || bound <= 0 {
		if err != nil {
			return 0, err
		}
		return 0, ErrGateUnavailable
	}
	return bound, nil
}
