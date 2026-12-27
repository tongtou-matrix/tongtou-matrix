package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

// CLI run/review and Web commit share this boundary. The confirmed batch
// and role identify the effect. Only the assembly timestamp is transient.
func (b *runBatch) guardedRunDispatch(ctx context.Context, req adapter.DispatchRequest, plan runPlan) (adapter.DispatchResult, error) {
	canonical := req
	canonical.Envelope.CreatedAt = time.Time{}
	payload := struct {
		Request                             adapter.DispatchRequest
		Model, Provider, AccountFingerprint string
		Rate                                *routeRate
		Budget                              int64
	}{canonical, plan.Model, plan.Provider, plan.fingerprint, plan.Rate, plan.Budget}
	effect := b02Effect{
		Dir: b.stateDir, Session: req.Envelope.TaskID, Entry: "run",
		ID: req.ExternalActionID, Target: req.RouteKey, Payload: payload,
	}
	var result adapter.DispatchResult
	err := b02Dispatch(effect, func() (b02Result, error) {
		out, err := b.dispatcher.Dispatch(ctx, req)
		if err != nil {
			return b02Result{}, err
		}
		r := out.Receipt
		if r.Phase != "receipt" || !r.CostKnown || !b02Answer(r.Summary) ||
			(out.ExternalID != "" && out.ExternalID != req.ExternalActionID) ||
			(r.ExternalID != "" && r.ExternalID != req.ExternalActionID) {
			return b02Result{}, adapter.ErrExternalIndeterminate
		}
		raw, err := json.Marshal(r)
		if err != nil {
			return b02Result{}, err
		}
		result = out
		return b02Result{Verified: true, Evidence: string(raw)}, nil
	})
	return result, err
}

func (b *runBatch) runFailurePhase(id string, err error) string {
	// The in-memory dispatcher can settle before the durable seal fails.
	// Do not let that transient receipt mark the batch complete.
	if errors.Is(err, errB02Duplicate) || errors.Is(err, transcript.ErrResultUnknown) {
		return "indeterminate"
	}
	if action, e := b.store.GetExternalAction(id); e == nil && action.Phase != "receipt" {
		return action.Phase
	}
	return "rejected"
}

// Never overwrite the audit projection for an earlier confirmed batch.
func allRunSeatsRecorded(seats []runSeatResult) bool {
	for _, seat := range seats {
		if seat.ErrorCode != "already_recorded" {
			return false
		}
	}
	return true
}
