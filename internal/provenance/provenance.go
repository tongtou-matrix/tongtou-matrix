package provenance

import (
	"fmt"
	"slices"
	"strings"
)

// NestedModelStatus records whether nested sub-calls were cryptographically/structurally observed.
type NestedModelStatus string

const (
	NestedObserved NestedModelStatus = "observed"
	NestedNone     NestedModelStatus = "none"
	NestedUnknown  NestedModelStatus = "unknown"
)

const (
	ProviderTrustOfficial        = "official"
	ProviderTrustUnverifiedRelay = "unverified_relay"
	RemoteOwnershipUnverified    = "unverified"
	DomainStudio                 = "studio"
	DomainWorkspace              = "workspace"
	WorkflowFormalGate           = "formal_gate"
	WorkflowQAConsultation       = "qa_consultation"
	PurposeFormalGateReview      = "formal_gate_review"
	PurposeQAConsultation        = "qa_consultation"
	PolicyFast                   = "fast"
	PolicyBalanced               = "balanced"
	PolicyStrict                 = "strict"
	TransportSupervisorDirect    = "supervisor_direct"
	VerdictAccept                = "accept"
	VerdictRevise                = "revise"
	VerdictBlock                 = "block"
	SeatStatusValidAccept        = "SEAT_VALID_ACCEPT"
	SeatStatusRejectOrInvalid    = "SEAT_REJECT_OR_INVALID"
	SeatStatusConflictReject     = "SEAT_CONFLICT_REJECT"
	SeatStatusIneligible         = "SEAT_INELIGIBLE"
	SeatStatusAbsent             = "SEAT_ABSENT"
	HeterogeneityVerified        = "HETEROGENEOUS_VERIFIED"
	HeterogeneityUnverified      = "HOMOGENEOUS_OR_UNVERIFIED"
	BypassNoHeteroAudit          = "NO_HETEROGENEOUS_AUDIT"
)

// Record captures immutable authorship metadata for an artifact (NM-G03).
type Record struct {
	ArtifactID             string
	Revision               string
	OriginSeat             string
	InvocationID           string
	AuthorProviders        []string
	ActualModels           []string
	AuthorAccounts         []string
	NestedStatus           NestedModelStatus
	ReachableProviders     []string
	SupervisorDirect       bool
	TransportKind          string
	AuthBinding            string
	ProviderTrust          string
	RemoteAccountOwnership string
}

// Reviewer identifies a seat casting an independent review vote.
type Reviewer struct {
	Seat               string
	Provider           string
	Account            string
	TransportKind      string
	AuthBinding        string
	ProviderTrust      string
	ActualModels       []string          `json:"ActualModels,omitempty"`
	NestedStatus       NestedModelStatus `json:"NestedStatus,omitempty"`
	ReachableProviders []string          `json:"ReachableProviders,omitempty"`
	SupervisorDirect   bool              `json:"SupervisorDirect,omitempty"`
}

// Verdict represents the kernel anti-self-review decision.
type Verdict struct {
	Allowed             bool
	CanStampIndependent bool
	Reason              string
	EffectiveProviders  []string
}

// DefaultReachableProviders returns the conservative provider upper bound for seats with built-in nested channels.
func DefaultReachableProviders(originSeat string) []string {
	s := strings.ToLower(strings.TrimSpace(originSeat))
	s = strings.TrimPrefix(s, "cli:")
	switch s {
	case "agy":
		return []string{"google", "anthropic"}
	case "agy-claude", "claude":
		return []string{"anthropic"}
	case "grok":
		return []string{"xai"}
	case "codex":
		return []string{"openai"}
	default:
		return nil
	}
}

func cleanNonEmpty(items []string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		norm := strings.ToLower(strings.TrimSpace(s))
		if norm != "" && !slices.Contains(out, norm) {
			out = append(out, norm)
		}
	}
	return out
}

// EvaluateReviewer enforces fail-closed NM-G03 anti-self-review rules.
func EvaluateReviewer(rec Record, rev Reviewer) Verdict {
	if rec.ProviderTrust == ProviderTrustUnverifiedRelay && rec.NestedStatus != NestedUnknown {
		return Verdict{Reason: "REJECT_RELAY_NESTED_STATUS"}
	}
	if rec.ProviderTrust != ProviderTrustOfficial {
		return Verdict{Reason: "REJECT_UNVERIFIED_PROVIDER_TRUST"}
	}
	if rev.ProviderTrust != ProviderTrustOfficial {
		return Verdict{Reason: "REJECT_UNVERIFIED_RELAY_REVIEWER"}
	}
	if rec.RemoteAccountOwnership != "verified_owner" && rec.RemoteAccountOwnership != "official_direct" {
		return Verdict{Reason: "REJECT_UNVERIFIED_REMOTE_ACCOUNT"}
	}
	origin := strings.TrimSpace(rec.OriginSeat)
	authors := cleanNonEmpty(rec.AuthorProviders)
	accounts := cleanNonEmpty(rec.AuthorAccounts)
	if strings.TrimSpace(rec.ArtifactID) == "" || origin == "" || len(authors) == 0 || len(accounts) == 0 {
		return Verdict{Allowed: false, CanStampIndependent: false, Reason: "REJECT_INCOMPLETE_PROVENANCE"}
	}
	if slices.Contains(authors, "unknown") {
		return Verdict{Reason: "REJECT_UNKNOWN_AUTHOR_PROVIDER"}
	}
	nestedStatus := rec.NestedStatus
	if strings.EqualFold(strings.TrimSpace(rec.TransportKind), "supervisor_direct") && !rec.SupervisorDirect {
		nestedStatus = NestedUnknown
	}
	switch nestedStatus {
	case NestedObserved, NestedNone, NestedUnknown:
	default:
		return Verdict{Allowed: false, CanStampIndependent: false, Reason: "REJECT_INVALID_NESTED_STATUS"}
	}

	revSeat := strings.TrimSpace(rev.Seat)
	revProv := strings.ToLower(strings.TrimSpace(rev.Provider))
	revAcc := strings.TrimSpace(rev.Account)
	if revSeat == "" || revProv == "" || revAcc == "" {
		return Verdict{Allowed: false, CanStampIndependent: false, Reason: "REJECT_INCOMPLETE_REVIEWER"}
	}
	if revProv == "unknown" {
		return Verdict{Reason: "REJECT_UNKNOWN_REVIEWER_PROVIDER"}
	}
	if nestedStatus == NestedObserved {
		for _, model := range rec.ActualModels {
			if strings.TrimSpace(model) == "" || modelProvider(model) == "unknown" {
				return Verdict{Reason: "REJECT_UNKNOWN_ACTUAL_MODEL"}
			}
		}
		if len(rec.ActualModels) == 0 {
			return Verdict{Reason: "REJECT_UNOBSERVED_ACTUAL_MODELS"}
		}
	} else {
		for _, model := range rec.ActualModels {
			if strings.TrimSpace(model) == "" || modelProvider(model) == "unknown" {
				return Verdict{Reason: "REJECT_UNKNOWN_ACTUAL_MODEL"}
			}
		}
	}

	revNested := rev.NestedStatus
	if strings.EqualFold(strings.TrimSpace(rev.TransportKind), "supervisor_direct") && !rev.SupervisorDirect {
		revNested = NestedUnknown
	}
	switch revNested {
	case "", NestedObserved, NestedNone, NestedUnknown:
	default:
		return Verdict{Allowed: false, CanStampIndependent: false, Reason: "REJECT_INVALID_REVIEWER_NESTED_STATUS"}
	}
	if revNested == NestedObserved && len(rev.ActualModels) == 0 {
		return Verdict{Reason: "REJECT_UNOBSERVED_REVIEWER_ACTUAL_MODELS"}
	}
	for _, model := range rev.ActualModels {
		if strings.TrimSpace(model) == "" || modelProvider(model) == "unknown" {
			return Verdict{Reason: "REJECT_UNKNOWN_REVIEWER_ACTUAL_MODEL"}
		}
	}

	eff := append([]string(nil), authors...)
	addUnique := func(s string) {
		norm := strings.ToLower(strings.TrimSpace(s))
		if norm != "" && !slices.Contains(eff, norm) {
			eff = append(eff, norm)
		}
	}

	knownOrigin := true
	if nestedStatus == NestedUnknown || len(rec.ActualModels) == 0 {
		defaults := DefaultReachableProviders(origin)
		if nestedStatus == NestedUnknown && len(defaults) == 0 {
			knownOrigin = false
		}
		for _, p := range defaults {
			addUnique(p)
		}
		for _, p := range rec.ReachableProviders {
			addUnique(p)
		}
	}
	for _, model := range rec.ActualModels {
		addUnique(modelProvider(model))
	}

	revEff := []string{revProv}
	addRevUnique := func(s string) {
		norm := strings.ToLower(strings.TrimSpace(s))
		if norm != "" && !slices.Contains(revEff, norm) {
			revEff = append(revEff, norm)
		}
	}
	if revNested == NestedUnknown || len(rev.ActualModels) == 0 {
		for _, p := range DefaultReachableProviders(revSeat) {
			addRevUnique(p)
		}
		for _, p := range rev.ReachableProviders {
			addRevUnique(p)
		}
	}
	for _, model := range rev.ActualModels {
		addRevUnique(modelProvider(model))
	}

	if strings.EqualFold(revSeat, origin) {
		return Verdict{Allowed: false, CanStampIndependent: false, Reason: "REJECT_SAME_ORIGIN_SEAT", EffectiveProviders: eff}
	}
	for _, rp := range revEff {
		if slices.Contains(eff, rp) {
			return Verdict{
				Allowed:             false,
				CanStampIndependent: false,
				Reason:              fmt.Sprintf("REJECT_PROVIDER_COLLISION:%s", rp),
				EffectiveProviders:  eff,
			}
		}
	}
	for _, a := range accounts {
		if strings.EqualFold(a, revAcc) {
			return Verdict{Allowed: false, CanStampIndependent: false, Reason: "REJECT_ACCOUNT_COLLISION", EffectiveProviders: eff}
		}
	}

	if nestedStatus == NestedUnknown || revNested == NestedUnknown {
		reason := "ALLOW_CONSERVATIVE_BUT_NESTED_MODEL_UNKNOWN_NO_INDEPENDENT_STAMP"
		if nestedStatus == NestedUnknown && !knownOrigin {
			reason = "ALLOW_UNKNOWN_ORIGIN_NO_INDEPENDENT_STAMP"
		}
		return Verdict{
			Allowed:             true,
			CanStampIndependent: false,
			Reason:              reason,
			EffectiveProviders:  eff,
		}
	}
	return Verdict{
		Allowed:             true,
		CanStampIndependent: true,
		Reason:              "ALLOW_INDEPENDENT_VERIFIED",
		EffectiveProviders:  eff,
	}
}

// ModelProvider maps a model identifier to its canonical provider name or "unknown".
func ModelProvider(model string) string {
	return modelProvider(model)
}

func modelProvider(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "claude"), hasAnthropicTierAlias(m):
		return "anthropic"
	case strings.Contains(m, "gemini"):
		return "google"
	case strings.Contains(m, "grok"):
		return "xai"
	case strings.Contains(m, "deepseek"):
		return "deepseek"
	case strings.Contains(m, "qwen"):
		return "qwen"
	case strings.Contains(m, "gpt"), strings.Contains(m, "codex"), hasOpenAIReasoningToken(m):
		return "openai"
	case strings.Contains(m, "glm"):
		return "glm"
	case strings.Contains(m, "kimi"), strings.Contains(m, "moonshot"):
		return "kimi"
	case strings.Contains(m, "minimax"):
		return "minimax"
	case strings.Contains(m, "doubao"):
		return "doubao"
	default:
		return "unknown"
	}
}

func hasAnthropicTierAlias(model string) bool {
	return model == "sonnet" || model == "opus" || model == "haiku" ||
		strings.HasPrefix(model, "sonnet-") || strings.HasPrefix(model, "opus-") || strings.HasPrefix(model, "haiku-")
}

func hasOpenAIReasoningToken(model string) bool {
	for _, token := range strings.FieldsFunc(model, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	}) {
		if token == "o1" || token == "o3" || token == "o4" {
			return true
		}
	}
	return false
}
