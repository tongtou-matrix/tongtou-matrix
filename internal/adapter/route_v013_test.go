package adapter

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func v013Dispatcher(t *testing.T) (*Dispatcher, *MemoryDispatchStore) {
	t.Helper()
	st := NewMemoryDispatchStore()
	if err := st.CreateTask("task", "route test", "agy", "stage", 1000, 10, 600); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(st)
	a := NewSimulatedAdapter()
	cap, err := a.Capabilities(context.Background())
	if err != nil || d.BindSeat("agy", a, cap) != nil {
		t.Fatal(err)
	}
	return d, st
}

func v013Grant(t *testing.T, st *MemoryDispatchStore) EgressGrant {
	t.Helper()
	g := EgressGrant{GrantID: "grant", TaskID: "task", Destination: "https://example.com:443", Protocol: "https", MaxDataClass: "P0", ExpiresAtUnix: time.Now().Add(time.Minute).Unix()}
	if err := st.AddEgressGrant(g); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestRouteValidateRejectsIllegalCombinations(t *testing.T) {
	if sameRouteOrigin("https://evil.example/v1/chat/completions", "https://trusted.example:443") {
		t.Fatal("grant destination detached from adapter endpoint")
	}
	if !sameRouteOrigin("https://trusted.example/v1/chat/completions", "https://trusted.example:443") {
		t.Fatal("same HTTPS origin rejected")
	}
	bad := []Route{
		{SeatID: "agy", ProviderFamily: "google", TransportKind: TransportOfficialCLI, AuthBinding: AuthAPIKey, BillingMode: BillingSubscriptionQuota, Destination: "https://example.com", CapabilityVersion: "v1"},
		{SeatID: "agy", ProviderFamily: "google", TransportKind: TransportCompatHTTP, AuthBinding: AuthOfficialCLISession, BillingMode: BillingAPIMicroUSD, Destination: "https://example.com", CapabilityVersion: "v1"},
	}
	for _, r := range bad {
		if err := r.Validate(); err == nil {
			t.Fatalf("accepted illegal route: %+v", r)
		}
	}
}

func TestProviderRegistryFreezeBlocksDynamicRegister(t *testing.T) {
	p := NewProviderRegistry()
	r := Route{SeatID: "agy", ProviderFamily: "simulated", TransportKind: TransportSimulated, AuthBinding: AuthNone, BillingMode: BillingZeroLocal, CapabilityVersion: "v1"}
	if err := p.Register(r); err != nil {
		t.Fatal(err)
	}
	p.Freeze()
	r.SeatID = "grok"
	if err := p.Register(r); err == nil {
		t.Fatal("post-freeze register accepted")
	}
}

func TestSwitchCheckpointBarrierBlocksConcurrentDispatchUntilRebindOrRelease(t *testing.T) {
	d, _ := v013Dispatcher(t)
	token, err := d.AcquireSwitchCheckpoint("agy")
	if err != nil {
		t.Fatal(err)
	}
	const n = 16
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := d.Dispatch(context.Background(), DispatchRequest{Envelope: testEnvelope("blocked"), Risk: protocol.RiskR0})
			errs <- e
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if !errors.Is(e, ErrCheckpointRequired) {
			t.Fatalf("checkpoint bypass: %v", e)
		}
	}
	if !d.IsSwitchCheckpointActive(token) {
		t.Fatal("barrier lost")
	}
	if err := d.ReleaseSwitchCheckpoint(token); err != nil {
		t.Fatal(err)
	}
	if d.IsSwitchCheckpointActive(token) {
		t.Fatal("released token remained live")
	}
}

func TestRebindRequiresCheckpointAndVerifiedOwnerACK(t *testing.T) {
	d, _ := v013Dispatcher(t)
	a := NewSimulatedAdapter()
	cap, _ := a.Capabilities(context.Background())
	if err := d.RebindSeatWithCheckpoint(context.Background(), CheckpointToken{}, "task", "agy", a, cap, "ack"); !errors.Is(err, ErrCheckpointRequired) {
		t.Fatalf("missing checkpoint: %v", err)
	}
	token, err := d.AcquireSwitchCheckpoint("agy")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.RebindSeatWithCheckpoint(context.Background(), token, "task", "agy", a, cap, "ack"); !errors.Is(err, ErrCheckpointRequired) {
		t.Fatalf("missing ACK verifier: %v", err)
	}
	d.OwnerACKVerifier = func(context.Context, string, string, string) error { return errors.New("bad signature") }
	if err := d.RebindSeatWithCheckpoint(context.Background(), token, "task", "agy", a, cap, "ack"); err == nil {
		t.Fatal("bad ACK accepted")
	}
	if d.IsSwitchCheckpointActive(token) {
		t.Fatal("failed ACK left checkpoint held")
	}
	d.OwnerACKVerifier = func(_ context.Context, id, kind, digest string) error {
		if id != "good" || kind != "route.rebind" || len(digest) != 64 {
			return errors.New("wrong ACK target")
		}
		return nil
	}
	if err := d.RebindSeat(context.Background(), "task", "agy", a, cap, "good"); err != nil {
		t.Fatalf("valid recovery: %v", err)
	}
}

func TestConcurrentDispatchAndRebindNoCrossCheckpointDispatch(t *testing.T) {
	d, _ := v013Dispatcher(t)
	a := &blockingSeatAdapter{entered: make(chan struct{}), canceled: make(chan struct{})}
	cap, _ := a.Capabilities(context.Background())
	if err := d.BindSeat("grok", a, cap); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := testEnvelope("concurrent-rebind")
	env.ToSeat = "grok"
	done := make(chan error, 1)
	go func() {
		_, err := d.Dispatch(ctx, DispatchRequest{Envelope: env, Risk: protocol.RiskR0, ExternalActionID: "concurrent-rebind", IdempotencyKey: "concurrent-rebind"})
		done <- err
	}()
	select {
	case <-a.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("dispatch never started")
	}
	if _, err := d.AcquireSwitchCheckpoint("grok"); !errors.Is(err, ErrCheckpointRequired) {
		t.Fatalf("inflight checkpoint granted: %v", err)
	}
	d.OwnerACKVerifier = func(context.Context, string, string, string) error { return nil }
	next := NewSimulatedAdapter()
	nextCap, _ := next.Capabilities(context.Background())
	if err := d.RebindSeat(context.Background(), "task", "grok", next, nextCap, "ack"); !errors.Is(err, ErrCheckpointRequired) {
		t.Fatalf("inflight rebind granted: %v", err)
	}
	cancel()
	<-done
	token, err := d.AcquireSwitchCheckpoint("grok")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.RebindSeatWithCheckpoint(context.Background(), token, "task", "grok", next, nextCap, "ack"); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentRevokeDuringRebindKeepsSeatFrozen(t *testing.T) {
	d, st := v013Dispatcher(t)
	entered, release := make(chan struct{}), make(chan struct{})
	d.OwnerACKVerifier = func(context.Context, string, string, string) error { close(entered); <-release; return nil }
	a := NewSimulatedAdapter()
	cap, _ := a.Capabilities(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.RebindSeat(context.Background(), "task", "agy", a, cap, "approval") }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("rebind did not reach verifier")
	}
	if err := d.RevokeCredential(context.Background(), "task", "agy", "", "rotated"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, ErrCredentialRevoked) {
		t.Fatalf("revocation lost: %v", err)
	}
	if _, err := d.Dispatch(context.Background(), DispatchRequest{Envelope: testEnvelope("revoked"), Risk: protocol.RiskR0}); !errors.Is(err, ErrCredentialRevoked) {
		t.Fatalf("route unfrozen: %v", err)
	}
	events, err := st.ListEvents("task", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind == "route.rebind" {
			t.Fatal("misleading rebind audit")
		}
	}
}

func TestCanonicalACKRejectsCrossTargetSeatOrParamTamper(t *testing.T) {
	old := CapManifest{Provider: "a", ReachableProviders: []string{"z", "a"}}
	next := CapManifest{Provider: "b"}
	a, _ := CanonicalRebindDigest("task", "agy", old, next)
	b, _ := CanonicalRebindDigest("task", "grok", old, next)
	if a == b {
		t.Fatal("seat tamper preserved digest")
	}
	if got := DefaultQuotaPolicy(); got.MaxEstimatedTokens != 250000 || got.MaxCalls != 30 || got.Window != 60*time.Minute {
		t.Fatalf("unexpected DefaultQuotaPolicy: %+v", got)
	}
	c, _ := CanonicalQuotaOverrideDigest("task", "agy", "route", 100, 3600, 30, 250000)
	d, _ := CanonicalQuotaOverrideDigest("task", "agy", "route", 101, 3600, 30, 250000)
	if c == d {
		t.Fatal("quota tamper preserved digest")
	}
}

func TestOfficialCLISandboxGateFailsClosedWhenUnwired(t *testing.T) {
	d, st := v013Dispatcher(t)
	a := NewAgyAdapter("/usr/bin/false", "schema.json", nil)
	cap, err := a.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.BindSeat("grok", a, cap); err != nil {
		t.Fatal(err)
	}
	_ = st
	env := testEnvelope("cli-blocked")
	env.ToSeat = "grok"
	if _, err := d.Dispatch(context.Background(), DispatchRequest{Envelope: env, Risk: protocol.RiskR0}); !errors.Is(err, ErrCLISandboxRequired) {
		t.Fatalf("CLI sandbox bypass: %v", err)
	}
}

func TestOpenAICompatEnvKeyRotationTOCTOUHaltsBeforeSend(t *testing.T) {
	secret := "initial"
	calls := 0
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		calls++
		return nil, errors.New("unexpected send")
	}}
	a, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "remote", BaseURL: "https://example.com", Model: "m", APIKeyEnv: "TONGTOU_KEY", RequiresAPIKey: true, MaxRisk: protocol.RiskR0, EnvLookup: func(string) (string, bool) { return secret, true }, Client: &http.Client{Transport: transport}})
	if err != nil {
		t.Fatal(err)
	}
	secret = "rotated"
	if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("rotation")); !errors.Is(err, ErrCredentialRevoked) || calls != 0 {
		t.Fatalf("rotation escaped: %v, calls=%d", err, calls)
	}
}

type changingCapAdapter struct {
	SeatAdapter
	cap CapManifest
}

func (a *changingCapAdapter) Capabilities(context.Context) (CapManifest, error) { return a.cap, nil }

type revokedSendAdapter struct{ SeatAdapter }

func (revokedSendAdapter) Dispatch(context.Context, protocol.Envelope) (DispatchResult, error) {
	return DispatchResult{}, ErrCredentialRevoked
}

func TestCredentialRevocationFreezesRouteUntilRebind(t *testing.T) {
	d, st := v013Dispatcher(t)
	base := NewSimulatedAdapter()
	cap, _ := base.Capabilities(context.Background())
	if err := d.BindSeat("grok", revokedSendAdapter{base}, cap); err != nil {
		t.Fatal(err)
	}
	env := testEnvelope("rotated-credential")
	env.ToSeat = "grok"
	_, err := d.Dispatch(context.Background(), DispatchRequest{Envelope: env, Risk: protocol.RiskR0, ExternalActionID: "rotated-credential", IdempotencyKey: "rotated-credential"})
	if !errors.Is(err, ErrCredentialRevoked) || !errors.Is(err, ErrExternalIndeterminate) {
		t.Fatalf("revocation not surfaced: %v", err)
	}
	if _, err := d.Dispatch(context.Background(), DispatchRequest{Envelope: env, Risk: protocol.RiskR0}); !errors.Is(err, ErrCredentialRevoked) {
		t.Fatalf("revoked seat dispatched again: %v", err)
	}
	if _, err := st.VerifyAuditChain(); err != nil {
		t.Fatal(err)
	}
}

func TestR0DriftHaltsAndFreezesRoute(t *testing.T) {
	d, st := v013Dispatcher(t)
	base := NewSimulatedAdapter()
	cap, _ := base.Capabilities(context.Background())
	a := &changingCapAdapter{SeatAdapter: base, cap: cap}
	if err := d.BindSeat("grok", a, cap); err != nil {
		t.Fatal(err)
	}
	a.cap.Provider = "changed"
	env := testEnvelope("drift")
	env.ToSeat = "grok"
	if _, err := d.Dispatch(context.Background(), DispatchRequest{Envelope: env, Risk: protocol.RiskR0}); !errors.Is(err, ErrCapabilityDrift) {
		t.Fatalf("R0 drift admitted: %v", err)
	}
	a.cap = cap
	if _, err := d.Dispatch(context.Background(), DispatchRequest{Envelope: env, Risk: protocol.RiskR0}); !errors.Is(err, ErrCheckpointRequired) {
		t.Fatalf("drift not frozen: %v", err)
	}
	events, err := st.ListEvents("task", 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Kind == "capability.drift.halt" {
			found = true
		}
	}
	if !found {
		t.Fatal("drift halt audit missing")
	}
}

func TestR0DriftHaltsAndRevokesGrant(t *testing.T) {
	d, st := v013Dispatcher(t)
	g := v013Grant(t, st)
	d = NewDispatcher(st)
	base := NewSimulatedAdapter()
	cap, _ := base.Capabilities(context.Background())
	a := &changingCapAdapter{SeatAdapter: base, cap: cap}
	if err := d.BindSeat("agy", a, cap); err != nil {
		t.Fatal(err)
	}
	a.cap.Provider = "changed"
	_, driftErr := d.Dispatch(context.Background(), DispatchRequest{Envelope: testEnvelope("grant-drift"), Risk: protocol.RiskR0, EgressGrantID: g.GrantID})
	if !errors.Is(driftErr, ErrCapabilityDrift) {
		t.Fatalf("drift admitted: %v", driftErr)
	}
	if _, err := st.GetActiveEgressGrant(g.GrantID, time.Now().Unix()); err == nil {
		t.Fatal("drift left egress grant active")
	}
}

func TestPureRiskContractionAllowed(t *testing.T) {
	d, _ := v013Dispatcher(t)
	base := NewSimulatedAdapter()
	cap, _ := base.Capabilities(context.Background())
	expected := cap
	expected.EffectiveMaxRisk = protocol.RiskR1
	a := &changingCapAdapter{SeatAdapter: base, cap: cap}
	if err := d.BindSeat("grok", a, expected); err != nil {
		t.Fatal(err)
	}
	env := testEnvelope("risk-contract")
	env.ToSeat = "grok"
	if _, err := d.Dispatch(context.Background(), DispatchRequest{Envelope: env, Risk: protocol.RiskR0, ExternalActionID: "risk-contract", IdempotencyKey: "risk-contract"}); err != nil {
		t.Fatalf("R0 contraction denied: %v", err)
	}
}

type quotaTestAdapter struct {
	cap   CapManifest
	calls int
}

func (a *quotaTestAdapter) Capabilities(context.Context) (CapManifest, error) { return a.cap, nil }
func (a *quotaTestAdapter) Dispatch(_ context.Context, e protocol.Envelope) (DispatchResult, error) {
	a.calls++
	r := Receipt{ExternalID: e.EnvelopeID, Phase: "receipt", CostKnown: false}
	return DispatchResult{ExternalID: e.EnvelopeID, Phase: "receipt", Receipt: r}, nil
}
func (*quotaTestAdapter) PollReceipt(context.Context, string) (Receipt, error) {
	return Receipt{}, ErrExternalIndeterminate
}
func (*quotaTestAdapter) Interrupt(context.Context, bool) error { return nil }

func TestQuotaUnknownRollingWindowPausesOnlyRoute(t *testing.T) {
	d, st := v013Dispatcher(t)
	g := v013Grant(t, st)
	d = NewDispatcher(st)
	cap := CapManifest{Provider: "quota", DispatchMode: "mcp_supervisor_direct", TransportKind: TransportSupervisorDirect, AuthBinding: AuthSupervisor, Destination: "https://example.com", BillingMode: BillingSubscriptionQuota, CapabilityVersion: "v1", EffectiveMaxRisk: protocol.RiskR0, RequiresNetwork: true, ReachableProviders: []string{"quota"}}
	a := &quotaTestAdapter{cap: cap}
	other := &quotaTestAdapter{cap: cap}
	d.OnLeadHalt = func() error { return nil }
	d.QuotaPolicy = QuotaPolicy{Window: time.Hour, MaxCalls: 1, MaxEstimatedTokens: 250000}
	if err := d.BindSeat("agy", a, cap); err != nil {
		t.Fatal(err)
	}
	if err := d.BindSeat("grok", other, cap); err != nil {
		t.Fatal(err)
	}
	req := func(id, seat string) DispatchRequest {
		e := testEnvelope(id)
		e.ToSeat = seat
		return DispatchRequest{Envelope: e, Risk: protocol.RiskR0, RequiresNetwork: true, EgressGrantID: g.GrantID, Destination: g.Destination, ExternalActionID: id, IdempotencyKey: id, EstimatedTokens: 100}
	}
	if _, err := d.Dispatch(context.Background(), req("quota-001", "agy")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Dispatch(context.Background(), req("quota-002", "agy")); !errors.Is(err, ErrQuotaLimitReached) || !errors.Is(err, ErrQuotaWindowExceeded) {
		t.Fatalf("quota limit not dual-classified: %v", err)
	}
	if _, err := d.Dispatch(context.Background(), req("quota-003", "grok")); err != nil {
		t.Fatalf("other seat killed: %v", err)
	}
	if a.calls != 1 || other.calls != 1 {
		t.Fatalf("unexpected sends: %d %d", a.calls, other.calls)
	}
	task, err := st.GetTask("task")
	if err != nil || task.UnknownCostLocked {
		t.Fatalf("quota pause locked dollar task: %+v %v", task, err)
	}
}
