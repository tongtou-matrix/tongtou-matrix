package evidence

import (
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

// BuildOperationalPackV2 records an uncredentialed local workflow as a v2
// evidence pack. It preserves observed seats while leaving official trust
// claims to the signed BuildPackV2 path.
func BuildOperationalPackV2(in PackInput) (string, EvidenceManifestV2, error) {
	mode := provenance.PolicyBalanced
	if in.RouteMode == "fast" {
		mode = provenance.PolicyFast
	}
	roles, _ := provenance.G1Roles(provenance.DomainStudio)
	reviewers := append([]provenance.Reviewer(nil), in.Reviewers...)
	if len(reviewers) == 0 && strings.TrimSpace(in.Reviewer.Seat) != "" {
		reviewers = append(reviewers, in.Reviewer)
	}
	bindings := map[string]provenance.SeatBinding{}
	if seat := strings.TrimSpace(in.Author.OriginSeat); seat != "" {
		bindings[seat] = provenance.SeatBinding{ProviderID: firstString(in.Author.AuthorProviders), AccountID: firstString(in.Author.AuthorAccounts), TransportKind: in.Author.TransportKind, ProviderTrust: in.Author.ProviderTrust}
	}
	for _, r := range reviewers {
		if r.Seat != "" {
			bindings[r.Seat] = provenance.SeatBinding{ProviderID: r.Provider, AccountID: r.Account, TransportKind: r.TransportKind, ProviderTrust: r.ProviderTrust}
		}
	}
	cfg := ConfigProjectionV1{ConfigProjectionVersion: ConfigProjectionVerV1, GovernanceDomain: provenance.DomainStudio, PolicyMode: mode, RouteMode: in.RouteMode, CriteriaVersion: "operational-v2", FrozenSeatBindings: bindings, AuthorizedVoterRoles: roles}
	fp := ProvenanceFingerprint{SourceHeadSHA: "local", SourceTreeSHA: "local", DirtyTreeContentDigest: "local", EffectiveConfigDigest: ComputeEffectiveConfigDigest(cfg), CriteriaVersion: cfg.CriteriaVersion, InputAndDependencyDigest: hashBytes([]byte(in.Summary))}
	_, _, _, summarySHA, err := preparePackFiles(in.Rollback, in.Summary, in.Attachments)
	if err != nil {
		return "", EvidenceManifestV2{}, err
	}
	author := provenance.AuthorRecordV2{OriginSeat: in.Author.OriginSeat, InvocationID: in.Author.InvocationID, AuthorProviders: in.Author.AuthorProviders, ActualModels: in.Author.ActualModels, AuthorAccounts: in.Author.AuthorAccounts, ArtifactHash: summarySHA, Revision: in.Author.Revision, NestedStatus: in.Author.NestedStatus, TransportKind: in.Author.TransportKind, ProviderTrust: in.Author.ProviderTrust}
	policy := provenance.PolicySnapshotV2{GovernanceDomain: provenance.DomainStudio, PolicyMode: mode, FrozenSeatBindings: bindings}
	return BuildPackV2(PackInputV2{StateDir: in.StateDir, PackID: in.PackID, ObjectID: in.PackID, Tier: TierSubItem, WorkflowContext: provenance.WorkflowQAConsultation, RouteMode: in.RouteMode, PolicyMode: mode, BillingMode: BillingZeroLocal, ConfigProjection: &cfg, Fingerprint: fp, PolicySnapshot: policy, Author: author, Rollback: in.Rollback, Summary: in.Summary, Attachments: in.Attachments, ExportedAuditChainValid: in.ExportedAuditChainValid})
}

func firstString(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return items[0]
}
