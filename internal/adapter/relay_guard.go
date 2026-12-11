package adapter

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const relayTrust = "unverified_relay"

func IsOfficialProviderHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(host, ".")) {
	case "api.openai.com", "api.anthropic.com", "api.x.ai", "generativelanguage.googleapis.com",
		"api.deepseek.com", "dashscope.aliyuncs.com", "api.moonshot.cn",
		"open.bigmodel.cn", "api.minimaxi.com", "api.minimax.io", "ark.cn-beijing.volces.com":
		return true
	}
	return false
}

func providerMatchesOfficialHost(provider, host string) bool {
	owners := map[string]string{
		"api.openai.com": "openai", "api.anthropic.com": "anthropic", "api.x.ai": "xai",
		"generativelanguage.googleapis.com": "google", "api.deepseek.com": "deepseek",
		"dashscope.aliyuncs.com": "qwen", "api.moonshot.cn": "kimi",
		"open.bigmodel.cn": "glm", "api.minimaxi.com": "minimax", "api.minimax.io": "minimax",
		"ark.cn-beijing.volces.com": "doubao",
	}
	return provider == owners[strings.ToLower(strings.TrimSuffix(host, "."))]
}

func classifyProviderTrust(destination, declared string) string {
	u, err := url.Parse(destination)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Port() == "15721" {
		return "invalid_forbidden"
	}
	if declared == relayTrust {
		return relayTrust
	}
	if isLoopbackHost(u.Hostname()) || !IsOfficialProviderHost(u.Hostname()) {
		return relayTrust
	}
	if u.Scheme != "https" {
		return "invalid_forbidden"
	}
	return "official"
}

func ValidateRelayPublicIP(ip net.IP) error {
	return validatePublicIP(ip)
}

// NewRelayHardenedTransport resolves and validates every address in the actual DialContext path.
func NewRelayHardenedTransport(registeredHost string, base *http.Transport, resolver *net.Resolver) (*http.Transport, error) {
	if registeredHost == "" || isLoopbackHost(registeredHost) || net.ParseIP(registeredHost) != nil || IsOfficialProviderHost(registeredHost) {
		return nil, ErrRelaySSRFBlocked
	}
	if base == nil {
		base = http.DefaultTransport.(*http.Transport)
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	t := base.Clone()
	t.Proxy = nil
	t.DialTLSContext = nil
	t.TLSNextProto = nil
	// The caller's TLS bypass flag is never propagated to the resulting transport.
	if t.TLSClientConfig != nil {
		t.TLSClientConfig = t.TLSClientConfig.Clone()
		t.TLSClientConfig.InsecureSkipVerify = false
		t.TLSClientConfig.VerifyConnection = nil
		t.TLSClientConfig.VerifyPeerCertificate = nil
	}
	if err := applyTransportHardening(t, 30*time.Second, false); err != nil {
		return nil, err
	}
	t.TLSClientConfig.ServerName = registeredHost
	t.DialContext = pinnedDialer(registeredHost, resolver, 30*time.Second)
	return t, nil
}

type relayArtifact struct {
	Class protocol.DataClass
	Bytes []byte
	SHA   string
}
type RelayArtifactRegistry struct {
	mu        sync.RWMutex
	roots     map[string]bool
	artifacts map[string]relayArtifact
}

func NewRelayArtifactRegistry(allowedRoots []string) (*RelayArtifactRegistry, error) {
	if len(allowedRoots) == 0 {
		return nil, ErrRelayUnboundPayloadDenied
	}
	r := &RelayArtifactRegistry{roots: make(map[string]bool), artifacts: make(map[string]relayArtifact)}
	for _, root := range allowedRoots {
		if !filepath.IsAbs(root) || root == "/" {
			return nil, ErrRelayUnboundPayloadDenied
		}
		clean := filepath.Clean(root)
		if strings.Contains(clean, "/.ssh") || strings.Contains(clean, "/.aws") || strings.Contains(clean, "/.grok") || strings.Contains(clean, "/Keychains") {
			return nil, ErrRelayUnboundPayloadDenied
		}
		st, err := os.Lstat(clean)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return nil, ErrRelayUnboundPayloadDenied
		}
		physical, err := filepath.EvalSymlinks(clean)
		if err != nil || sensitiveRelayPath(physical) {
			return nil, ErrRelayUnboundPayloadDenied
		}
		r.roots[physical] = true
	}
	return r, nil
}

func sensitiveRelayPath(path string) bool {
	for _, part := range strings.Split(filepath.Clean(path), string(filepath.Separator)) {
		switch strings.ToLower(part) {
		case ".ssh", ".aws", ".grok", "keychains":
			return true
		}
	}
	return false
}

func (r *RelayArtifactRegistry) RegisterP0P1File(id, rootPath, relPath string) error {
	if r == nil || id == "" {
		return ErrRelayUnboundPayloadDenied
	}
	rootPath = filepath.Clean(rootPath)
	st, statErr := os.Lstat(rootPath)
	if statErr != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return ErrRelayUnboundPayloadDenied
	}
	rootPath, statErr = filepath.EvalSymlinks(rootPath)
	if statErr != nil {
		return ErrRelayUnboundPayloadDenied
	}
	if !r.roots[rootPath] {
		return ErrRelayUnboundPayloadDenied
	}
	parts := strings.SplitN(relPath, "/", 2)
	if len(parts) != 2 || (parts[0] != "p0" && parts[0] != "p1") {
		return ErrRelayUnboundPayloadDenied
	}
	b, err := openRelayFileNoFollow(rootPath, parts[0], parts[1])
	if err != nil {
		return errors.Join(ErrRelayUnboundPayloadDenied, err)
	}
	if err := validateRelayPayload(b); err != nil {
		return err
	}
	class := protocol.DataClassP0
	if parts[0] == "p1" {
		class = protocol.DataClassP1
	}
	h := sha256.Sum256(b)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.artifacts[id]; exists {
		return ErrRelayUnboundPayloadDenied
	}
	r.artifacts[id] = relayArtifact{class, append([]byte(nil), b...), hex.EncodeToString(h[:])}
	return nil
}

func (r *RelayArtifactRegistry) BoundPayload(ids []string, class protocol.DataClass) ([]byte, error) {
	if r == nil || len(ids) == 0 || (class != protocol.DataClassP0 && class != protocol.DataClassP1) {
		return nil, ErrRelayUnboundPayloadDenied
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []byte
	for _, id := range ids {
		entry, ok := r.artifacts[id]
		if !ok || entry.Class != class {
			return nil, ErrRelayUnboundPayloadDenied
		}
		h := sha256.Sum256(entry.Bytes)
		if hex.EncodeToString(h[:]) != entry.SHA {
			return nil, ErrRelayUnboundPayloadDenied
		}
		if len(entry.Bytes) > 1<<20-len(out) {
			return nil, ErrRelayUnboundPayloadDenied
		}
		out = append(out, entry.Bytes...)
	}
	if err := validateRelayPayload(out); err != nil {
		return nil, err
	}
	return out, nil
}

func validateRelayPayload(b []byte) error {
	if redact.VerifyCleanMixedText(b) != nil || redact.HasCoreP3Marker(b) || redact.ClassifyFragments([]string{string(b)}, nil) == protocol.DataClassP3 {
		return ErrRelayUnboundPayloadDenied
	}
	lower := strings.ToLower(string(b))
	for _, forbidden := range []string{"-----begin private key-----", "-----begin rsa private key-----", "-----begin openssh private key-----", "-----begin ec private key-----", "-----begin dsa private key-----", "sk-", "api_key=", "password=", "p3:"} {
		if strings.Contains(lower, forbidden) {
			return ErrRelayUnboundPayloadDenied
		}
	}
	return nil
}

type relayOutboundRequest struct {
	Model     string         `json:"model"`
	MaxTokens int            `json:"max_tokens"`
	Messages  []relayMessage `json:"messages"`
}
type relayMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type relayBodyContextKey struct{}
type relayBodyBinding struct {
	Body []byte
	SHA  string
}

func makeRelayOutboundBody(model string, maxTokens int, content []byte) ([]byte, error) {
	if model == "" || maxTokens <= 0 || len(content) == 0 {
		return nil, ErrRelayUnboundPayloadDenied
	}
	return json.Marshal(relayOutboundRequest{Model: model, MaxTokens: maxTokens, Messages: []relayMessage{{"user", string(content)}}})
}

func bindRelayOutboundBody(ctx context.Context, body []byte) context.Context {
	h := sha256.Sum256(body)
	return context.WithValue(ctx, relayBodyContextKey{}, relayBodyBinding{append([]byte(nil), body...), hex.EncodeToString(h[:])})
}

func relayBodyFromContext(ctx context.Context) ([]byte, error) {
	binding, ok := ctx.Value(relayBodyContextKey{}).(relayBodyBinding)
	if !ok {
		return nil, ErrRelayUnboundPayloadDenied
	}
	h := sha256.Sum256(binding.Body)
	if len(binding.SHA) != 64 || subtle.ConstantTimeCompare([]byte(hex.EncodeToString(h[:])), []byte(binding.SHA)) != 1 {
		return nil, ErrRelayUnboundPayloadDenied
	}
	return append([]byte(nil), binding.Body...), nil
}

func checkRelayCostGate(a SeatAdapter, maxTokens int) error {
	compat, ok := a.(*OpenAICompatAdapter)
	if !ok || compat.cfg.Pricing == nil || compat.cfg.ZeroCostLocal || maxTokens <= 0 {
		return ErrRelayPricingRequired
	}
	// No remote billing authority is pinned in v0.1.4. All production relay sends stop here.
	return ErrRelayPricingRequired
}

func validateRelayDestination(destination string) error {
	u, err := url.Parse(destination)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || isLoopbackHost(u.Hostname()) || IsOfficialProviderHost(u.Hostname()) || u.Port() == "15721" {
		return ErrRelaySSRFBlocked
	}
	return nil
}

// EnableUnverifiedRelayWithCheckpoint consumes the Owner ACK once on the same store transaction as its audit record.
func (d *Dispatcher) EnableUnverifiedRelayWithCheckpoint(ctx context.Context, token CheckpointToken, taskID, seat, approvalID string) error {
	if d == nil || taskID == "" || seat == "" || approvalID == "" || token.Seat != seat || token.ID == 0 {
		return ErrRelayACKRequired
	}
	d.seatLifecycleMu.Lock()
	defer d.seatLifecycleMu.Unlock()
	d.mu.Lock()
	b, ok := d.seats[seat]
	if !ok || b.revoked || b.rebinding || !b.checkpointHeld || b.checkpointID != token.ID || b.inflightCount != 0 || classifyProviderTrust(b.expected.Destination, b.expected.ProviderTrust) != relayTrust {
		d.mu.Unlock()
		return ErrCheckpointRequired
	}
	cap := b.expected
	d.mu.Unlock()
	if d.OwnerACKVerifier == nil || d.Store == nil {
		return ErrRelayACKRequired
	}
	digest, err := CanonicalRelayEnableDigest(taskID, seat, cap)
	if err != nil {
		return err
	}
	if err := d.OwnerACKVerifier(ctx, approvalID, "route.enable_unverified_relay", digest); err != nil {
		return errors.Join(ErrRelayACKRequired, err)
	}
	if err := d.Store.ConsumeRelayACKTx(approvalID, taskID, seat, digest); err != nil {
		return errors.Join(ErrRelayACKRequired, err)
	}
	d.mu.Lock()
	b = d.seats[seat]
	if b.revoked || b.rebinding || !b.checkpointHeld || b.checkpointID != token.ID || b.inflightCount != 0 {
		d.mu.Unlock()
		return ErrCheckpointRequired
	}
	d.relayEnabled[seat] = relayEnableBinding{taskID: taskID, digest: digest}
	b.checkpointHeld, b.checkpointID = false, 0
	d.seats[seat] = b
	d.mu.Unlock()
	return nil
}

func (d *Dispatcher) checkRelayPreflight(ctx context.Context, req DispatchRequest, cap CapManifest, a SeatAdapter) (context.Context, error) {
	if cap.ProviderTrust != relayTrust || cap.RemoteAccountOwnership != provenance.RemoteOwnershipUnverified || len(cap.ReachableProviders) != 0 {
		return ctx, ErrRelayDisabled
	}
	if err := validateRelayDestination(cap.Destination); err != nil {
		return ctx, err
	}
	d.mu.Lock()
	binding := d.relayEnabled[req.Envelope.ToSeat]
	d.mu.Unlock()
	digest, err := CanonicalRelayEnableDigest(req.Envelope.TaskID, req.Envelope.ToSeat, cap)
	if err != nil || binding.taskID != req.Envelope.TaskID || binding.digest != digest {
		return ctx, ErrRelayDisabled
	}
	if req.RequireIndependentReview || req.Provenance.NestedStatus != provenance.NestedUnknown {
		return ctx, ErrRelayRiskDenied
	}
	if req.Risk == protocol.RiskR2 || req.Risk != protocol.RiskR0 && req.Risk != protocol.RiskR1 {
		return ctx, ErrRelayRiskDenied
	}
	if req.Risk == protocol.RiskR1 {
		if req.RelayR1SandboxAuthID == "" || d.R1WriteGate == nil || d.RelayR1SandboxAuthVerifier == nil {
			return ctx, ErrRelayRiskDenied
		}
		if err := d.R1WriteGate(); err != nil {
			return ctx, errors.Join(ErrRelayRiskDenied, err)
		}
		if err := d.RelayR1SandboxAuthVerifier(ctx, req.RelayR1SandboxAuthID); err != nil {
			return ctx, errors.Join(ErrRelayRiskDenied, err)
		}
	}
	content, err := d.RelayRegistry.BoundPayload(req.RelayArtifactIDs, req.Envelope.DataClass)
	if err != nil || string(content) != req.Envelope.Summary {
		return ctx, ErrRelayUnboundPayloadDenied
	}
	compat, ok := a.(*OpenAICompatAdapter)
	if !ok {
		return ctx, ErrRelayDisabled
	}
	if req.RelayMaxCompletionTokens <= 0 {
		return ctx, ErrRelayPricingRequired
	}
	body, err := makeRelayOutboundBody(compat.cfg.Model, req.RelayMaxCompletionTokens, content)
	if err != nil {
		return ctx, err
	}
	if d.Store == nil || cap.CredFingerprint == "" {
		return ctx, ErrRelaySharedCredentialDenied
	}
	if err := d.Store.CheckRelayCredSeat(req.Envelope.TaskID, cap.CredFingerprint, req.Envelope.ToSeat, req.RelayDeclaredSharedCred); err != nil {
		if errors.Is(err, ErrRelaySharedCredential) {
			return ctx, errors.Join(ErrRelaySharedCredentialDenied, err)
		}
		return ctx, err
	}
	pricingGate := checkRelayCostGate
	if d.relayPricingVerifier != nil {
		pricingGate = d.relayPricingVerifier
	}
	if err := pricingGate(a, req.RelayMaxCompletionTokens); err != nil {
		return ctx, err
	}
	return bindRelayOutboundBody(ctx, body), nil
}
