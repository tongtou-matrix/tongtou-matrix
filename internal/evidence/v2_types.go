package evidence

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

const (
	SchemaVerV1              = "v1"
	SchemaVerV2              = "v2"
	TierSubItem              = "sub_item"
	ConfigProjectionVerV1    = "cfg_proj_v1"
	CanonicalProofBoundaryV2 = "OFFLINE_VERIFY_V2_ZERO_TRUST_RECOMPUTATION_AND_SIX_TUPLE_FRESHNESS_ONLY"
	FreshnessFresh           = "FRESH"
	FreshnessStale           = "STALE"

	BillingZeroLocal         = "zero_local"
	BillingSubscriptionQuota = "subscription_quota"
	BillingAPIMicroUSD       = "api_micro_usd"

	BypassNoIndependentAudit = "NO_INDEPENDENT_AUDIT"
)

// ProvenanceFingerprint is the 6-tuple freshness fingerprint for v2 evidence packs.
type ProvenanceFingerprint struct {
	SourceHeadSHA            string `json:"source_head_sha"`
	SourceTreeSHA            string `json:"source_tree_sha"`
	DirtyTreeContentDigest   string `json:"dirty_tree_content_digest"`
	EffectiveConfigDigest    string `json:"effective_config_digest"`
	CriteriaVersion          string `json:"criteria_version"`
	InputAndDependencyDigest string `json:"input_and_dependency_digest"`
}

// ConfigProjectionV1 defines the exact cfg_proj_v1 whitelist for effective_config_digest.
// Excluded transcript/UI display fields are carried with json:"-" so callers can pass full
// config values while guaranteeing they never influence ComputeEffectiveConfigDigest.
type ConfigProjectionV1 struct {
	ConfigProjectionVersion  string                            `json:"config_projection_version"`
	GovernanceDomain         string                            `json:"governance_domain"`
	PolicyMode               string                            `json:"policy_mode"`
	RouteMode                string                            `json:"route_mode"`
	CriteriaVersion          string                            `json:"criteria_version"`
	FrozenSeatBindings       map[string]provenance.SeatBinding `json:"frozen_seat_bindings"`
	AuthorizedVoterRoles     []string                          `json:"authorized_voter_roles"`
	QuorumRule               string                            `json:"quorum_rule"`
	RiskTier                 string                            `json:"risk_tier"`
	SensitivePathRulesDigest string                            `json:"sensitive_path_rules_digest"`
	BudgetCapMicroUSD        int64                             `json:"budget_cap_micro_usd"`
	QuotaWindowPolicy        string                            `json:"quota_window_policy"`
	EgressGrantScopeDigest   string                            `json:"egress_grant_scope_digest"`
	SandboxProfileDigest     string                            `json:"sandbox_profile_digest"`

	// Explicitly excluded non-semantic fields (never hashed into effective_config_digest):
	TranscriptMode              string `json:"-"`
	TranscriptRetentionBytesCap int64  `json:"-"`
	TranscriptRetentionDays     int    `json:"-"`
	UILocale                    string `json:"-"`
	UITheme                     string `json:"-"`
	UXPresetDisplayDensity      string `json:"-"`
	WebListenPort               int    `json:"-"`
}

// ProviderEgressMeta records non-sensitive outbound provider routing metadata in v2 evidence packs.
// Secrets and sensitive headers are never stored here.
type ProviderEgressMeta struct {
	Seat            string `json:"seat,omitempty"`
	Protocol        string `json:"protocol"`
	DestinationHost string `json:"destination_host"`
	ProviderTrust   string `json:"provider_trust"`
}

// EvidenceManifestV2 is the strict schema_ver="v2" manifest carrying signed raw facts.
type EvidenceManifestV2 struct {
	SchemaVer               string                      `json:"schema_ver"`
	PackID                  string                      `json:"pack_id"`
	ObjectID                string                      `json:"object_id"`
	ParentID                string                      `json:"parent_id"`
	Tier                    string                      `json:"tier"`
	WorkflowContext         string                      `json:"workflow_context"`
	RouteMode               string                      `json:"route_mode"`
	PolicyMode              string                      `json:"policy_mode"`
	BillingMode             string                      `json:"billing_mode"`
	CostUnknown             bool                        `json:"cost_unknown"`
	IntegrityOK             bool                        `json:"integrity_ok"`
	ReviewSatisfied         bool                        `json:"review_satisfied"`
	OfficialPass            bool                        `json:"official_pass"`
	CanStampIndependent     bool                        `json:"can_stamp_independent"`
	BypassedItems           []string                    `json:"bypassed_items"`
	SeatHeterogeneity       string                      `json:"seat_heterogeneity"`
	DegradedSeats           []provenance.DegradedSeat   `json:"degraded_seats"`
	ConfigProjectionVersion string                      `json:"config_projection_version"`
	ConfigProjection        *ConfigProjectionV1         `json:"config_projection"`
	Fingerprint             ProvenanceFingerprint       `json:"provenance_fingerprint"`
	PolicySnapshot          provenance.PolicySnapshotV2 `json:"policy_snapshot"`
	Author                  provenance.AuthorRecordV2   `json:"author"`
	ReviewTickets           []provenance.ReviewVoteV2   `json:"review_tickets"`
	ExportedAuditChainValid bool                        `json:"exported_audit_chain_valid"`
	AuditChainStatusSource  string                      `json:"audit_chain_status_source"`
	ProofBoundary           string                      `json:"proof_boundary"`
	RollbackSHA256          string                      `json:"rollback_sha256"`
	SummarySHA256           string                      `json:"summary_sha256"`
	Artifacts               []Artifact                  `json:"artifacts"`
	ProviderEgress          []ProviderEgressMeta        `json:"provider_egress,omitempty"`
	ManifestContentSHA256   string                      `json:"manifest_content_sha256"`
	Signature               string                      `json:"signature,omitempty"`
}

// PackInputV2 configures immutable construction of a schema_ver="v2" evidence pack.
type PackInputV2 struct {
	StateDir                string
	PackID                  string
	ObjectID                string
	ParentID                string
	Tier                    string
	WorkflowContext         string
	RouteMode               string
	PolicyMode              string
	BillingMode             string
	CostUnknown             bool
	ConfigProjection        *ConfigProjectionV1
	Fingerprint             ProvenanceFingerprint
	PolicySnapshot          provenance.PolicySnapshotV2
	Author                  provenance.AuthorRecordV2
	ReviewTickets           []provenance.ReviewVoteV2
	ExportedAuditChainValid bool
	Rollback                any
	Summary                 string
	Attachments             map[string][]byte
	ProviderEgress          []ProviderEgressMeta
	PinnedOfficialPubKey    []byte
	ManifestSigningKey      []byte
}

// ComputeEffectiveConfigDigest hashes the canonical lexicographically-sorted cfg_proj_v1 JSON.
// Transcript and UI display fields are explicitly excluded so toggling them preserves FRESHness.
func ComputeEffectiveConfigDigest(cfg ConfigProjectionV1) string {
	roles := make([]string, 0, len(cfg.AuthorizedVoterRoles))
	for _, r := range cfg.AuthorizedVoterRoles {
		if norm := strings.ToLower(strings.TrimSpace(r)); norm != "" && !slices.Contains(roles, norm) {
			roles = append(roles, norm)
		}
	}
	slices.Sort(roles)

	bindings := make(map[string]map[string]any, len(cfg.FrozenSeatBindings))
	for seat, b := range cfg.FrozenSeatBindings {
		key := strings.ToLower(strings.TrimSpace(seat))
		bindings[key] = map[string]any{
			"account_id":     strings.ToLower(strings.TrimSpace(b.AccountID)),
			"model_id":       strings.ToLower(strings.TrimSpace(b.ModelID)),
			"profile_id":     strings.ToLower(strings.TrimSpace(b.ProfileID)),
			"provider_id":    strings.ToLower(strings.TrimSpace(b.ProviderID)),
			"provider_trust": strings.TrimSpace(b.ProviderTrust),
			"route_epoch":    b.RouteEpoch,
			"transport_kind": strings.ToLower(strings.TrimSpace(b.TransportKind)),
		}
	}

	canonical := map[string]any{
		"authorized_voter_roles":      roles,
		"budget_cap_micro_usd":        cfg.BudgetCapMicroUSD,
		"config_projection_version":   ConfigProjectionVerV1,
		"criteria_version":            strings.TrimSpace(cfg.CriteriaVersion),
		"egress_grant_scope_digest":   strings.ToLower(strings.TrimSpace(cfg.EgressGrantScopeDigest)),
		"frozen_seat_bindings":        bindings,
		"governance_domain":           strings.ToLower(strings.TrimSpace(cfg.GovernanceDomain)),
		"policy_mode":                 strings.ToLower(strings.TrimSpace(cfg.PolicyMode)),
		"quorum_rule":                 strings.ToLower(strings.TrimSpace(cfg.QuorumRule)),
		"quota_window_policy":         strings.TrimSpace(cfg.QuotaWindowPolicy),
		"risk_tier":                   strings.ToUpper(strings.TrimSpace(cfg.RiskTier)),
		"route_mode":                  strings.ToLower(strings.TrimSpace(cfg.RouteMode)),
		"sandbox_profile_digest":      strings.ToLower(strings.TrimSpace(cfg.SandboxProfileDigest)),
		"sensitive_path_rules_digest": strings.ToLower(strings.TrimSpace(cfg.SensitivePathRulesDigest)),
	}
	raw, _ := json.Marshal(canonical)
	return hashBytes(raw)
}

// CheckFreshness compares a v2 manifest's 6-tuple fingerprint against the current workspace fingerprint.
func CheckFreshness(m EvidenceManifestV2, cur ProvenanceFingerprint) (string, error) {
	a, b := m.Fingerprint, cur
	if strings.TrimSpace(a.SourceHeadSHA) == "" || strings.TrimSpace(a.SourceTreeSHA) == "" ||
		strings.TrimSpace(a.EffectiveConfigDigest) == "" || strings.TrimSpace(a.CriteriaVersion) == "" ||
		strings.TrimSpace(a.InputAndDependencyDigest) == "" {
		return FreshnessStale, ErrStaleEvidence
	}
	if a.SourceHeadSHA != b.SourceHeadSHA ||
		a.SourceTreeSHA != b.SourceTreeSHA ||
		a.DirtyTreeContentDigest != b.DirtyTreeContentDigest ||
		a.EffectiveConfigDigest != b.EffectiveConfigDigest ||
		a.CriteriaVersion != b.CriteriaVersion ||
		a.InputAndDependencyDigest != b.InputAndDependencyDigest {
		return FreshnessStale, ErrStaleEvidence
	}
	return FreshnessFresh, nil
}

func validatePolicyMatchesProjection(m EvidenceManifestV2) error {
	if m.ConfigProjection == nil {
		return ErrInvalidManifest
	}
	c := *m.ConfigProjection
	roles, ok := provenance.G1Roles(c.GovernanceDomain)
	if c.ConfigProjectionVersion != ConfigProjectionVerV1 || m.ConfigProjectionVersion != c.ConfigProjectionVersion ||
		!ok || !slices.Equal(c.AuthorizedVoterRoles, roles) {
		return ErrInvalidManifest
	}
	if c.GovernanceDomain != m.PolicySnapshot.GovernanceDomain || c.PolicyMode != m.PolicySnapshot.PolicyMode ||
		c.RouteMode != m.RouteMode || c.CriteriaVersion != m.Fingerprint.CriteriaVersion ||
		len(c.FrozenSeatBindings) != len(m.PolicySnapshot.FrozenSeatBindings) {
		return ErrInvalidManifest
	}
	for seat, pb := range m.PolicySnapshot.FrozenSeatBindings {
		cb, ok := c.FrozenSeatBindings[seat]
		if !ok || cb != pb {
			return ErrInvalidManifest
		}
	}
	if ComputeEffectiveConfigDigest(c) != m.Fingerprint.EffectiveConfigDigest {
		return ErrInvalidManifest
	}
	return nil
}

func validateAuthorBinding(m EvidenceManifestV2) error {
	a := m.Author
	if strings.TrimSpace(a.OriginSeat) == "" {
		if m.WorkflowContext == provenance.WorkflowFormalGate || m.OfficialPass {
			return ErrInvalidManifest
		}
		return nil
	}
	b, ok := m.PolicySnapshot.FrozenSeatBindings[a.OriginSeat]
	if !ok || strings.TrimSpace(b.ProviderID) == "" || strings.TrimSpace(b.AccountID) == "" ||
		!slices.Contains(a.AuthorProviders, b.ProviderID) ||
		!slices.Contains(a.AuthorAccounts, b.AccountID) ||
		b.TransportKind != a.TransportKind || b.ProviderTrust != a.ProviderTrust {
		return ErrInvalidManifest
	}
	if a.ArtifactHash != m.SummarySHA256 {
		found := false
		for _, artifact := range m.Artifacts {
			if a.ArtifactHash == artifact.SHA256 {
				found = true
				break
			}
		}
		if !found {
			return ErrInvalidManifest
		}
	}
	return nil
}
