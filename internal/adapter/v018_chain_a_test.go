package adapter

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestV018_AUDA01_EndpointClassificationAndPort15721(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:15721/v1", "https://localhost:15721/v1", "https://[::1]:15721/v1", "https://api.openai.com:15721/v1", "://bad", "file:///tmp/x", "https://user:pass@" + "api.openai.com/v1"} {
		if got := classifyProviderTrust(raw, ""); got != "invalid_forbidden" {
			t.Errorf("%q classified %q", raw, got)
		}
		if _, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "openai", BaseURL: raw, Model: "x", MaxRisk: protocol.RiskR0}); err == nil {
			t.Errorf("forbidden endpoint admitted: %q", raw)
		}
	}
	if got := classifyProviderTrust("http://127.0.0.1:1234/v1", ""); got != relayTrust {
		t.Fatalf("ordinary loopback trusted: %q", got)
	}
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	st := NewMemoryDispatchStore()
	if err := st.CreateTask("task", "a01", "agy", "Prep", 1000, 10, 60); err != nil {
		t.Fatal(err)
	}
	a, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "fixture", BaseURL: srv.URL + "/v1", Model: "x", MaxRisk: protocol.RiskR0})
	if err != nil {
		t.Fatal(err)
	}
	cap, _ := a.Capabilities(context.Background())
	d := NewDispatcher(st)
	if err := d.BindSeat("agy", a, cap); err != nil {
		t.Fatal(err)
	}
	req := DispatchRequest{Envelope: testEnvelope("a01"), Risk: protocol.RiskR0, ExternalActionID: "a01", IdempotencyKey: "a01"}
	if _, err := d.Dispatch(context.Background(), req); err == nil || hits.Load() != 0 {
		t.Fatalf("unverified loopback sent HTTP: %v hits=%d", err, hits.Load())
	}
}

func TestV018_AUDA05_ValidateRelayPublicIP_ZeroNet(t *testing.T) {
	for _, raw := range []string{"0.0.0.1", "0.255.255.255", "::ffff:0.0.0.1", "::ffff:0.255.255.255"} {
		if err := ValidateRelayPublicIP(net.ParseIP(raw)); !errors.Is(err, ErrRelaySSRFBlocked) {
			t.Fatalf("%s accepted: %v", raw, err)
		}
	}
	if err := ValidateRelayPublicIP(net.ParseIP("8.8.8.8")); err != nil {
		t.Fatal(err)
	}
}

func TestV018_AUDA03_RelayACKTupleBinding(t *testing.T) {
	d, a, req, _ := relayFixture(t)
	d.OwnerACKVerifier = func(context.Context, string, string, string) error { return nil }
	token, err := d.AcquireSwitchCheckpoint("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.EnableUnverifiedRelayWithCheckpoint(context.Background(), token, "task", "relay", "v018-ack"); err != nil {
		t.Fatal(err)
	}
	cap, _ := a.Capabilities(context.Background())
	req.Provenance.NestedStatus = provenance.NestedUnknown
	if _, err := d.checkRelayPreflight(context.Background(), req, cap, a); !errors.Is(err, ErrRelayPricingRequired) {
		t.Fatalf("bound tuple rejected before pricing: %v", err)
	}
	other := req
	other.Envelope.TaskID = "other"
	if _, err := d.checkRelayPreflight(context.Background(), other, cap, a); !errors.Is(err, ErrRelayDisabled) {
		t.Fatalf("cross-task ACK accepted: %v", err)
	}
	cap.CapabilityVersion = "changed"
	if _, err := d.checkRelayPreflight(context.Background(), req, cap, a); !errors.Is(err, ErrRelayDisabled) {
		t.Fatalf("capability drift reused ACK: %v", err)
	}
	if err := d.RevokeCredential(context.Background(), "task", "relay", "", "rotation"); err != nil {
		t.Fatal(err)
	}
	cap, _ = a.Capabilities(context.Background())
	if _, err := d.checkRelayPreflight(context.Background(), req, cap, a); !errors.Is(err, ErrRelayDisabled) {
		t.Fatalf("revoked ACK accepted: %v", err)
	}
}

func TestV018_AUDA07_NestedStatusPrecedence(t *testing.T) {
	d, a, req, _ := relayFixture(t)
	d.OwnerACKVerifier = func(context.Context, string, string, string) error { return nil }
	token, err := d.AcquireSwitchCheckpoint("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.EnableUnverifiedRelayWithCheckpoint(context.Background(), token, "task", "relay", "v018-status"); err != nil {
		t.Fatal(err)
	}
	cap, _ := a.Capabilities(context.Background())
	req.Provenance.NestedStatus = ""
	if req.RequireIndependentReview || req.Provenance.NestedStatus != "" {
		t.Fatal("fixture no longer checks empty status")
	}
	if _, err := d.checkRelayPreflight(context.Background(), req, cap, a); !errors.Is(err, ErrRelayRiskDenied) {
		t.Fatalf("empty nested status admitted: %v", err)
	}
}

func TestV018_AUDA10_RelayDLPAndPayloadCap(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "p0"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := NewRelayArtifactRegistry([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	for id, body := range map[string]string{"a": "sk", "b": "-secret", "c": strings.Repeat("x", 700000), "d": strings.Repeat("y", 700000)} {
		if err := os.WriteFile(filepath.Join(root, "p0", id), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := r.RegisterP0P1File(id, root, "p0/"+id); err != nil {
			t.Fatal(err)
		}
	}
	for _, ids := range [][]string{{"a", "b"}, {"c", "d"}} {
		if _, err := r.BoundPayload(ids, protocol.DataClassP0); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
			t.Fatalf("payload %v admitted: %v", ids, err)
		}
	}
	sensitive := filepath.Join(t.TempDir(), ".ssh")
	if err := os.Mkdir(sensitive, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRelayArtifactRegistry([]string{sensitive}); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
		t.Fatalf("physical sensitive root admitted: %v", err)
	}
}

func TestV018_AUDA08_CostGateBeforeCredBind(t *testing.T) {
	d, a, req, _ := relayFixture(t)
	d.OwnerACKVerifier = func(context.Context, string, string, string) error { return nil }
	token, err := d.AcquireSwitchCheckpoint("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.EnableUnverifiedRelayWithCheckpoint(context.Background(), token, "task", "relay", "v018-cost"); err != nil {
		t.Fatal(err)
	}
	req.Provenance.NestedStatus = provenance.NestedUnknown
	cap, _ := a.Capabilities(context.Background())
	if _, err := d.checkRelayPreflight(context.Background(), req, cap, a); !errors.Is(err, ErrRelayPricingRequired) {
		t.Fatalf("cost gate: %v", err)
	}
	n, err := d.Store.(*MemoryDispatchStore).CountRelayCredBindings("task")
	if err != nil || n != 0 {
		t.Fatalf("cost failure bound credential: count=%d err=%v", n, err)
	}
	d.relayPricingVerifier = func(SeatAdapter, int) error { return nil }
	d.OnLeadHalt = func() error { return nil }
	if _, err := d.Dispatch(context.Background(), req); !errors.Is(err, ErrNetworkGrantRequired) {
		t.Fatalf("missing egress grant: %v", err)
	}
	n, err = d.Store.(*MemoryDispatchStore).CountRelayCredBindings("task")
	if err != nil || n != 0 {
		t.Fatalf("egress failure bound credential: count=%d err=%v", n, err)
	}
}

func TestV018_AUDA06_DispatcherReviewerBinding(t *testing.T) {
	d, _ := v013Dispatcher(t)
	req := DispatchRequest{Envelope: testEnvelope("v018-review"), Risk: protocol.RiskR0, ExternalActionID: "v018-review", IdempotencyKey: "v018-review", RequireIndependentReview: true,
		Provenance: provenance.Record{ArtifactID: "a", OriginSeat: "grok", AuthorProviders: []string{"xai"}, AuthorAccounts: []string{"author"}, NestedStatus: provenance.NestedNone},
		Reviewer:   provenance.Reviewer{Seat: "other", Provider: "other", Account: "reviewer"}}
	if _, err := d.Dispatch(context.Background(), req); err == nil {
		t.Fatal("reviewer seat/provider mismatch reached dispatch")
	}
	if _, err := d.Store.(*MemoryDispatchStore).GetExternalAction(req.ExternalActionID); err == nil {
		t.Fatal("mismatched review prepared external action")
	}
}

func TestV018_AUDA09_OpenAICompatHardening(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(strings.Repeat("x", 1<<20+1)))
	}))
	defer srv.Close()
	a := testHTTPAdapter(t, srv.URL+"/v1", srv.Client(), nil)
	if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("v018-overlarge")); err == nil || hits.Load() != 1 {
		t.Fatalf("overlarge response accepted or retried: err=%v hits=%d", err, hits.Load())
	}
	if _, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "deepseek", BaseURL: "https://api.openai.com/v1", Model: "x", MaxRisk: protocol.RiskR0, RequiresAPIKey: true, APIKeyEnv: "TONGTOU_KEY"}); err == nil {
		t.Fatal("official host/provider mismatch accepted")
	}
	a.markBreaker(&http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"120"}}})
	if remaining := time.Until(a.backoff); remaining > time.Minute || remaining < 59*time.Second {
		t.Fatalf("Retry-After not clamped: %v", remaining)
	}
}

func TestV018_AUDA11_RevokeCredentialSeatScoped(t *testing.T) {
	d, st := v013Dispatcher(t)
	a := &blockingSeatAdapter{entered: make(chan struct{}), canceled: make(chan struct{})}
	b := &blockingSeatAdapter{entered: make(chan struct{}), canceled: make(chan struct{})}
	cap, _ := a.Capabilities(context.Background())
	if err := d.BindSeat("seat-a", a, cap); err != nil {
		t.Fatal(err)
	}
	if err := d.BindSeat("seat-b", b, cap); err != nil {
		t.Fatal(err)
	}
	makeReq := func(id, seat string) DispatchRequest {
		env := testEnvelope(id)
		env.ToSeat = seat
		return DispatchRequest{Envelope: env, Risk: protocol.RiskR0, ExternalActionID: id, IdempotencyKey: id}
	}
	aDone, bDone := make(chan error, 1), make(chan error, 1)
	bCtx, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	go func() { _, err := d.Dispatch(context.Background(), makeReq("v018-seat-a", "seat-a")); aDone <- err }()
	go func() { _, err := d.Dispatch(bCtx, makeReq("v018-seat-b", "seat-b")); bDone <- err }()
	select {
	case <-a.entered:
	case err := <-aDone:
		t.Fatalf("seat A failed before dispatch: %v", err)
	}
	select {
	case <-b.entered:
	case err := <-bDone:
		t.Fatalf("seat B failed before dispatch: %v", err)
	}
	if err := d.RevokeCredential(context.Background(), "task", "seat-a", "", "rotation"); err != nil {
		t.Fatal(err)
	}
	<-a.canceled
	select {
	case <-b.canceled:
		t.Fatal("revoking seat A canceled seat B")
	default:
	}
	cancelB()
	<-b.canceled
	<-aDone
	<-bDone
	if _, err := st.GetExternalAction("v018-seat-a"); err != nil {
		t.Fatal(err)
	}
}

type v018CancelBeforePrepareAdapter struct {
	SeatAdapter
	cancel context.CancelFunc
}

func (a v018CancelBeforePrepareAdapter) Capabilities(ctx context.Context) (CapManifest, error) {
	a.cancel()
	return a.SeatAdapter.Capabilities(ctx)
}

func TestV018_AUDC04_PreDispatchAbort(t *testing.T) {
	d, st := v013Dispatcher(t)
	sim := NewSimulatedAdapter()
	cap, err := sim.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := d.BindSeat("abort-seat", v018CancelBeforePrepareAdapter{SeatAdapter: sim, cancel: cancel}, cap); err != nil {
		t.Fatal(err)
	}
	first := testEnvelope("v018-zero-send")
	first.ToSeat = "abort-seat"
	result, err := d.Dispatch(ctx, DispatchRequest{Envelope: first, Risk: protocol.RiskR0,
		ExternalActionID: "v018-zero-send", IdempotencyKey: "v018-zero-send"})
	if !errors.Is(err, context.Canceled) || result.Phase != "" || sim.DispatchCount() != 0 {
		t.Fatalf("canceled before external send: %+v %v sends=%d", result, err, sim.DispatchCount())
	}
	row, err := st.GetExternalAction("v018-zero-send")
	if err != nil || row.Phase != "aborted" || row.ReservedMicroUSD != 0 || row.DispatchCount != 0 {
		t.Fatalf("prepared reservation leaked: %+v %v", row, err)
	}
	task, err := st.GetTask("task")
	if err != nil || task.UnknownCostLocked {
		t.Fatal(task, err)
	}
	second := DispatchRequest{Envelope: testEnvelope("v018-already-sent"), Risk: protocol.RiskR0,
		ExternalActionID: "v018-already-sent", IdempotencyKey: "v018-already-sent"}
	if err := d.prepareDispatchAction(context.Background(), second, cap, 0); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	dispatched := make(chan error, 1)
	go func() { <-start; dispatched <- st.MarkExternalDispatchedStrict(second.ExternalActionID, "peer", false) }()
	close(start)
	if err := <-dispatched; err != nil {
		t.Fatal(err)
	}
	if err := st.AbortPreparedActionTx(second.ExternalActionID); !errors.Is(err, ErrStageConflict) {
		t.Fatalf("dispatched action rolled back: %v", err)
	}
	row, err = st.GetExternalAction(second.ExternalActionID)
	if err != nil || row.Phase != "dispatched" || row.DispatchCount != 1 {
		t.Fatalf("authoritative dispatched row overwritten: %+v %v", row, err)
	}
}

func TestV018_AUDC05_DispatcherQuotaRollback(t *testing.T) {
	_, st := v013Dispatcher(t)
	d := NewDispatcher(st)
	cap := CapManifest{Provider: "quota", DispatchMode: "mcp_supervisor_direct", TransportKind: TransportSupervisorDirect,
		AuthBinding: AuthSupervisor, BillingMode: BillingSubscriptionQuota, CapabilityVersion: "v1",
		EffectiveMaxRisk: protocol.RiskR0, ReachableProviders: []string{"quota"}}
	a := &quotaTestAdapter{cap: cap}
	if err := d.BindSeat("quota-seat", a, cap); err != nil {
		t.Fatal(err)
	}
	d.QuotaPolicy = QuotaPolicy{Window: time.Hour, MaxCalls: 2, MaxEstimatedTokens: 100}
	request := func(id, idem string, tokens int64) DispatchRequest {
		env := testEnvelope(id)
		env.ToSeat = "quota-seat"
		return DispatchRequest{Envelope: env, Risk: protocol.RiskR0, ExternalActionID: id,
			IdempotencyKey: idem, EstimatedTokens: tokens}
	}
	if _, err := d.Dispatch(context.Background(), request("quota-success-1", "quota-idem-1", 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Dispatch(context.Background(), request("quota-duplicate", "quota-idem-1", 10)); err == nil {
		t.Fatal("duplicate idempotency charged quota")
	}
	if _, err := d.Dispatch(context.Background(), request("quota-invalid", "quota-idem-invalid", -1)); err == nil {
		t.Fatal("invalid preparation charged quota")
	}
	for _, id := range []string{"quota-duplicate", "quota-invalid"} {
		if _, err := st.GetExternalAction(id); !errors.Is(err, ErrDispatchNotFound) {
			t.Fatalf("failed preparation persisted action %s: %v", id, err)
		}
	}
	if _, err := d.Dispatch(context.Background(), request("quota-success-2", "quota-idem-2", 10)); err != nil {
		t.Fatalf("failed preparation consumed a quota slot: %v", err)
	}
	if _, err := d.Dispatch(context.Background(), request("quota-over-limit", "quota-idem-3", 10)); !errors.Is(err, ErrQuotaLimitReached) {
		t.Fatalf("third successful slot admitted: %v", err)
	}
	first, err := st.GetExternalAction("quota-success-1")
	if err != nil || first.Phase != "receipt" || first.DispatchCount != 1 || a.calls != 2 {
		t.Fatalf("failed preparation damaged historical success: %+v %v sends=%d", first, err, a.calls)
	}
}
