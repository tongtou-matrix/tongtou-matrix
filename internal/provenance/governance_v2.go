package provenance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

var (
	ErrInvalidRouteEpochRebind = errors.New("route_epoch must not decrease on rebind")
	ErrRouteEpochMustIncrement = errors.New("route_epoch must increment when transport_kind or provider_trust changes")
)

type AuthorRecordV2 struct {
	OriginSeat         string            `json:"origin_seat"`
	InvocationID       string            `json:"invocation_id"`
	AuthorProviders    []string          `json:"author_providers"`
	ActualModels       []string          `json:"actual_models"`
	AuthorAccounts     []string          `json:"author_accounts"`
	ArtifactHash       string            `json:"artifact_hash"`
	Revision           string            `json:"revision"`
	NestedStatus       NestedModelStatus `json:"nested_model_status"`
	ReachableProviders []string          `json:"reachable_providers"`
	SupervisorDirect   bool              `json:"supervisor_direct_bool"`
	TransportKind      string            `json:"transport_kind"`
	ProviderTrust      string            `json:"provider_trust"`
}

type ReviewVoteV2 struct {
	GovernanceDomain               string            `json:"governance_domain"`
	SeatRole                       string            `json:"seat_role"`
	InvocationID                   string            `json:"invocation_id"`
	SignedInvocationPurpose        string            `json:"signed_invocation_purpose"`
	ProviderID                     string            `json:"provider_id"`
	ModelID                        string            `json:"model_id"`
	ActualModels                   []string          `json:"actual_models"`
	AccountID                      string            `json:"account_id"`
	ProfileID                      string            `json:"profile_id"`
	RouteEpoch                     int64             `json:"route_epoch"`
	TransportKind                  string            `json:"transport_kind"`
	ProviderTrust                  string            `json:"provider_trust"`
	NestedStatus                   NestedModelStatus `json:"nested_model_status"`
	SupervisorDirect               bool              `json:"supervisor_direct_bool"`
	TargetArtifactHash             string            `json:"target_artifact_hash"`
	TargetRevision                 string            `json:"target_revision"`
	TargetEffectiveConfigDigest    string            `json:"target_effective_config_digest"`
	TargetCriteriaVersion          string            `json:"target_criteria_version"`
	TargetInputAndDependencyDigest string            `json:"target_input_and_dependency_digest"`
	Verdict                        string            `json:"verdict"`
	OpenBlockers                   int               `json:"open_blockers"`
	VotePayloadSHA256              string            `json:"vote_payload_sha256"`
	Signature                      string            `json:"signature,omitempty"`
}

type SeatBinding struct {
	ProviderID    string `json:"provider_id"`
	ModelID       string `json:"model_id"`
	AccountID     string `json:"account_id"`
	TransportKind string `json:"transport_kind"`
	ProviderTrust string `json:"provider_trust"`
	ProfileID     string `json:"profile_id"`
	RouteEpoch    int64  `json:"route_epoch"`
}

type BindingProjection struct {
	ProviderID, ModelID, AccountID, ProfileID string
	RouteEpoch                                int64
}

type BindingSubject interface{ bindingProjection() BindingProjection }

func (b SeatBinding) bindingProjection() BindingProjection {
	return BindingProjection{normID(b.ProviderID), normID(b.ModelID), normID(b.AccountID), normID(b.ProfileID), b.RouteEpoch}
}
func (v ReviewVoteV2) bindingProjection() BindingProjection {
	return BindingProjection{normID(v.ProviderID), normID(v.ModelID), normID(v.AccountID), normID(v.ProfileID), v.RouteEpoch}
}
func BindingIdentityProjection(x BindingSubject) BindingProjection {
	if x == nil {
		return BindingProjection{}
	}
	return x.bindingProjection()
}
func ValidateSeatRebindEpoch(prev, next SeatBinding) error {
	if next.RouteEpoch < 0 || next.RouteEpoch < prev.RouteEpoch {
		return ErrInvalidRouteEpochRebind
	}
	if (normID(prev.TransportKind) != normID(next.TransportKind) ||
		normID(prev.ProviderTrust) != normID(next.ProviderTrust)) && next.RouteEpoch <= prev.RouteEpoch {
		return ErrRouteEpochMustIncrement
	}
	return nil
}

type IdentitySubject interface {
	identityFields() ([]string, []string, NestedModelStatus, string, bool, []string)
}

func (r AuthorRecordV2) identityFields() ([]string, []string, NestedModelStatus, string, bool, []string) {
	return r.AuthorProviders, r.AuthorAccounts, r.NestedStatus, r.TransportKind, r.SupervisorDirect, r.ActualModels
}
func (v ReviewVoteV2) identityFields() ([]string, []string, NestedModelStatus, string, bool, []string) {
	return []string{v.ProviderID}, []string{v.AccountID}, v.NestedStatus, v.TransportKind, v.SupervisorDirect, v.ActualModels
}

// IdentityObservable returns true iff all 5 symmetric observability conditions hold.
func IdentityObservable(x IdentitySubject) bool {
	if x == nil {
		return false
	}
	providers, accounts, nested, transport, supervisorDirect, actualModels := x.identityFields()
	if len(providers) == 0 || len(cleanNonEmpty(accounts)) == 0 {
		return false
	}
	for _, p := range providers {
		if np := normID(p); np == "" || np == "unknown" {
			return false
		}
	}
	if normID(transport) == TransportSupervisorDirect && !supervisorDirect {
		return false
	}
	effNested := NestedModelStatus(normID(string(nested)))
	if effNested != NestedObserved && effNested != NestedNone {
		return false
	}
	if effNested == NestedObserved {
		if len(actualModels) == 0 {
			return false
		}
		for _, m := range actualModels {
			if strings.TrimSpace(m) == "" || modelProvider(m) == "unknown" {
				return false
			}
		}
	}
	return true
}

func effectiveProviders(declared, actualModels []string) []string {
	out := cleanNonEmpty(declared)
	for _, m := range actualModels {
		if p := modelProvider(m); p != "unknown" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func seatEffectiveProviders(seat string, declared, actualModels, reachable []string) []string {
	out := effectiveProviders(declared, actualModels)
	nonEmptyModels := cleanNonEmpty(actualModels)
	verifiedConcrete := len(nonEmptyModels) > 0
	for _, m := range nonEmptyModels {
		if modelProvider(m) == "unknown" {
			verifiedConcrete = false
			break
		}
	}
	if !verifiedConcrete {
		for _, p := range DefaultReachableProviders(seat) {
			if np := normID(p); np != "" && !slices.Contains(out, np) {
				out = append(out, np)
			}
		}
		for _, p := range cleanNonEmpty(reachable) {
			if np := normID(p); np != "" && !slices.Contains(out, np) {
				out = append(out, np)
			}
		}
	}
	return out
}

// EligibleReviewer enforces all 6 layer-1 anti-self-review conditions symmetrically.
func EligibleReviewer(rec AuthorRecordV2, rev ReviewVoteV2) bool {
	if !IdentityObservable(rec) || !IdentityObservable(rev) ||
		rec.ProviderTrust != ProviderTrustOfficial || rev.ProviderTrust != ProviderTrustOfficial {
		return false
	}
	origin, revSeat := normID(rec.OriginSeat), normID(rev.SeatRole)
	if origin == "" || revSeat == "" || revSeat == origin {
		return false
	}
	authorProvs := seatEffectiveProviders(origin, rec.AuthorProviders, rec.ActualModels, rec.ReachableProviders)
	revDeclared := []string{rev.ProviderID}
	if p := modelProvider(rev.ModelID); p != "unknown" {
		revDeclared = append(revDeclared, p)
	}
	for _, rp := range seatEffectiveProviders(revSeat, revDeclared, rev.ActualModels, nil) {
		if slices.Contains(authorProvs, rp) {
			return false
		}
	}
	revAcc := normID(rev.AccountID)
	return revAcc != "" && !slices.Contains(cleanNonEmpty(rec.AuthorAccounts), revAcc)
}

type PackContextV2 struct {
	WorkflowContext          string `json:"workflow_context"`
	ArtifactHash             string `json:"artifact_hash"`
	Revision                 string `json:"revision"`
	EffectiveConfigDigest    string `json:"effective_config_digest"`
	CriteriaVersion          string `json:"criteria_version"`
	InputAndDependencyDigest string `json:"input_and_dependency_digest"`
}

func FormalReviewContext(pack PackContextV2, rev ReviewVoteV2) bool {
	return pack.WorkflowContext == WorkflowFormalGate && rev.SignedInvocationPurpose == PurposeFormalGateReview
}

func CanStampIndependent(pack PackContextV2, rec AuthorRecordV2, rev ReviewVoteV2) bool {
	return FormalReviewContext(pack, rev) && EligibleReviewer(rec, rev)
}

type PolicySnapshotV2 struct {
	GovernanceDomain   string                 `json:"governance_domain"`
	PolicyMode         string                 `json:"policy_mode"`
	FrozenSeatBindings map[string]SeatBinding `json:"frozen_seat_bindings"`
	Signature          string                 `json:"signature,omitempty"`
}

func ValidDomainKeys(domain string) ([]string, bool) {
	switch domain {
	case DomainStudio:
		return []string{"agy", "grok", "codex", "claude"}, true
	case DomainWorkspace:
		return []string{"lead", "deputy_a", "deputy_b"}, true
	}
	return nil, false
}
func G1Roles(domain string) ([]string, bool) {
	switch domain {
	case DomainStudio:
		return []string{"grok", "codex"}, true
	case DomainWorkspace:
		return []string{"deputy_a", "deputy_b"}, true
	}
	return nil, false
}
func validBindingKeySpace(snap PolicySnapshotV2) bool {
	allowed, ok := ValidDomainKeys(snap.GovernanceDomain)
	if !ok {
		return false
	}
	for k := range snap.FrozenSeatBindings {
		if !slices.Contains(allowed, k) {
			return false
		}
	}
	return true
}
func AuthorizedVoter(policySnap PolicySnapshotV2, rev ReviewVoteV2, pack PackContextV2) bool {
	g1, ok := G1Roles(policySnap.GovernanceDomain)
	if !ok || !validBindingKeySpace(policySnap) || rev.GovernanceDomain != policySnap.GovernanceDomain || !FormalReviewContext(pack, rev) {
		return false
	}
	seat := normID(rev.SeatRole)
	_, exists := policySnap.FrozenSeatBindings[seat]
	return slices.Contains(g1, seat) && exists
}
func voteActualModelsValid(rev ReviewVoteV2) bool {
	wantProv := normID(rev.ProviderID)
	if NestedModelStatus(normID(string(rev.NestedStatus))) == NestedObserved && len(rev.ActualModels) == 0 {
		return false
	}
	for _, m := range rev.ActualModels {
		if strings.TrimSpace(m) == "" || modelProvider(m) != wantProv {
			return false
		}
	}
	return true
}

func VoteBindingValid(pack PackContextV2, policySnap PolicySnapshotV2, rev ReviewVoteV2) bool {
	if normID(pack.ArtifactHash) == "" || normID(pack.Revision) == "" || normID(pack.EffectiveConfigDigest) == "" ||
		normID(rev.ModelID) == "" || modelProvider(rev.ModelID) != normID(rev.ProviderID) ||
		!voteActualModelsValid(rev) ||
		normID(pack.CriteriaVersion) == "" || normID(pack.InputAndDependencyDigest) == "" ||
		normID(rev.TargetArtifactHash) != normID(pack.ArtifactHash) || normID(rev.TargetRevision) != normID(pack.Revision) ||
		normID(rev.TargetEffectiveConfigDigest) != normID(pack.EffectiveConfigDigest) ||
		normID(rev.TargetCriteriaVersion) != normID(pack.CriteriaVersion) ||
		normID(rev.TargetInputAndDependencyDigest) != normID(pack.InputAndDependencyDigest) ||
		!AuthorizedVoter(policySnap, rev, pack) {
		return false
	}
	bind := policySnap.FrozenSeatBindings[normID(rev.SeatRole)]
	return BindingIdentityProjection(rev) == BindingIdentityProjection(bind) &&
		normID(rev.TransportKind) == normID(bind.TransportKind) &&
		normID(rev.ProviderTrust) == normID(bind.ProviderTrust)
}

type DegradedSeat struct {
	SeatRole string `json:"seat_role"`
	Status   string `json:"status"`
	Reason   string `json:"reason"`
}

type QuorumResult struct {
	QuorumSatisfied     bool              `json:"quorum_satisfied"`
	ReviewSatisfied     bool              `json:"review_satisfied"`
	OfficialPass        bool              `json:"official_pass"`
	CanStampIndependent bool              `json:"can_stamp_independent"`
	AcceptSeats         []string          `json:"accept_seats"`
	RejectSeats         []string          `json:"reject_seats"`
	IneligibleSeats     []string          `json:"ineligible_seats"`
	AbsentSeats         []string          `json:"absent_seats"`
	SeatStatuses        map[string]string `json:"seat_statuses"`
	DegradedSeats       []DegradedSeat    `json:"degraded_seats"`
	SeatHeterogeneity   string            `json:"seat_heterogeneity"`
	BypassedItems       []string          `json:"bypassed_items"`
}

// ComputeVotePayloadSHA256 hashes all normalized signed fields of a vote (excluding VotePayloadSHA256).
func ComputeVotePayloadSHA256(v ReviewVoteV2) string {
	v.SeatRole, v.InvocationID = normID(v.SeatRole), strings.TrimSpace(v.InvocationID)
	v.ProviderID, v.ModelID, v.AccountID, v.ProfileID = normID(v.ProviderID), normID(v.ModelID), normID(v.AccountID), normID(v.ProfileID)
	v.ActualModels = cleanNonEmpty(v.ActualModels)
	slices.Sort(v.ActualModels)
	v.TransportKind, v.NestedStatus = normID(v.TransportKind), NestedModelStatus(normID(string(v.NestedStatus)))
	v.TargetArtifactHash, v.TargetRevision = normID(v.TargetArtifactHash), normID(v.TargetRevision)
	v.TargetEffectiveConfigDigest, v.TargetCriteriaVersion = normID(v.TargetEffectiveConfigDigest), normID(v.TargetCriteriaVersion)
	v.TargetInputAndDependencyDigest, v.Verdict, v.VotePayloadSHA256 = normID(v.TargetInputAndDependencyDigest), strings.TrimSpace(v.Verdict), ""
	v.Signature = ""
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func voteDigestPair(v ReviewVoteV2) (string, string) {
	return normID(v.VotePayloadSHA256), ComputeVotePayloadSHA256(v)
}

// EvaluateQuorum performs the exhaustive 4-way partition over G1 and computes layer-3 quorum.
func EvaluateQuorum(policySnap PolicySnapshotV2, pack PackContextV2, rec AuthorRecordV2, rawVotes []ReviewVoteV2) QuorumResult {
	res := QuorumResult{SeatStatuses: map[string]string{}, SeatHeterogeneity: HeterogeneityUnverified}
	g1, ok := G1Roles(policySnap.GovernanceDomain)
	if !ok || !validBindingKeySpace(policySnap) {
		return res
	}
	acceptProviders := map[string]struct{}{}
	acceptAccounts := map[string]struct{}{}
	acceptEffectiveProviders := map[string]struct{}{}
	strictHeterogeneous := true
	for _, r := range g1 {
		var u []ReviewVoteV2
		for _, v := range rawVotes {
			if normID(v.SeatRole) == r && VoteBindingValid(pack, policySnap, v) {
				u = append(u, v)
			}
		}
		if len(u) == 0 {
			res.AbsentSeats, res.SeatStatuses[r] = append(res.AbsentSeats, r), SeatStatusAbsent
			res.DegradedSeats = append(res.DegradedSeats, DegradedSeat{SeatRole: r, Status: SeatStatusAbsent, Reason: "no valid bound vote"})
			continue
		}
		d0, c0 := voteDigestPair(u[0])
		conflict := d0 == "" || d0 != c0
		for _, item := range u[1:] {
			if di, ci := voteDigestPair(item); di == "" || di != ci || di != d0 || ci != c0 {
				conflict = true
				break
			}
		}
		if conflict {
			res.RejectSeats, res.SeatStatuses[r] = append(res.RejectSeats, r), SeatStatusConflictReject
			continue
		}
		vr := u[0]
		verdict := strings.TrimSpace(vr.Verdict)
		if verdict != VerdictAccept || vr.OpenBlockers != 0 {
			res.RejectSeats, res.SeatStatuses[r] = append(res.RejectSeats, r), SeatStatusRejectOrInvalid
			continue
		}
		if CanStampIndependent(pack, rec, vr) {
			res.AcceptSeats, res.SeatStatuses[r] = append(res.AcceptSeats, r), SeatStatusValidAccept
			acceptProviders[normID(vr.ProviderID)] = struct{}{}
			account := normID(vr.AccountID)
			if _, exists := acceptAccounts[account]; exists {
				strictHeterogeneous = false
			}
			acceptAccounts[account] = struct{}{}
			revDeclared := []string{vr.ProviderID}
			if p := modelProvider(vr.ModelID); p != "unknown" {
				revDeclared = append(revDeclared, p)
			}
			for _, provider := range seatEffectiveProviders(normID(vr.SeatRole), revDeclared, vr.ActualModels, nil) {
				if _, exists := acceptEffectiveProviders[provider]; exists {
					strictHeterogeneous = false
				}
				acceptEffectiveProviders[provider] = struct{}{}
			}
		} else {
			res.IneligibleSeats, res.SeatStatuses[r] = append(res.IneligibleSeats, r), SeatStatusIneligible
			res.DegradedSeats = append(res.DegradedSeats, DegradedSeat{SeatRole: r, Status: SeatStatusIneligible, Reason: ineligibleReason(pack, rec, vr)})
		}
	}
	if len(acceptProviders) >= 2 && strictHeterogeneous {
		res.SeatHeterogeneity = HeterogeneityVerified
	} else if len(res.IneligibleSeats) > 0 {
		res.SeatHeterogeneity = HeterogeneityUnverified
		res.BypassedItems = append(res.BypassedItems, BypassNoHeteroAudit)
	}
	switch normID(policySnap.PolicyMode) {
	case PolicyBalanced:
		res.QuorumSatisfied = len(res.AcceptSeats) >= 1 && len(res.RejectSeats) == 0
	case PolicyStrict:
		res.QuorumSatisfied = len(res.AcceptSeats) >= 2 && len(acceptProviders) >= 2 && strictHeterogeneous &&
			len(res.RejectSeats) == 0 && len(res.AbsentSeats) == 0 && len(res.IneligibleSeats) == 0
	}
	res.ReviewSatisfied, res.OfficialPass = res.QuorumSatisfied, res.QuorumSatisfied
	res.CanStampIndependent = res.QuorumSatisfied && len(res.AcceptSeats) >= 1
	return res
}

func ineligibleReason(pack PackContextV2, rec AuthorRecordV2, rev ReviewVoteV2) string {
	switch {
	case !FormalReviewContext(pack, rev):
		return "non_formal_review_context"
	case !IdentityObservable(rec):
		return "author_identity_unobservable"
	case !IdentityObservable(rev):
		return "reviewer_identity_unobservable"
	case rec.ProviderTrust != ProviderTrustOfficial || rev.ProviderTrust != ProviderTrustOfficial:
		return "non_official_provider_trust"
	case normID(rev.SeatRole) == normID(rec.OriginSeat):
		return "same_origin_seat"
	case slices.Contains(cleanNonEmpty(rec.AuthorAccounts), normID(rev.AccountID)):
		return "account_collision"
	default:
		return "provider_collision"
	}
}

func normID(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
