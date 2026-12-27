package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type runSeatResult struct {
	Window    *adapter.WindowBudget `json:"window_budget,omitempty"`
	ErrorCode string                `json:"error_code,omitempty"`
	Guidance  string                `json:"guidance,omitempty"`
	Role      string                `json:"role"`
	Route     string                `json:"route"`
	Model     string                `json:"model"`
	Phase     string                `json:"phase"`
	Output    string                `json:"output,omitempty"`
	CostKnown bool                  `json:"cost_known"`
	Spent     int64                 `json:"spent_micro_usd"`
}

type runResult struct {
	Warning      string          `json:"warning,omitempty"`
	ID           string          `json:"run_id"`
	Seats        []runSeatResult `json:"seats"`
	Grade        string          `json:"independence_grade"`
	Complete     bool            `json:"complete"`
	Stamped      bool            `json:"stamped"`
	OfficialPass bool            `json:"official_pass"`
	Persisted    bool            `json:"transcript_persisted"`
}

func makeRunAdapter(p runPlan) (adapter.SeatAdapter, error) {
	switch p.Cost {
	case "simulated":
		return adapter.NewSimulatedAdapter(), nil
	case "zero_local":
		return adapter.NewOpenAICompatFromPreset("ollama", p.Model, nil, nil, nil)
	case "metered":
		if p.Runnable && p.Rate != nil && p.Budget > 0 {
			rate := &adapter.OpenAICompatPricing{PromptMicroUSDPer1M: p.Rate.Prompt, CompletionMicroUSDPer1M: p.Rate.Completion}
			return adapter.NewOpenAICompatFromPreset(p.Name, p.Model, rate, os.LookupEnv, nil)
		}
	}
	return nil, errRunDenied
}

type runBatch struct {
	stateDir   string
	store      *adapter.MemoryDispatchStore
	dispatcher *adapter.Dispatcher
	caps       []adapter.CapManifest
	requests   []adapter.DispatchRequest
	bounds     map[string]int64
}

func (b *runBatch) cost(_ context.Context, req adapter.DispatchRequest) (int64, error) {
	if bound := b.bounds[req.ExternalActionID]; bound > 0 {
		return bound, nil
	}
	return 0, adapter.ErrGateUnavailable
}

func (b *runBatch) bind(ctx context.Context, seat adapter.SeatAdapter, task string, card runPreview, i int) error {
	p := card.Plans[i]
	role := p.Role
	cap, err := seat.Capabilities(ctx)
	if err != nil || cap.Provider != p.Provider || cap.RequiresNetwork != (p.Cost == "metered") {
		return errRunDenied
	}
	if err = b.dispatcher.BindSeat(role, seat, cap); err != nil {
		return err
	}
	id := task + "-" + role
	env := protocol.Envelope{SchemaVersion: protocol.SchemaVersion, EnvelopeID: id, TaskID: task, StageID: role,
		FromSeat: "user", ToSeat: role, Kind: "brief", Summary: p.Prefix + card.Clean, DataClass: protocol.DataClassP2, CreatedAt: time.Now().UTC()}
	if i > 0 {
		env.Kind = "critique"
	}
	if err = env.Validate(); err != nil {
		return errRunInvalid
	}
	req := adapter.DispatchRequest{Envelope: env, Risk: protocol.RiskR0, ExternalActionID: id, IdempotencyKey: id,
		RouteKey: p.Route, RequiresNetwork: cap.RequiresNetwork, Destination: cap.Destination}
	if cap.RequiresNetwork {
		if cap.ProviderTrust != provenance.ProviderTrustOfficial || cap.CredFingerprint == "" || cap.CredFingerprint != p.fingerprint || p.Budget <= 0 {
			return errRunDenied
		}
		req.EgressGrantID = "grant-" + id
		err = b.store.AddEgressGrant(adapter.EgressGrant{GrantID: req.EgressGrantID, TaskID: task, Destination: cap.Destination,
			Protocol: "https", MaxDataClass: string(env.DataClass), ExpiresAtUnix: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			return err
		}
		b.bounds[id] = p.Budget
	}
	b.caps = append(b.caps, cap)
	b.requests = append(b.requests, req)
	return nil
}

// Called only after consuming a matching confirmation. Stage every grant and
// envelope before launching the first seat, so a denied sibling prevents egress.
func (s *runSession) prepareBatch(ctx context.Context, cancel context.CancelFunc, id string, card runPreview) (*runBatch, error) {
	store := adapter.NewMemoryDispatchStore()
	d := adapter.NewDispatcher(store)
	b := &runBatch{stateDir: s.state.dir, store: store, dispatcher: d, bounds: make(map[string]int64)}
	var total int64
	for _, p := range card.Plans {
		total += p.Budget
	}
	if err := store.CreateTask(id, "", "", "", total, 0, 0); err != nil {
		return nil, err
	}
	d.OfficialCLISandboxGate = func(context.Context, string) error { return adapter.ErrCLISandboxRequired }
	d.OnLeadHalt = func() error { cancel(); return nil }
	d.UsageBillingGate = func() error {
		if !s.allowMetered || len(b.bounds) == 0 {
			return errRunDenied
		}
		return ctx.Err()
	}
	d.CostBoundVerifier = b.cost
	for i, p := range card.Plans {
		seat, err := s.factory(p)
		if err != nil {
			return nil, errRunDenied
		}
		if err = b.bind(ctx, seat, id, card, i); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func (b *runBatch) dispatch(ctx context.Context, i int, p runPlan) runSeatResult {
	req := b.requests[i]
	seat := runSeatResult{Role: req.Envelope.ToSeat, Route: req.RouteKey, Model: p.Model, Phase: "rejected"}
	out, err := b.guardedRunDispatch(ctx, req, p)
	if err != nil {
		if gate, ok := errors.AsType[*adapter.OllamaError](err); ok {
			seat.Window, seat.ErrorCode, seat.Guidance = &gate.Budget, gate.Budget.Code, gate.Error()
		}
		if errors.Is(err, errB02Duplicate) || errors.Is(err, transcript.ErrCommandConflict) {
			seat.ErrorCode = "already_recorded"
		}
		seat.Phase = b.runFailurePhase(req.ExternalActionID, err)
		return seat
	}
	seat.CostKnown, seat.Spent = out.Receipt.CostKnown, out.Receipt.ActualMicroUSD
	seat.Output, err = maskRunText(out.Receipt.Summary)
	if err != nil {
		seat.Phase = "output_withheld"
		return seat
	}
	seat.Phase = out.Receipt.Phase
	return seat
}

func (b *runBatch) grade(complete bool) string {
	if !complete {
		return "incomplete"
	}
	if len(b.caps) == 1 {
		return "solo_draft"
	}
	a := b.caps[0]
	rec := provenance.AuthorRecordV2{OriginSeat: "author", AuthorProviders: []string{a.Provider},
		AuthorAccounts: []string{a.CredFingerprint}, NestedStatus: provenance.NestedNone,
		ProviderTrust: a.ProviderTrust, TransportKind: a.TransportKind}
	seen := map[string]bool{}
	grade := "cross_vendor_eligible"
	for i, c := range b.caps[1:] {
		vote := provenance.ReviewVoteV2{SeatRole: b.requests[i+1].Envelope.ToSeat, ProviderID: c.Provider, AccountID: c.CredFingerprint,
			NestedStatus: provenance.NestedNone, ProviderTrust: c.ProviderTrust, TransportKind: c.TransportKind}
		if !provenance.EligibleReviewer(rec, vote) {
			if a.Provider == "simulated" && c.Provider == "simulated" {
				return "simulated"
			}
			if !provenance.IdentityObservable(rec) || !provenance.IdentityObservable(vote) {
				return "unverified_route"
			}
			return "self_review_blocked"
		}
		if seen[c.Provider] || seen[c.CredFingerprint] {
			grade = "assisted_review"
		}
		seen[c.Provider], seen[c.CredFingerprint] = true, true
	}
	return grade
}

func (s *runSession) execute(ctx context.Context, card runPreview) (runResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if card.ID == "" {
		return runResult{}, errRunConflict
	}
	// Preserve room for the role suffix within the transcript ID bound.
	id := "run-" + digestHex([]byte(card.ID))[:32]
	result := runResult{ID: id, Seats: make([]runSeatResult, len(card.Plans)), Complete: true}
	b, err := s.prepareBatch(ctx, cancel, result.ID, card)
	if err != nil {
		return runResult{}, err
	}
	if s.checkLocalBatch(ctx, b, &result, card) {
		var wg sync.WaitGroup
		for i, p := range card.Plans {
			wg.Go(func() {
				seat := b.dispatch(ctx, i, p)
				if seat.Window == nil {
					seat.Window = result.Seats[i].Window
				}
				result.Seats[i] = seat
			})
		}
		wg.Wait()
	}
	if allRunSeatsRecorded(result.Seats) {
		return runResult{}, errRunConflict
	}
	for _, seat := range result.Seats {
		if seat.Guidance != "" {
			result.Warning = seat.Guidance
		}
		result.Complete = result.Complete && seat.Phase == "receipt"
	}
	result.Grade = b.grade(result.Complete)
	task, err := b.store.GetTask(result.ID)
	if err != nil || s.auditBatch(task, result, card) != nil {
		return result, errRunState
	}
	if card.Transcript {
		result.Persisted = s.saveTranscript(card.Clean, result)
		if !result.Persisted {
			result.Warning = "Dispatch finished. Transcript was not saved. Do not repeat the request to retry storage."
		}
	}
	return result, nil
}

func (s *runSession) saveTranscript(clean string, result runResult) bool {
	turn, err := s.state.transcripts.BeginTurn(transcript.ModeFull)
	if err != nil {
		return false
	}
	data, _ := json.Marshal(result.Seats)
	saved, err := s.state.transcripts.Append(turn, transcript.AppendInput{SessionID: result.ID,
		RawInput: clean, RawOutput: string(data), DeclaredDataClass: protocol.DataClassP2, Incomplete: !result.Complete})
	return err == nil && saved.Persisted
}

func (s *runSession) auditBatch(task adapter.DispatchTask, result runResult, card runPreview) error {
	rec := observe.TaskRecord{TaskID: result.ID, StageID: "commit", State: "complete", LeadSeat: "author",
		SpentMicroUSD: task.SpentMicroUSD, BudgetCapMicroUSD: task.BudgetMicroUSD, UnknownCostLocked: task.UnknownCostLocked}
	if !result.Complete {
		rec.State = "incomplete"
	}
	summary := make([]map[string]string, len(result.Seats))
	for i, seat := range result.Seats {
		summary[i] = map[string]string{"route": seat.Route, "phase": seat.Phase, "cost_class": card.Plans[i].Cost,
			"prompt_sha256": card.Plans[i].SHA, "output_sha256": digestHex([]byte(seat.Output))}
	}
	payload, err := json.Marshal(summary)
	if err != nil {
		return errors.New("invalid audit summary")
	}
	_, err = s.state.audit.Append(rec, "run.commit", "tongtou", string(payload))
	return err
}
