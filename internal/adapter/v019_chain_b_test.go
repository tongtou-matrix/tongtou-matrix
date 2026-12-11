package adapter

import (
	"context"
	"errors"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestV019_AUDB03_DispatcherRejectsCrossTaskGrant(t *testing.T) {
	d, st := v013Dispatcher(t)
	g := v013Grant(t, st)
	d.OnLeadHalt = func() error { return nil }
	cap := CapManifest{BillingMode: BillingSubscriptionQuota, RequiresNetwork: true, Destination: g.Destination}
	req := DispatchRequest{Envelope: testEnvelope("v019-cross-task"), Risk: protocol.RiskR0,
		RequiresNetwork: true, EgressGrantID: g.GrantID, Destination: g.Destination}
	if _, err := d.checkPolicy(context.Background(), req, cap); err != nil {
		t.Fatal(err)
	}
	req.Envelope.TaskID = "other-task"
	if _, err := d.checkPolicy(context.Background(), req, cap); !errors.Is(err, ErrNetworkGrantRequired) {
		t.Fatalf("cross-task grant accepted: %v", err)
	}
}
