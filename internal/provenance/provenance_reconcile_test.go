package provenance

import "testing"

func TestReconcile_ReviewerReachableProvidersBlocksAGYOnClaudeUnlessVerified(t *testing.T) {
	claudeArtifact := Record{
		ArtifactID:             "claude-plan-01",
		Revision:               "rev-1",
		OriginSeat:             "claude",
		InvocationID:           "inv-claude-1",
		AuthorProviders:        []string{"anthropic"},
		ActualModels:           []string{"sonnet-5-5"},
		AuthorAccounts:         []string{"acct-claude-standalone"},
		NestedStatus:           NestedObserved,
		ProviderTrust:          ProviderTrustOfficial,
		RemoteAccountOwnership: "verified_owner",
	}

	// 1. V1 EvaluateReviewer: AGY reviewer without verified ActualModels reaches "anthropic" -> MUST reject.
	agyUnverified := Reviewer{
		Seat:          "agy",
		Provider:      "google",
		Account:       "acct-agy",
		ProviderTrust: ProviderTrustOfficial,
	}
	if v := EvaluateReviewer(claudeArtifact, agyUnverified); v.Allowed || v.CanStampIndependent {
		t.Fatalf("unverified AGY reviewer must be rejected on Claude artifact due to reachable anthropic: %+v", v)
	}

	// 2. V1 EvaluateReviewer: AGY reviewer with verified non-Anthropic ActualModels ("gemini-4-neon") -> MUST pass.
	agyVerifiedGemini := Reviewer{
		Seat:          "agy",
		Provider:      "google",
		Account:       "acct-agy",
		ProviderTrust: ProviderTrustOfficial,
		NestedStatus:  NestedObserved,
		ActualModels:  []string{"gemini-4-neon"},
	}
	if v := EvaluateReviewer(claudeArtifact, agyVerifiedGemini); !v.Allowed || !v.CanStampIndependent {
		t.Fatalf("AGY reviewer with verified gemini-4-neon actual model must pass: %+v", v)
	}

	// 3. V1 EvaluateReviewer: AGY reviewer whose ActualModels includes built-in Claude ("sonnet-5-5") -> MUST reject.
	agyNestedClaude := Reviewer{
		Seat:          "agy",
		Provider:      "google",
		Account:       "acct-agy",
		ProviderTrust: ProviderTrustOfficial,
		NestedStatus:  NestedObserved,
		ActualModels:  []string{"gemini-4-neon", "sonnet-5-5"},
	}
	if v := EvaluateReviewer(claudeArtifact, agyNestedClaude); v.Allowed || v.CanStampIndependent {
		t.Fatalf("AGY reviewer with nested sonnet-5-5 must be rejected on Claude artifact: %+v", v)
	}

	// 4. V2 EligibleReviewer: symmetric enforcement on ReviewVoteV2.
	recV2 := AuthorRecordV2{
		OriginSeat:      "claude",
		InvocationID:    "inv-c1",
		AuthorProviders: []string{"anthropic"},
		ActualModels:    []string{"opus-5-5"},
		AuthorAccounts:  []string{"acct-claude"},
		ArtifactHash:    "hash-1",
		Revision:        "rev-1",
		NestedStatus:    NestedObserved,
		TransportKind:   "official_cli",
		ProviderTrust:   ProviderTrustOfficial,
	}
	voteAGYUnverified := ReviewVoteV2{
		GovernanceDomain:        DomainStudio,
		SeatRole:                "agy",
		InvocationID:            "inv-a1",
		SignedInvocationPurpose: PurposeFormalGateReview,
		ProviderID:              "google",
		ModelID:                 "gemini-4-neon",
		AccountID:               "acct-agy",
		TransportKind:           "official_cli",
		ProviderTrust:           ProviderTrustOfficial,
		NestedStatus:            NestedNone,
	}
	if EligibleReviewer(recV2, voteAGYUnverified) {
		t.Fatal("V2 EligibleReviewer must reject AGY reviewer without verified ActualModels on Claude artifact")
	}

	voteAGYVerified := voteAGYUnverified
	voteAGYVerified.NestedStatus = NestedObserved
	voteAGYVerified.ActualModels = []string{"gemini-4-neon-high"}
	if !EligibleReviewer(recV2, voteAGYVerified) {
		t.Fatal("V2 EligibleReviewer must allow AGY reviewer when non-Anthropic ActualModels is verified")
	}

	voteAGYNestedClaude := voteAGYVerified
	voteAGYNestedClaude.ActualModels = []string{"gemini-4-neon-high", "haiku-4-5"}
	if EligibleReviewer(recV2, voteAGYNestedClaude) {
		t.Fatal("V2 EligibleReviewer must reject AGY reviewer when ActualModels includes haiku-4-5")
	}
}

func TestReconcile_ModelProviderRecognizesAnthropicTierPrefixes(t *testing.T) {
	cases := map[string]string{
		"sonnet":            "anthropic",
		"opus":              "anthropic",
		"haiku":             "anthropic",
		"sonnet-5-5":        "anthropic",
		"sonnet-4-5":        "anthropic",
		"opus-5-5-medium":   "anthropic",
		"haiku-4-5":         "anthropic",
		"claude-sonnet-5-5": "anthropic",
		"claude-opus-5-5":   "anthropic",
	}
	for model, want := range cases {
		if got := ModelProvider(model); got != want {
			t.Fatalf("ModelProvider(%q) = %q, want %q", model, got, want)
		}
	}
	if got := DefaultReachableProviders("cli:agy-claude"); len(got) != 1 || got[0] != "anthropic" {
		t.Fatalf("DefaultReachableProviders(cli:agy-claude) = %v, want [anthropic]", got)
	}
}

func TestReconcile_VoteBindingValidCrossChecksActualModels(t *testing.T) {
	snap, pack, _, _, codex := studioFixture()

	// Valid matching ActualModels on OpenAI seat passes VoteBindingValid
	good := codex
	good.NestedStatus = NestedObserved
	good.ActualModels = []string{"gpt-6.3-astra"}
	good.VotePayloadSHA256 = ComputeVotePayloadSHA256(good)
	if !VoteBindingValid(pack, snap, good) {
		t.Fatal("expected matching OpenAI ActualModels to pass VoteBindingValid")
	}

	// Cross-provider ActualModels (e.g. sonnet-5-5 under declared openai seat) MUST fail VoteBindingValid
	spoofed := codex
	spoofed.NestedStatus = NestedNone
	spoofed.ActualModels = []string{"sonnet-5-5"}
	spoofed.VotePayloadSHA256 = ComputeVotePayloadSHA256(spoofed)
	if VoteBindingValid(pack, snap, spoofed) {
		t.Fatal("VoteBindingValid must reject ActualModels whose provider mismatches declared ProviderID")
	}

	// Unknown or blank entry in ActualModels MUST fail VoteBindingValid
	for _, badModels := range [][]string{{""}, {"mystery-unknown-model"}, {}} {
		v := codex
		v.NestedStatus = NestedObserved
		v.ActualModels = badModels
		v.VotePayloadSHA256 = ComputeVotePayloadSHA256(v)
		if VoteBindingValid(pack, snap, v) {
			t.Fatalf("VoteBindingValid must reject NestedObserved with ActualModels=%v", badModels)
		}
	}
}

func TestReconcile_HeterogeneityVerifiedNeverStampedOnSingleOrSameVendorBalanced(t *testing.T) {
	snap, pack, rec, grok, codex := studioFixture()

	// 1. PolicyBalanced with only 1 accepting reviewer (codex absent):
	//    QuorumSatisfied is true, MUST NOT stamp HeterogeneityVerified!
	balSingle := snap
	balSingle.PolicyMode = PolicyBalanced
	rSingle := EvaluateQuorum(balSingle, pack, rec, []ReviewVoteV2{grok})
	if !rSingle.QuorumSatisfied || !rSingle.OfficialPass {
		t.Fatalf("expected PolicyBalanced single-reviewer accept to satisfy balanced quorum: %+v", rSingle)
	}
	if rSingle.SeatHeterogeneity == HeterogeneityVerified {
		t.Fatalf("single-seat PolicyBalanced must NEVER stamp HeterogeneityVerified: %+v", rSingle)
	}

	// 2. PolicyBalanced with 2 accepting seats from the SAME vendor (both xai):
	//    QuorumSatisfied is true, MUST NOT stamp HeterogeneityVerified!
	balSameVendor := snap
	balSameVendor.PolicyMode = PolicyBalanced
	balSameVendor.FrozenSeatBindings = map[string]SeatBinding{
		"agy":   snap.FrozenSeatBindings["agy"],
		"grok":  snap.FrozenSeatBindings["grok"],
		"codex": {ProviderID: "xai", ModelID: "grok-4.7", AccountID: "acct-xai-2", TransportKind: "official_cli", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-codex", RouteEpoch: 3},
	}
	codexXai := codex
	codexXai.ProviderID = "xai"
	codexXai.ModelID = "grok-4.7"
	codexXai.AccountID = "acct-xai-2"
	codexXai.VotePayloadSHA256 = ComputeVotePayloadSHA256(codexXai)
	rSameVendor := EvaluateQuorum(balSameVendor, pack, rec, []ReviewVoteV2{grok, codexXai})
	if !rSameVendor.QuorumSatisfied {
		t.Fatalf("expected PolicyBalanced 2-seat non-author accept to satisfy balanced quorum: %+v", rSameVendor)
	}
	if rSameVendor.SeatHeterogeneity == HeterogeneityVerified {
		t.Fatalf("same-vendor PolicyBalanced must NEVER stamp HeterogeneityVerified: %+v", rSameVendor)
	}

	// 3. PolicyBalanced with 2 accepting seats from DISTINCT vendors & accounts -> stamps HeterogeneityVerified!
	rHetero := EvaluateQuorum(balSingle, pack, rec, []ReviewVoteV2{grok, codex})
	if !rHetero.QuorumSatisfied || rHetero.SeatHeterogeneity != HeterogeneityVerified {
		t.Fatalf("2-distinct-vendor PolicyBalanced must stamp HeterogeneityVerified: %+v", rHetero)
	}
}
