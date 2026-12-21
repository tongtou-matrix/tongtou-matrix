package adapter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const (
	TransportSimulated        = "simulated"
	TransportCompatHTTP       = "compat_http"
	TransportOfficialCLI      = "official_cli"
	TransportOAuthSession     = "oauth_session"
	TransportSupervisorDirect = "supervisor_direct"
	AuthNone                  = "none"
	AuthAPIKey                = "api_key"
	AuthOfficialCLISession    = "official_cli_session"
	AuthOAuthSession          = "oauth_session"
	AuthSupervisor            = "supervisor"
	BillingSubscriptionQuota  = "subscription_quota"
	BillingAPIMicroUSD        = "api_micro_usd"
	BillingZeroLocal          = "zero_local"
)

type CheckpointToken struct {
	Seat string
	ID   uint64
}

func (d *Dispatcher) AcquireSwitchCheckpoint(seat string) (CheckpointToken, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, ok := d.seats[seat]
	if !ok {
		return CheckpointToken{}, ErrAdapterUnavailable
	}
	if b.revoked {
		return CheckpointToken{}, ErrCredentialRevoked
	}
	if b.inflightCount != 0 || b.rebinding || b.checkpointHeld {
		return CheckpointToken{}, ErrCheckpointRequired
	}
	d.checkpointSeq++
	b.checkpointHeld, b.checkpointID = true, d.checkpointSeq
	d.seats[seat] = b
	return CheckpointToken{Seat: seat, ID: b.checkpointID}, nil
}
func (d *Dispatcher) ReleaseSwitchCheckpoint(token CheckpointToken) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, ok := d.seats[token.Seat]
	if !ok || token.ID == 0 || !b.checkpointHeld || b.checkpointID != token.ID {
		return ErrCheckpointRequired
	}
	b.checkpointHeld, b.checkpointID = false, 0
	d.seats[token.Seat] = b
	return nil
}
func (d *Dispatcher) IsSwitchCheckpointActive(token CheckpointToken) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, ok := d.seats[token.Seat]
	return ok && token.ID != 0 && b.checkpointHeld && b.checkpointID == token.ID && b.inflightCount == 0 && !b.revoked
}

type Route struct {
	SeatID, ProviderFamily, TransportKind, AuthBinding           string
	CapabilityVersion, Destination, CredFingerprint, BillingMode string
	ProviderTrust                                                string
}

func (r Route) Validate() error {
	if r.SeatID == "" || r.ProviderFamily == "" || r.CapabilityVersion == "" {
		return fmt.Errorf("route identity incomplete")
	}
	if r.Destination != "" && classifyProviderTrust(r.Destination, r.ProviderTrust) == "invalid_forbidden" {
		return fmt.Errorf("route destination forbidden")
	}
	switch r.TransportKind {
	case TransportSimulated:
		if r.AuthBinding != AuthNone || r.BillingMode != BillingZeroLocal || r.Destination != "" || r.CredFingerprint != "" {
			return fmt.Errorf("invalid simulated route")
		}
	case TransportCompatHTTP:
		if r.AuthBinding != AuthAPIKey && r.AuthBinding != AuthNone {
			return fmt.Errorf("API route auth invalid")
		}
		if r.AuthBinding == AuthAPIKey && (len(r.CredFingerprint) != 12 || r.BillingMode != BillingAPIMicroUSD || strings.ToLower(r.CredFingerprint) != r.CredFingerprint) {
			return fmt.Errorf("API credential or billing invalid")
		}
		if r.AuthBinding == AuthAPIKey {
			if _, err := hex.DecodeString(r.CredFingerprint); err != nil {
				return fmt.Errorf("API credential fingerprint invalid")
			}
		}
		if r.AuthBinding == AuthNone && r.BillingMode != BillingZeroLocal {
			return fmt.Errorf("local API billing invalid")
		}
		if !validRouteURL(r.Destination, r.AuthBinding == AuthNone) {
			return fmt.Errorf("API destination invalid")
		}
	case TransportOfficialCLI, TransportOAuthSession:
		if r.BillingMode != BillingSubscriptionQuota || !validRouteURL(r.Destination, false) || r.CredFingerprint != "" {
			return fmt.Errorf("subscription route invalid")
		}
		if r.TransportKind == TransportOfficialCLI && r.AuthBinding != AuthOfficialCLISession {
			return fmt.Errorf("CLI auth invalid")
		}
		if r.TransportKind == TransportOAuthSession && r.AuthBinding != AuthOAuthSession {
			return fmt.Errorf("OAuth auth invalid")
		}
	case TransportSupervisorDirect:
		if r.AuthBinding != AuthSupervisor || r.BillingMode != BillingSubscriptionQuota || !validRouteURL(r.Destination, false) {
			return fmt.Errorf("supervisor route invalid")
		}
	default:
		return fmt.Errorf("unknown route transport")
	}
	return nil
}

func validRouteURL(raw string, localOnly bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Port() == "15721" {
		return false
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	local := strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
	if localOnly {
		return local && (u.Scheme == "http" || u.Scheme == "https")
	}
	return u.Scheme == "https" || local && u.Scheme == "http"
}

type ProviderRegistry struct {
	mu     sync.RWMutex
	frozen bool
	routes map[string]Route
}

func NewProviderRegistry() *ProviderRegistry { return &ProviderRegistry{routes: map[string]Route{}} }
func (p *ProviderRegistry) Register(r Route) error {
	r.ProviderTrust = classifyProviderTrust(r.Destination, r.ProviderTrust)
	if err := r.Validate(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frozen {
		return fmt.Errorf("provider registry frozen")
	}
	if p.routes == nil {
		p.routes = map[string]Route{}
	}
	if _, ok := p.routes[r.SeatID]; ok {
		return fmt.Errorf("duplicate route")
	}
	p.routes[r.SeatID] = r
	return nil
}
func (p *ProviderRegistry) Freeze() { p.mu.Lock(); p.frozen = true; p.mu.Unlock() }
func (p *ProviderRegistry) Lookup(seat string) (Route, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	r, ok := p.routes[seat]
	return r, ok
}
func (p *ProviderRegistry) List() []Route {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]Route, 0, len(p.routes))
	for _, r := range p.routes {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Route) int { return strings.Compare(a.SeatID, b.SeatID) })
	return out
}

func CredentialFingerprint(secret string) string {
	if secret == "" {
		return ""
	}
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])[:12]
}

func sameRouteOrigin(a, b string) bool {
	x, errX := url.Parse(a)
	y, errY := url.Parse(b)
	if errX != nil || errY != nil || x.Hostname() == "" || y.Hostname() == "" || x.Scheme != y.Scheme || !strings.EqualFold(x.Hostname(), y.Hostname()) {
		return false
	}
	port := func(u *url.URL) string {
		if u.Port() != "" {
			return u.Port()
		}
		if u.Scheme == "https" {
			return "443"
		}
		if u.Scheme == "http" {
			return "80"
		}
		return ""
	}
	return port(x) == port(y)
}

type QuotaPolicy struct {
	Window             time.Duration
	MaxCalls           int
	MaxEstimatedTokens int64
}

func DefaultQuotaPolicy() QuotaPolicy { return QuotaPolicy{60 * time.Minute, 30, 250000} }

type OwnerACKVerifier func(context.Context, string, string, string) error
type OfficialCLISandboxGate func(context.Context, string) error

type canonicalCapPayload struct {
	Provider, DispatchMode, TransportKind, AuthBinding, Destination, CredFingerprint string
	CapabilityVersion, BillingMode                                                   string
	EffectiveMaxRisk                                                                 protocol.RiskLevel
	RequiresNetwork, ProviderAtMostOnceGuaranteed                                    bool
	ReachableProviders                                                               []string
	ProviderTrust, RemoteAccountOwnership                                            string
}

func capPayload(c CapManifest) canonicalCapPayload {
	reach := append([]string{}, c.ReachableProviders...)
	slices.Sort(reach)
	return canonicalCapPayload{c.Provider, c.DispatchMode, c.TransportKind, c.AuthBinding, c.Destination, c.CredFingerprint, c.CapabilityVersion, c.BillingMode, c.EffectiveMaxRisk, c.RequiresNetwork, c.ProviderAtMostOnceGuaranteed, reach, c.ProviderTrust, c.RemoteAccountOwnership}
}

func CanonicalRelayEnableDigest(taskID, seat string, cap CapManifest) (string, error) {
	return hashCanonical(struct {
		TaskID, Seat string
		Capability   canonicalCapPayload
	}{taskID, seat, capPayload(cap)})
}
func hashCanonical(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}
func CanonicalRebindDigest(taskID, seat string, oldCap, nextCap CapManifest) (string, error) {
	return hashCanonical(struct {
		TaskID, Seat string
		Old, Next    canonicalCapPayload
	}{taskID, seat, capPayload(oldCap), capPayload(nextCap)})
}
func CanonicalQuotaOverrideDigest(taskID, seat, routeKey string, estTokens, windowSec int64, maxCalls int, maxTokens int64) (string, error) {
	return hashCanonical(struct {
		TaskID, Seat, RouteKey string
		EstTokens, WindowSec   int64
		MaxCalls               int
		MaxTokens              int64
	}{taskID, seat, routeKey, estTokens, windowSec, maxCalls, maxTokens})
}
