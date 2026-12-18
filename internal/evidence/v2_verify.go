package evidence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

func ensureTopLevelObject(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return ErrInvalidManifest
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return ErrInvalidManifest
	}
	return nil
}

func scanTopLevelSchemaVer(raw []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return "", ErrInvalidManifest
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return "", ErrInvalidManifest
	}
	var ver string
	found := false
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return "", ErrInvalidManifest
		}
		key, ok := keyTok.(string)
		if !ok {
			return "", ErrInvalidManifest
		}
		if key == "schema_ver" {
			if found {
				return "", ErrUnknownSchemaVersion
			}
			valTok, err := dec.Token()
			if err != nil {
				return "", ErrUnknownSchemaVersion
			}
			s, ok := valTok.(string)
			if !ok {
				return "", ErrUnknownSchemaVersion
			}
			ver, found = s, true
			continue
		}
		if err := walkJSON(dec); err != nil {
			return "", ErrInvalidManifest
		}
	}
	if _, err := dec.Token(); err != nil {
		return "", ErrInvalidManifest
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", ErrInvalidManifest
	}
	if !found || (ver != SchemaVerV1 && ver != SchemaVerV2) {
		return "", ErrUnknownSchemaVersion
	}
	return ver, nil
}

// RecomputedVerdictV2 holds the zero-trust verdict recomputed solely from signed raw facts.
type RecomputedVerdictV2 struct {
	IntegrityOK         bool
	ReviewSatisfied     bool
	OfficialPass        bool
	CanStampIndependent bool
	SeatHeterogeneity   string
	BypassedItems       []string
	DegradedSeats       []provenance.DegradedSeat
}

// RecomputeVerdictV2 derives all verdict booleans and markers strictly from signed facts.
func RecomputeVerdictV2(m EvidenceManifestV2) RecomputedVerdictV2 {
	packCtx := provenance.PackContextV2{
		WorkflowContext:          m.WorkflowContext,
		ArtifactHash:             m.Author.ArtifactHash,
		Revision:                 m.Author.Revision,
		EffectiveConfigDigest:    m.Fingerprint.EffectiveConfigDigest,
		CriteriaVersion:          m.Fingerprint.CriteriaVersion,
		InputAndDependencyDigest: m.Fingerprint.InputAndDependencyDigest,
	}
	q := provenance.EvaluateQuorum(m.PolicySnapshot, packCtx, m.Author, m.ReviewTickets)
	out := RecomputedVerdictV2{
		IntegrityOK:         true,
		ReviewSatisfied:     q.ReviewSatisfied,
		OfficialPass:        q.OfficialPass,
		CanStampIndependent: q.CanStampIndependent,
		SeatHeterogeneity:   q.SeatHeterogeneity,
		BypassedItems:       append([]string(nil), q.BypassedItems...),
		DegradedSeats:       append([]provenance.DegradedSeat(nil), q.DegradedSeats...),
	}
	if m.RouteMode == "fast" || strings.EqualFold(strings.TrimSpace(m.PolicyMode), provenance.PolicyFast) {
		out.ReviewSatisfied = false
		out.OfficialPass = false
		out.CanStampIndependent = false
		if !slices.Contains(out.BypassedItems, BypassNoIndependentAudit) {
			out.BypassedItems = append(out.BypassedItems, BypassNoIndependentAudit)
		}
	}
	if m.WorkflowContext != provenance.WorkflowFormalGate {
		out.ReviewSatisfied = false
		out.OfficialPass = false
		out.CanStampIndependent = false
	}
	if m.CostUnknown && m.BillingMode == BillingAPIMicroUSD {
		out.OfficialPass = false
	}
	slices.Sort(out.BypassedItems)
	return out
}

// ValidateManifestV2Semantics verifies structural invariants of a v2 manifest.
func ValidateManifestV2Semantics(m EvidenceManifestV2) error {
	if m.SchemaVer != SchemaVerV2 || ValidPackID(m.PackID) != nil || strings.TrimSpace(m.ObjectID) == "" ||
		m.Tier != TierSubItem || m.ConfigProjectionVersion != ConfigProjectionVerV1 ||
		m.ProofBoundary != CanonicalProofBoundaryV2 || m.AuditChainStatusSource != AuditChainStatusSource ||
		len(m.RollbackSHA256) != 64 || len(m.SummarySHA256) != 64 {
		return ErrInvalidManifest
	}
	switch m.RouteMode {
	case "auto", "fast", "review":
	default:
		return ErrInvalidManifest
	}
	switch m.PolicyMode {
	case provenance.PolicyFast, provenance.PolicyBalanced, provenance.PolicyStrict:
	default:
		return ErrInvalidManifest
	}
	if m.PolicySnapshot.PolicyMode != m.PolicyMode {
		return ErrInvalidManifest
	}
	if _, ok := provenance.ValidDomainKeys(m.PolicySnapshot.GovernanceDomain); !ok {
		return ErrInvalidManifest
	}
	switch m.WorkflowContext {
	case provenance.WorkflowFormalGate, provenance.WorkflowQAConsultation:
	default:
		return ErrInvalidManifest
	}
	switch m.BillingMode {
	case BillingZeroLocal, BillingSubscriptionQuota, BillingAPIMicroUSD:
	default:
		return ErrInvalidManifest
	}
	if strings.TrimSpace(m.Fingerprint.SourceHeadSHA) == "" ||
		strings.TrimSpace(m.Fingerprint.SourceTreeSHA) == "" ||
		strings.TrimSpace(m.Fingerprint.EffectiveConfigDigest) == "" ||
		strings.TrimSpace(m.Fingerprint.CriteriaVersion) == "" ||
		strings.TrimSpace(m.Fingerprint.InputAndDependencyDigest) == "" {
		return ErrInvalidManifest
	}
	for _, t := range m.ReviewTickets {
		if strings.TrimSpace(t.VotePayloadSHA256) == "" ||
			!strings.EqualFold(strings.TrimSpace(t.VotePayloadSHA256), provenance.ComputeVotePayloadSHA256(t)) {
			return ErrTamperedOrInconsistentVerdict
		}
	}
	if err := validatePolicyMatchesProjection(m); err != nil {
		return err
	}
	if err := validateAuthorBinding(m); err != nil {
		return err
	}
	return validateArtifacts(m.Artifacts)
}

// BuildPackV2 constructs an immutable schema_ver="v2" evidence pack with recomputed verdicts.
func BuildPackV2(in PackInputV2) (string, EvidenceManifestV2, error) {
	if err := ValidPackID(in.PackID); err != nil {
		return "", EvidenceManifestV2{}, err
	}
	files, artifacts, rollbackSHA, summarySHA, err := preparePackFiles(in.Rollback, in.Summary, in.Attachments)
	if err != nil {
		return "", EvidenceManifestV2{}, err
	}
	tier := in.Tier
	if tier == "" {
		tier = TierSubItem
	}
	fp := in.Fingerprint
	if in.ConfigProjection == nil {
		return "", EvidenceManifestV2{}, ErrInvalidManifest
	}
	cfgCopy := *in.ConfigProjection
	digest := ComputeEffectiveConfigDigest(cfgCopy)
	if fp.EffectiveConfigDigest == "" {
		fp.EffectiveConfigDigest = digest
	} else if fp.EffectiveConfigDigest != digest {
		return "", EvidenceManifestV2{}, ErrInvalidManifest
	}
	tickets := make([]provenance.ReviewVoteV2, len(in.ReviewTickets))
	for i, t := range in.ReviewTickets {
		if strings.TrimSpace(t.VotePayloadSHA256) == "" {
			t.VotePayloadSHA256 = provenance.ComputeVotePayloadSHA256(t)
		}
		tickets[i] = t
	}
	m := EvidenceManifestV2{
		SchemaVer:               SchemaVerV2,
		PackID:                  in.PackID,
		ObjectID:                in.ObjectID,
		ParentID:                in.ParentID,
		Tier:                    tier,
		WorkflowContext:         in.WorkflowContext,
		RouteMode:               in.RouteMode,
		PolicyMode:              in.PolicyMode,
		BillingMode:             in.BillingMode,
		CostUnknown:             in.CostUnknown,
		ConfigProjectionVersion: ConfigProjectionVerV1,
		ConfigProjection:        &cfgCopy,
		Fingerprint:             fp,
		PolicySnapshot:          in.PolicySnapshot,
		Author:                  in.Author,
		ReviewTickets:           tickets,
		ExportedAuditChainValid: in.ExportedAuditChainValid,
		AuditChainStatusSource:  AuditChainStatusSource,
		ProofBoundary:           CanonicalProofBoundaryV2,
		RollbackSHA256:          rollbackSHA,
		SummarySHA256:           summarySHA,
		Artifacts:               artifacts,
		ProviderEgress:          append([]ProviderEgressMeta(nil), in.ProviderEgress...),
	}
	recomputed := RecomputeVerdictV2(m)
	fixedPub, fixedErr := trustedEvidencePublicKey()
	signedByFixedAnchor := len(in.PinnedOfficialPubKey) == ed25519.PublicKeySize &&
		len(in.ManifestSigningKey) == ed25519.PrivateKeySize &&
		fixedErr == nil && len(fixedPub) == ed25519.PublicKeySize && bytes.Equal(fixedPub, in.PinnedOfficialPubKey) &&
		bytes.Equal(ed25519.PrivateKey(in.ManifestSigningKey).Public().(ed25519.PublicKey), in.PinnedOfficialPubKey) &&
		verifyPolicyAndVotes(m, in.PinnedOfficialPubKey) == nil
	if !signedByFixedAnchor {
		recomputed.OfficialPass, recomputed.CanStampIndependent = false, false
	}
	m.IntegrityOK = recomputed.IntegrityOK
	m.ReviewSatisfied = recomputed.ReviewSatisfied
	m.OfficialPass = recomputed.OfficialPass
	m.CanStampIndependent = recomputed.CanStampIndependent
	m.SeatHeterogeneity = recomputed.SeatHeterogeneity
	m.BypassedItems = recomputed.BypassedItems
	m.DegradedSeats = recomputed.DegradedSeats
	if err := ValidateManifestV2Semantics(m); err != nil {
		return "", EvidenceManifestV2{}, err
	}
	if signedByFixedAnchor {
		if err := SignManifestV2(&m, ed25519.PrivateKey(in.ManifestSigningKey)); err != nil {
			return "", EvidenceManifestV2{}, err
		}
	}
	canonical, err := manifestContentBytes(m)
	if err != nil {
		return "", EvidenceManifestV2{}, err
	}
	m.ManifestContentSHA256 = hashBytes(append(canonical, '\n'))
	manifest, err := finalizeManifestBytes(m)
	if err != nil {
		return "", EvidenceManifestV2{}, err
	}
	files["manifest.json"] = manifest
	path, err := writeImmutablePack(in.StateDir, in.PackID, files)
	if err != nil {
		return "", EvidenceManifestV2{}, err
	}
	return path, m, nil
}

func verifyManifestV2(path string, dir packDir, manifestBytes []byte, pinnedOfficialPubKey ed25519.PublicKey) (VerifyResult, error) {
	var out VerifyResult
	d := json.NewDecoder(bytes.NewReader(manifestBytes))
	d.DisallowUnknownFields()
	var m EvidenceManifestV2
	if err := d.Decode(&m); err != nil {
		if strings.Contains(err.Error(), "unknown field") {
			return out, fmt.Errorf("%w: %v", ErrUnknownField, err)
		}
		return out, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return out, ErrInvalidManifest
	}
	if m.PackID != filepath.Base(path) {
		return out, ErrInvalidManifest
	}
	self := m.ManifestContentSHA256
	canonical, err := manifestContentBytes(m)
	if err != nil {
		return out, err
	}
	if hashBytes(append(canonical, '\n')) != self {
		return out, ErrInvalidManifest
	}
	if err := ValidateManifestV2Semantics(m); err != nil {
		return out, err
	}
	if err := verifyPackFiles(dir, manifestBytes, m.RollbackSHA256, m.SummarySHA256, m.Artifacts); err != nil {
		return out, err
	}
	recomputed := RecomputeVerdictV2(m)
	if m.Signature != "" && !canonicalSignatureHex(m.Signature) {
		return out, ErrUntrustedV2Signature
	}
	if err := verifyV2Signatures(m, pinnedOfficialPubKey); err != nil {
		recomputed.OfficialPass, recomputed.CanStampIndependent = false, false
		if m.OfficialPass || m.CanStampIndependent || m.Signature != "" {
			return out, err
		}
	}
	if !verdictsMatch(m, recomputed) {
		return out, ErrTamperedOrInconsistentVerdict
	}
	mCopy := m
	out = VerifyResult{
		SchemaVer:           SchemaVerV2,
		IntegrityOK:         recomputed.IntegrityOK,
		ReviewSatisfied:     recomputed.ReviewSatisfied,
		OfficialPass:        recomputed.OfficialPass,
		CanStampIndependent: recomputed.CanStampIndependent,
		BillingMode:         m.BillingMode,
		CostUnknown:         m.CostUnknown,
		SeatHeterogeneity:   recomputed.SeatHeterogeneity,
		BypassedItems:       recomputed.BypassedItems,
		DegradedSeats:       recomputed.DegradedSeats,
		ManifestV2:          &mCopy,
		Manifest: EvidenceManifest{
			SchemaVer:               SchemaVerV2,
			PackID:                  m.PackID,
			RouteMode:               m.RouteMode,
			ReviewOutcome:           deriveV2ReviewOutcome(m, recomputed),
			ExportedAuditChainValid: m.ExportedAuditChainValid,
			AuditChainStatusSource:  m.AuditChainStatusSource,
			ProofBoundary:           m.ProofBoundary,
			RollbackSHA256:          m.RollbackSHA256,
			SummarySHA256:           m.SummarySHA256,
			Artifacts:               m.Artifacts,
			ManifestContentSHA256:   m.ManifestContentSHA256,
		},
	}
	return out, nil
}

func verdictsMatch(m EvidenceManifestV2, r RecomputedVerdictV2) bool {
	if m.IntegrityOK != r.IntegrityOK ||
		m.ReviewSatisfied != r.ReviewSatisfied ||
		m.OfficialPass != r.OfficialPass ||
		m.CanStampIndependent != r.CanStampIndependent ||
		m.SeatHeterogeneity != r.SeatHeterogeneity {
		return false
	}
	claimedBypass := append([]string(nil), m.BypassedItems...)
	slices.Sort(claimedBypass)
	if !slices.Equal(claimedBypass, r.BypassedItems) {
		return false
	}
	if !slices.Equal(m.DegradedSeats, r.DegradedSeats) {
		return false
	}
	return true
}

func deriveV2ReviewOutcome(m EvidenceManifestV2, r RecomputedVerdictV2) ReviewOutcome {
	if m.RouteMode == "fast" {
		return OutcomeSingleSeat
	}
	if r.OfficialPass && r.ReviewSatisfied {
		return OutcomeIndependentPass
	}
	return OutcomeDissentUnresolved
}
