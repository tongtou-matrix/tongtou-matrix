package adapter

import (
	"context"
	"errors"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var (
	ErrAdapterUnavailable          = errors.New("adapter unavailable")
	ErrCodexExecForbidden          = errors.New("codex exec is forbidden")
	ErrLeadUnavailable             = errors.New("lead unavailable: dispatch stopped")
	ErrHumanApprovalPending        = errors.New("R2 requires owner approval")
	ErrNetworkGrantRequired        = errors.New("active egress grant required")
	ErrCapabilityDrift             = errors.New("provider capability drift")
	ErrExternalIndeterminate       = errors.New("external action indeterminate: no automatic retry")
	ErrDispatchPermitRequired      = errors.New("provider dispatch requires dispatcher permit")
	ErrCredentialRevoked           = errors.New("credential revoked")
	ErrQuotaLimitReached           = errors.New("subscription quota limit reached")
	ErrCheckpointRequired          = errors.New("switch checkpoint required")
	ErrCLISandboxRequired          = errors.New("official CLI sandbox required")
	ErrRelayDisabled               = errors.New("unverified relay disabled")
	ErrRelayACKRequired            = errors.New("unverified relay Owner ACK required")
	ErrRelayUnboundPayloadDenied   = errors.New("unverified relay payload unbound")
	ErrRelayRiskDenied             = errors.New("unverified relay risk denied")
	ErrRelaySSRFBlocked            = errors.New("unverified relay destination blocked")
	ErrRelayPricingRequired        = errors.New("unverified relay independent pricing proof required")
	ErrRelaySharedCredentialDenied = errors.New("unverified relay shared credential denied")
)

// SeatAdapter is the frozen Slice 3 four-method provider boundary.
type SeatAdapter interface {
	Capabilities(context.Context) (CapManifest, error)
	Dispatch(context.Context, protocol.Envelope) (DispatchResult, error)
	PollReceipt(context.Context, string) (Receipt, error)
	Interrupt(context.Context, bool) error
}

type CapManifest struct {
	Provider                     string
	DispatchMode                 string
	TransportKind                string
	AuthBinding                  string
	Destination                  string
	CredFingerprint              string
	CapabilityVersion            string
	BillingMode                  string
	EffectiveMaxRisk             protocol.RiskLevel
	ProviderAtMostOnceGuaranteed bool
	RequiresNetwork              bool
	ReachableProviders           []string
	VerifiedAt                   time.Time
	ProviderTrust                string
	RemoteAccountOwnership       string
}

type DispatchResult struct {
	ExternalID string
	Phase      string
	Receipt    Receipt
}

type Receipt struct {
	ExternalID     string
	Phase          string
	Summary        string
	ActualMicroUSD int64
	CostKnown      bool
	At             time.Time
}

// CommandRunner is injected so tests and offline suites never invoke a provider CLI.
type CommandRunner func(context.Context, string, []string, []byte) ([]byte, error)

type dispatchPermitKey struct{}

func authorizedContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, dispatchPermitKey{}, true)
}

func hasDispatchPermit(ctx context.Context) bool {
	return ctx.Value(dispatchPermitKey{}) == true
}
