package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

func digestHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// makeDemoPack creates a fresh, signed test-tier pack using only synthetic facts.
func makeDemoPack(root string) (string, func(), error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	keyHex, keySHA := hex.EncodeToString(pub), digestHex(pub)
	anchor := evidence.TrustAnchor{
		SchemaVer: "v1", TaskID: "offline-demo", OwnerPubKeyHex: keyHex,
		OwnerPubKeySHA256: keySHA, CapabilityPubKeyHex: keyHex,
		CapabilityPubKeySHA256: keySHA, KeyTier: "DEV_TEST_ONLY_NON_PRODUCTION",
		OSIsolationStatus: "ephemeral_test", IssuedAtUTC: time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.Marshal(anchor)
	if err != nil {
		return "", nil, err
	}
	anchorPath := filepath.Join(root, "anchor.json")
	if err := os.WriteFile(anchorPath, raw, 0600); err != nil {
		return "", nil, err
	}
	oldPath, oldSHA := evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256
	evidence.PinnedTrustAnchorPath = anchorPath
	evidence.PinnedTrustAnchorSHA256 = digestHex(raw)
	restore := func() { evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256 = oldPath, oldSHA }

	bindings := map[string]provenance.SeatBinding{
		"agy":   {ProviderID: "google", ModelID: "gemini-demo", AccountID: "demo-1", TransportKind: "official_cli", ProviderTrust: provenance.ProviderTrustOfficial, ProfileID: "p1", RouteEpoch: 1},
		"grok":  {ProviderID: "xai", ModelID: "grok-demo", AccountID: "demo-2", TransportKind: "official_cli", ProviderTrust: provenance.ProviderTrustOfficial, ProfileID: "p2", RouteEpoch: 2},
		"codex": {ProviderID: "openai", ModelID: "gpt-demo", AccountID: "demo-3", TransportKind: "official_cli", ProviderTrust: provenance.ProviderTrustOfficial, ProfileID: "prof-codex", RouteEpoch: 3},
	}
	cfg := evidence.ConfigProjectionV1{ConfigProjectionVersion: evidence.ConfigProjectionVerV1,
		GovernanceDomain: provenance.DomainStudio, PolicyMode: provenance.PolicyStrict,
		RouteMode: "review", CriteriaVersion: "demo-v1", FrozenSeatBindings: bindings,
		AuthorizedVoterRoles: []string{"grok", "codex"}, QuorumRule: "strict_2_distinct_providers",
		RiskTier: "R1", SensitivePathRulesDigest: "demo", BudgetCapMicroUSD: 1,
		QuotaWindowPolicy: "demo", EgressGrantScopeDigest: "demo", SandboxProfileDigest: "demo"}
	fp := evidence.ProvenanceFingerprint{SourceHeadSHA: "synthetic", SourceTreeSHA: "synthetic",
		DirtyTreeContentDigest: "clean", EffectiveConfigDigest: evidence.ComputeEffectiveConfigDigest(cfg),
		CriteriaVersion: cfg.CriteriaVersion, InputAndDependencyDigest: "synthetic"}
	author := provenance.AuthorRecordV2{OriginSeat: "agy", InvocationID: "demo-author",
		AuthorProviders: []string{"google"}, ActualModels: []string{"gemini-demo"},
		AuthorAccounts: []string{"demo-1"}, ArtifactHash: digestHex([]byte("objective: verified\n")),
		Revision: "demo-1", NestedStatus: provenance.NestedObserved, SupervisorDirect: true,
		TransportKind: "official_cli", ProviderTrust: provenance.ProviderTrustOfficial}
	votes := make([]provenance.ReviewVoteV2, 0, 2)
	for _, seat := range []string{"grok", "codex"} {
		b := bindings[seat]
		v := provenance.ReviewVoteV2{GovernanceDomain: provenance.DomainStudio, SeatRole: seat,
			InvocationID: "demo-" + seat, SignedInvocationPurpose: provenance.PurposeFormalGateReview,
			ProviderID: b.ProviderID, ModelID: b.ModelID, AccountID: b.AccountID,
			ProfileID: b.ProfileID, RouteEpoch: b.RouteEpoch, TransportKind: b.TransportKind,
			ProviderTrust: b.ProviderTrust, NestedStatus: provenance.NestedNone,
			TargetArtifactHash: author.ArtifactHash, TargetRevision: author.Revision,
			TargetEffectiveConfigDigest:    fp.EffectiveConfigDigest,
			TargetCriteriaVersion:          fp.CriteriaVersion,
			TargetInputAndDependencyDigest: fp.InputAndDependencyDigest,
			Verdict:                        provenance.VerdictAccept}
		v.VotePayloadSHA256 = provenance.ComputeVotePayloadSHA256(v)
		if err := evidence.SignVoteV2(&v, priv); err != nil {
			restore()
			return "", nil, fmt.Errorf("sign vote: %w", err)
		}
		votes = append(votes, v)
	}
	policy := provenance.PolicySnapshotV2{GovernanceDomain: provenance.DomainStudio,
		PolicyMode: provenance.PolicyStrict, FrozenSeatBindings: bindings}
	if err := evidence.SignPolicyV2(&policy, priv); err != nil {
		restore()
		return "", nil, fmt.Errorf("sign policy: %w", err)
	}
	in := evidence.PackInputV2{StateDir: root, PackID: "offline-demo", ObjectID: "synthetic-item",
		ParentID: "synthetic-parent", Tier: evidence.TierSubItem,
		WorkflowContext: provenance.WorkflowFormalGate, RouteMode: "review",
		PolicyMode: provenance.PolicyStrict, BillingMode: evidence.BillingZeroLocal,
		ConfigProjection: &cfg, Fingerprint: fp, PolicySnapshot: policy,
		Author: author, ReviewTickets: votes, ExportedAuditChainValid: true,
		Rollback: map[string]string{"action": "none"}, Summary: "objective: v2 strict independent review\n",
		Attachments:          map[string][]byte{"report.txt": []byte("objective: verified\n")},
		PinnedOfficialPubKey: pub, ManifestSigningKey: priv}
	path, _, err := evidence.BuildPackV2(in)
	if err != nil {
		restore()
		return "", nil, fmt.Errorf("build pack: %w", err)
	}
	return path, restore, nil
}

// checkDemoQuorum evaluates the complete strict three-seat decision on the
// signed synthetic facts, then changes both reviewers to the author's vendor.
func checkDemoQuorum(raw []byte) error {
	var m evidence.EvidenceManifestV2
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	pack := provenance.PackContextV2{WorkflowContext: m.WorkflowContext,
		ArtifactHash: m.Author.ArtifactHash, Revision: m.Author.Revision,
		EffectiveConfigDigest:    m.Fingerprint.EffectiveConfigDigest,
		CriteriaVersion:          m.Fingerprint.CriteriaVersion,
		InputAndDependencyDigest: m.Fingerprint.InputAndDependencyDigest}
	distinct := provenance.EvaluateQuorum(m.PolicySnapshot, pack, m.Author, m.ReviewTickets)
	if !distinct.QuorumSatisfied || !distinct.CanStampIndependent {
		return fmt.Errorf("three-provider quorum failed")
	}
	samePolicy := m.PolicySnapshot
	samePolicy.FrozenSeatBindings = make(map[string]provenance.SeatBinding, len(m.PolicySnapshot.FrozenSeatBindings))
	for name, binding := range m.PolicySnapshot.FrozenSeatBindings {
		samePolicy.FrozenSeatBindings[name] = binding
	}
	sameVotes := append([]provenance.ReviewVoteV2(nil), m.ReviewTickets...)
	for i := range sameVotes {
		v := &sameVotes[i]
		v.ProviderID, v.ModelID = "google", "gemini-demo"
		v.VotePayloadSHA256 = provenance.ComputeVotePayloadSHA256(*v)
		binding := samePolicy.FrozenSeatBindings[v.SeatRole]
		binding.ProviderID, binding.ModelID = v.ProviderID, v.ModelID
		samePolicy.FrozenSeatBindings[v.SeatRole] = binding
	}
	same := provenance.EvaluateQuorum(samePolicy, pack, m.Author, sameVotes)
	if same.QuorumSatisfied || same.CanStampIndependent {
		return fmt.Errorf("same-provider three-seat review was accepted")
	}
	return nil
}
