package evidence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

func v2PackFixtureInput(root, packID string) (PackInputV2, ConfigProjectionV1) {
	bindings := map[string]provenance.SeatBinding{
		"agy":   {ProviderID: "google", ModelID: "gemini-4-neon", AccountID: "acct-agy", TransportKind: "official_cli", ProviderTrust: provenance.ProviderTrustOfficial, ProfileID: "prof-agy", RouteEpoch: 1},
		"grok":  {ProviderID: "xai", ModelID: "grok-4.6", AccountID: "acct-grok", TransportKind: "official_cli", ProviderTrust: provenance.ProviderTrustOfficial, ProfileID: "prof-grok", RouteEpoch: 2},
		"codex": {ProviderID: "openai", ModelID: "gpt-6-sol", AccountID: "acct-codex", TransportKind: "official_cli", ProviderTrust: provenance.ProviderTrustOfficial, ProfileID: "prof-codex", RouteEpoch: 3},
	}
	cfg := ConfigProjectionV1{
		ConfigProjectionVersion:     ConfigProjectionVerV1,
		GovernanceDomain:            provenance.DomainStudio,
		PolicyMode:                  provenance.PolicyStrict,
		RouteMode:                   "review",
		CriteriaVersion:             "criteria-v2",
		FrozenSeatBindings:          bindings,
		AuthorizedVoterRoles:        []string{"grok", "codex"},
		QuorumRule:                  "strict_2_distinct_providers",
		RiskTier:                    "R1",
		SensitivePathRulesDigest:    "sens-digest-001",
		BudgetCapMicroUSD:           5000000,
		QuotaWindowPolicy:           "60m/30calls/300k",
		EgressGrantScopeDigest:      "egress-digest-001",
		SandboxProfileDigest:        "sandbox-digest-001",
		TranscriptMode:              "full",
		TranscriptRetentionBytesCap: 1048576,
		TranscriptRetentionDays:     14,
		UILocale:                    "en",
		UITheme:                     "dark",
		UXPresetDisplayDensity:      "standard",
		WebListenPort:               8080,
	}
	cfgDigest := ComputeEffectiveConfigDigest(cfg)
	fp := ProvenanceFingerprint{
		SourceHeadSHA:            "head-sha-001",
		SourceTreeSHA:            "tree-sha-001",
		DirtyTreeContentDigest:   "clean",
		EffectiveConfigDigest:    cfgDigest,
		CriteriaVersion:          cfg.CriteriaVersion,
		InputAndDependencyDigest: "input-dep-001",
	}
	author := provenance.AuthorRecordV2{
		OriginSeat:       "agy",
		InvocationID:     "inv-author-v2",
		AuthorProviders:  []string{"google"},
		ActualModels:     []string{"gemini-4-neon"},
		AuthorAccounts:   []string{"acct-agy"},
		ArtifactHash:     hashBytes([]byte("objective: verified\n")),
		Revision:         "rev-1",
		NestedStatus:     provenance.NestedObserved,
		SupervisorDirect: true,
		TransportKind:    "official_cli",
		ProviderTrust:    provenance.ProviderTrustOfficial,
	}
	grok := provenance.ReviewVoteV2{
		GovernanceDomain:               provenance.DomainStudio,
		SeatRole:                       "grok",
		InvocationID:                   "inv-grok-v2",
		SignedInvocationPurpose:        provenance.PurposeFormalGateReview,
		ProviderID:                     "xai",
		ModelID:                        "grok-4.6",
		AccountID:                      "acct-grok",
		ProfileID:                      "prof-grok",
		RouteEpoch:                     2,
		TransportKind:                  "official_cli",
		ProviderTrust:                  provenance.ProviderTrustOfficial,
		NestedStatus:                   provenance.NestedNone,
		TargetArtifactHash:             author.ArtifactHash,
		TargetRevision:                 author.Revision,
		TargetEffectiveConfigDigest:    fp.EffectiveConfigDigest,
		TargetCriteriaVersion:          fp.CriteriaVersion,
		TargetInputAndDependencyDigest: fp.InputAndDependencyDigest,
		Verdict:                        provenance.VerdictAccept,
		OpenBlockers:                   0,
	}
	codex := provenance.ReviewVoteV2{
		GovernanceDomain:               provenance.DomainStudio,
		SeatRole:                       "codex",
		InvocationID:                   "inv-codex-v2",
		SignedInvocationPurpose:        provenance.PurposeFormalGateReview,
		ProviderID:                     "openai",
		ModelID:                        "gpt-6-sol",
		AccountID:                      "acct-codex",
		ProfileID:                      "prof-codex",
		RouteEpoch:                     3,
		TransportKind:                  "official_cli",
		ProviderTrust:                  provenance.ProviderTrustOfficial,
		NestedStatus:                   provenance.NestedNone,
		TargetArtifactHash:             author.ArtifactHash,
		TargetRevision:                 author.Revision,
		TargetEffectiveConfigDigest:    fp.EffectiveConfigDigest,
		TargetCriteriaVersion:          fp.CriteriaVersion,
		TargetInputAndDependencyDigest: fp.InputAndDependencyDigest,
		Verdict:                        provenance.VerdictAccept,
		OpenBlockers:                   0,
	}
	in := PackInputV2{
		StateDir:         root,
		PackID:           packID,
		ObjectID:         "sub-item-001",
		ParentID:         "parent-001",
		Tier:             TierSubItem,
		WorkflowContext:  provenance.WorkflowFormalGate,
		RouteMode:        "review",
		PolicyMode:       provenance.PolicyStrict,
		BillingMode:      BillingSubscriptionQuota,
		CostUnknown:      true, // subscription_quota cost_unknown does not lock official_pass
		ConfigProjection: &cfg,
		Fingerprint:      fp,
		PolicySnapshot: provenance.PolicySnapshotV2{
			GovernanceDomain:   provenance.DomainStudio,
			PolicyMode:         provenance.PolicyStrict,
			FrozenSeatBindings: bindings,
		},
		Author:                  author,
		ReviewTickets:           []provenance.ReviewVoteV2{grok, codex},
		ExportedAuditChainValid: true,
		Rollback:                map[string]any{"action": "none"},
		Summary:                 "objective: v2 strict independent review\n",
		Attachments:             map[string][]byte{"report.txt": []byte("objective: verified\n")},
	}
	return in, cfg
}

func rewriteManifestV2(t *testing.T, dir string, mutate func(*EvidenceManifestV2), signingKeys ...ed25519.PrivateKey) {
	t.Helper()
	path := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m EvidenceManifestV2
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	mutate(&m)
	if len(signingKeys) > 0 {
		if err := SignManifestV2(&m, signingKeys[0]); err != nil {
			t.Fatal(err)
		}
	}
	m.ManifestContentSHA256 = ""
	base, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	m.ManifestContentSHA256 = hashBytes(append(base, '\n'))
	final, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(final, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestV2_BuildVerifyInspectAndListPacks(t *testing.T) {
	root := trustedTempDir(t)
	in, _ := v2PackFixtureInput(root, "v2-strict-pass")
	packPath, built, err := BuildPackV2(in)
	if err != nil {
		t.Fatalf("BuildPackV2 failed: %v", err)
	}
	if built.OfficialPass || !built.ReviewSatisfied || built.CanStampIndependent || built.SeatHeterogeneity != provenance.HeterogeneityVerified {
		t.Fatalf("unexpected built v2 flags: %+v", built)
	}
	res, err := VerifyPack(packPath)
	if err != nil {
		t.Fatalf("VerifyPack v2 failed: %v", err)
	}
	if res.SchemaVer != SchemaVerV2 || !res.IntegrityOK || !res.ReviewSatisfied || res.OfficialPass || res.CanStampIndependent {
		t.Fatalf("unexpected verify v2 result: %+v", res)
	}
	if ExitCode(res, err, false) != 4 {
		t.Fatalf("expected exit 4 for unsigned v2 pack, got %d", ExitCode(res, err, false))
	}
	insp, err := InspectPack(packPath)
	if err != nil || insp.SchemaVer != SchemaVerV2 || insp.OfficialPass || insp.PolicyMode != provenance.PolicyStrict || insp.Fingerprint == nil {
		t.Fatalf("InspectPack v2 failed: %+v err=%v", insp, err)
	}
	list, err := ListPacks(filepath.Join(root, "evidence"))
	if err != nil || len(list) != 1 || list[0].PackID != "v2-strict-pass" || !list[0].IntegrityOK || list[0].ExitCode != 4 {
		t.Fatalf("ListPacks v2 failed: %+v err=%v", list, err)
	}
}

func TestV2_PreDispatchRejectsDuplicateTrailingAndUnknownSchema(t *testing.T) {
	root := trustedTempDir(t)

	// 1. Valid v1 pack remains compatible, marked SchemaVer="v1", missing v2 fields "unknown", NEVER OfficialPass=true
	v1Path := packFixture(t, root, "v1-legacy", nil)
	v1Res, err := VerifyPack(v1Path)
	if err != nil || v1Res.SchemaVer != SchemaVerV1 || !v1Res.IntegrityOK || v1Res.ReviewSatisfied || v1Res.OfficialPass {
		t.Fatalf("v1 compatibility failed: %+v err=%v", v1Res, err)
	}
	if v1Res.BillingMode != "unknown" || v1Res.SeatHeterogeneity != "unknown" || v1Res.ManifestV2 != nil {
		t.Fatalf("v1 missing v2 fields must default to unknown: %+v", v1Res)
	}
	if ExitCode(v1Res, err, false) != 4 {
		t.Fatalf("v1 legacy exit code drifted: %d", ExitCode(v1Res, err, false))
	}

	// 2. Trailing JSON rejected
	in, _ := v2PackFixtureInput(root, "v2-trailing")
	trailingPath, _, err := BuildPackV2(in)
	if err != nil {
		t.Fatal(err)
	}
	mPath := filepath.Join(trailingPath, "manifest.json")
	raw, err := os.ReadFile(mPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mPath, append(raw, []byte(`{"extra":true}`)...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(trailingPath); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("trailing JSON must be rejected, got: %v", err)
	}

	// 3. Duplicate key in v2 manifest rejected
	in2, _ := v2PackFixtureInput(root, "v2-dupkey")
	dupPath, _, err := BuildPackV2(in2)
	if err != nil {
		t.Fatal(err)
	}
	raw2, err := os.ReadFile(filepath.Join(dupPath, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	dupBytes := bytes.Replace(raw2, []byte(`"tier":"sub_item",`), []byte(`"tier":"sub_item","tier":"sub_item",`), 1)
	if err := os.WriteFile(filepath.Join(dupPath, "manifest.json"), dupBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(dupPath); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("duplicate key must be rejected, got: %v", err)
	}

	// 4. Unknown, non-string, and missing schema_ver -> ErrUnknownSchemaVersion
	cases := []struct {
		id      string
		replace func([]byte) []byte
	}{
		{"v2-unkver", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema_ver":"v2"`), []byte(`"schema_ver":"v3"`), 1)
		}},
		{"v2-intver", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema_ver":"v2"`), []byte(`"schema_ver":2`), 1)
		}},
		{"v2-nover", func(b []byte) []byte { return bytes.Replace(b, []byte(`"schema_ver":"v2",`), nil, 1) }},
	}
	for _, tc := range cases {
		inCase, _ := v2PackFixtureInput(root, tc.id)
		p, _, err := BuildPackV2(inCase)
		if err != nil {
			t.Fatal(err)
		}
		orig, err := os.ReadFile(filepath.Join(p, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		mut := tc.replace(orig)
		if bytes.Equal(mut, orig) {
			t.Fatalf("%s mutation had no effect", tc.id)
		}
		if err := os.WriteFile(filepath.Join(p, "manifest.json"), mut, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyPack(p); !errors.Is(err, ErrUnknownSchemaVersion) {
			t.Fatalf("%s expected ErrUnknownSchemaVersion, got: %v", tc.id, err)
		}
	}

	// 5. Unknown field in v2 manifest -> ErrUnknownField
	inUnk, _ := v2PackFixtureInput(root, "v2-unkfield")
	unkPath, _, err := BuildPackV2(inUnk)
	if err != nil {
		t.Fatal(err)
	}
	origUnk, err := os.ReadFile(filepath.Join(unkPath, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	mutUnk := bytes.Replace(origUnk, []byte(`"schema_ver":"v2",`), []byte(`"schema_ver":"v2","injected_extra":true,`), 1)
	if err := os.WriteFile(filepath.Join(unkPath, "manifest.json"), mutUnk, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(unkPath); !errors.Is(err, ErrUnknownField) {
		t.Fatalf("unknown v2 field expected ErrUnknownField, got: %v", err)
	}
}

func TestV2_FastNotGreenAndTamperedVerdictRejected(t *testing.T) {
	root := trustedTempDir(t)

	// 1. RouteMode == "fast" is ALWAYS non-green (ReviewSatisfied=false, OfficialPass=false, ExitCode != 0)
	fastIn, fastCfg := v2PackFixtureInput(root, "v2-fast")
	fastCfg.RouteMode = "fast"
	fastIn.RouteMode = "fast"
	fastIn.ConfigProjection = &fastCfg
	fastIn.Fingerprint.EffectiveConfigDigest = ComputeEffectiveConfigDigest(fastCfg)
	for i := range fastIn.ReviewTickets {
		fastIn.ReviewTickets[i].TargetEffectiveConfigDigest = fastIn.Fingerprint.EffectiveConfigDigest
	}
	fastKey := signFixtureInput(t, root, &fastIn)
	fastPath, builtFast, err := BuildPackV2(fastIn)
	if err != nil {
		t.Fatalf("BuildPackV2 fast failed: %v", err)
	}
	if builtFast.ReviewSatisfied || builtFast.OfficialPass || !slices.Contains(builtFast.BypassedItems, BypassNoIndependentAudit) {
		t.Fatalf("v2 fast must not be green: %+v", builtFast)
	}
	resFast, err := VerifyPack(fastPath)
	if err != nil || !resFast.IntegrityOK || resFast.ReviewSatisfied || resFast.OfficialPass {
		t.Fatalf("VerifyPack v2 fast mismatch: %+v err=%v", resFast, err)
	}
	if code := ExitCode(resFast, err, true); code == 0 {
		t.Fatalf("v2 fast must return non-zero exit code, got %d", code)
	}

	// 2. Tampering claimed official_pass=true (and even re-hashing manifest_content_sha256) triggers ErrTamperedOrInconsistentVerdict
	rewriteManifestV2(t, fastPath, func(m *EvidenceManifestV2) {
		m.OfficialPass = true
		m.ReviewSatisfied = true
	}, fastKey)
	if resTamper, err := VerifyPack(fastPath); !errors.Is(err, ErrTamperedOrInconsistentVerdict) || ExitCode(resTamper, err, false) != 3 {
		t.Fatalf("tampered official_pass must trigger ErrTamperedOrInconsistentVerdict, got res=%+v err=%v", resTamper, err)
	}

	// 3. api_micro_usd with CostUnknown=true forces OfficialPass=false; forging true triggers ErrTamperedOrInconsistentVerdict
	apiIn, _ := v2PackFixtureInput(root, "v2-api-cost-unk")
	apiIn.BillingMode = BillingAPIMicroUSD
	apiIn.CostUnknown = true
	apiKey := signFixtureInput(t, root, &apiIn)
	apiPath, builtAPI, err := BuildPackV2(apiIn)
	if err != nil {
		t.Fatal(err)
	}
	if builtAPI.OfficialPass {
		t.Fatal("api_micro_usd with cost_unknown=true must force OfficialPass=false")
	}
	rewriteManifestV2(t, apiPath, func(m *EvidenceManifestV2) {
		m.OfficialPass = true
	}, apiKey)
	if _, err := VerifyPack(apiPath); !errors.Is(err, ErrTamperedOrInconsistentVerdict) {
		t.Fatalf("forged official_pass under cost_unknown must fail: %v", err)
	}
}

func TestV2_ConfigProjectionV1AndFreshnessRegressions(t *testing.T) {
	root := trustedTempDir(t)
	in, cfg := v2PackFixtureInput(root, "v2-freshness")
	_, built, err := BuildPackV2(in)
	if err != nil {
		t.Fatal(err)
	}

	// Regression 1: Toggling transcript.mode & other excluded UI/transcript fields keeps digest byte-identical and FRESH
	baseDigest := ComputeEffectiveConfigDigest(cfg)
	for _, mode := range []string{"full", "summary", "none"} {
		alt := cfg
		alt.TranscriptMode = mode
		alt.TranscriptRetentionBytesCap = 99999999
		alt.TranscriptRetentionDays = 90
		alt.UILocale = "zh-CN"
		alt.UITheme = "light"
		alt.UXPresetDisplayDensity = "strict"
		alt.WebListenPort = 19999
		got := ComputeEffectiveConfigDigest(alt)
		if got != baseDigest {
			t.Fatalf("excluded transcript/UI change mutated cfg_proj_v1 digest for mode %q: %s != %s", mode, got, baseDigest)
		}
		curFP := built.Fingerprint
		curFP.EffectiveConfigDigest = got
		status, err := CheckFreshness(built, curFP)
		if err != nil || status != FreshnessFresh {
			t.Fatalf("toggling transcript.mode=%q must remain FRESH, got %s err=%v", mode, status, err)
		}
	}

	// Regression 2: Modifying route, model, budget, or input_and_dependency_digest immediately turns STALE
	routeCfg := cfg
	routeCfg.RouteMode = "auto"
	if ComputeEffectiveConfigDigest(routeCfg) == baseDigest {
		t.Fatal("route_mode change must alter cfg_proj_v1 digest")
	}
	modelCfg := cfg
	modelBindings := map[string]provenance.SeatBinding{}
	for k, v := range cfg.FrozenSeatBindings {
		modelBindings[k] = v
	}
	g := modelBindings["grok"]
	g.ModelID = "grok-5.0"
	modelBindings["grok"] = g
	modelCfg.FrozenSeatBindings = modelBindings
	if ComputeEffectiveConfigDigest(modelCfg) == baseDigest {
		t.Fatal("model_id change must alter cfg_proj_v1 digest")
	}
	budgetCfg := cfg
	budgetCfg.BudgetCapMicroUSD = 123456
	if ComputeEffectiveConfigDigest(budgetCfg) == baseDigest {
		t.Fatal("budget_cap_micro_usd change must alter cfg_proj_v1 digest")
	}

	for name, curFP := range map[string]ProvenanceFingerprint{
		"route_changed":  {SourceHeadSHA: built.Fingerprint.SourceHeadSHA, SourceTreeSHA: built.Fingerprint.SourceTreeSHA, DirtyTreeContentDigest: built.Fingerprint.DirtyTreeContentDigest, EffectiveConfigDigest: ComputeEffectiveConfigDigest(routeCfg), CriteriaVersion: built.Fingerprint.CriteriaVersion, InputAndDependencyDigest: built.Fingerprint.InputAndDependencyDigest},
		"model_changed":  {SourceHeadSHA: built.Fingerprint.SourceHeadSHA, SourceTreeSHA: built.Fingerprint.SourceTreeSHA, DirtyTreeContentDigest: built.Fingerprint.DirtyTreeContentDigest, EffectiveConfigDigest: ComputeEffectiveConfigDigest(modelCfg), CriteriaVersion: built.Fingerprint.CriteriaVersion, InputAndDependencyDigest: built.Fingerprint.InputAndDependencyDigest},
		"budget_changed": {SourceHeadSHA: built.Fingerprint.SourceHeadSHA, SourceTreeSHA: built.Fingerprint.SourceTreeSHA, DirtyTreeContentDigest: built.Fingerprint.DirtyTreeContentDigest, EffectiveConfigDigest: ComputeEffectiveConfigDigest(budgetCfg), CriteriaVersion: built.Fingerprint.CriteriaVersion, InputAndDependencyDigest: built.Fingerprint.InputAndDependencyDigest},
		"input_changed":  {SourceHeadSHA: built.Fingerprint.SourceHeadSHA, SourceTreeSHA: built.Fingerprint.SourceTreeSHA, DirtyTreeContentDigest: built.Fingerprint.DirtyTreeContentDigest, EffectiveConfigDigest: baseDigest, CriteriaVersion: built.Fingerprint.CriteriaVersion, InputAndDependencyDigest: "input-dep-002"},
	} {
		status, err := CheckFreshness(built, curFP)
		if status != FreshnessStale || !errors.Is(err, ErrStaleEvidence) {
			t.Fatalf("%s must be STALE with ErrStaleEvidence, got %s err=%v", name, status, err)
		}
	}

	// Regression (Codex finding_2 / Claude A2): BuildPackV2 & offline VerifyPack reject PolicySnapshot/ConfigProjection drift or digest mismatch
	driftIn, _ := v2PackFixtureInput(root, "v2-policy-drift")
	driftIn.PolicySnapshot.PolicyMode = provenance.PolicyBalanced
	if _, _, err := BuildPackV2(driftIn); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("BuildPackV2 must reject PolicySnapshot/ConfigProjection disagreement, got: %v", err)
	}
	nilCfgIn, _ := v2PackFixtureInput(root, "v2-nil-cfg")
	nilCfgIn.ConfigProjection = nil
	if _, _, err := BuildPackV2(nilCfgIn); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("BuildPackV2 must require non-nil ConfigProjection, got: %v", err)
	}
	tamperIn, _ := v2PackFixtureInput(root, "v2-offline-cfg-drift")
	tamperPath, _, err := BuildPackV2(tamperIn)
	if err != nil {
		t.Fatal(err)
	}
	rewriteManifestV2(t, tamperPath, func(m *EvidenceManifestV2) {
		m.ConfigProjection.BudgetCapMicroUSD = 999999999
	})
	if _, err := VerifyPack(tamperPath); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("offline VerifyPack must recompute effective_config_digest from signed ConfigProjection and reject drift, got: %v", err)
	}
}
