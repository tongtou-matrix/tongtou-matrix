package provenance

import "testing"

func TestEvaluateReviewer_FailClosedAndAntiSelfReview(t *testing.T) {
	// Case 1: AGY invokes Opus via Channel A (known author_providers={google, anthropic})
	rec := Record{
		ArtifactID:             "plan-v1",
		Revision:               "v1",
		OriginSeat:             "agy",
		InvocationID:           "inv-001",
		AuthorProviders:        []string{"google", "anthropic"},
		ActualModels:           []string{"claude-opus-5-5-high"},
		AuthorAccounts:         []string{"Acct-Owner-AGY"},
		NestedStatus:           NestedObserved,
		SupervisorDirect:       true,
		ProviderTrust:          ProviderTrustOfficial,
		RemoteAccountOwnership: "verified_owner",
	}
	if v := EvaluateReviewer(rec, Reviewer{Seat: "agy", Provider: "google", Account: "a1", ProviderTrust: ProviderTrustOfficial}); v.Allowed {
		t.Fatalf("AGY must be rejected: %+v", v)
	}
	if v := EvaluateReviewer(rec, Reviewer{Seat: "claude", Provider: "anthropic", Account: "a2", ProviderTrust: ProviderTrustOfficial}); v.Allowed {
		t.Fatalf("Claude must be rejected: %+v", v)
	}
	// Case-insensitive account collision MUST reject
	if v := EvaluateReviewer(rec, Reviewer{Seat: "grok", Provider: "xai", Account: "acct-owner-agy", ProviderTrust: ProviderTrustOfficial}); v.Allowed {
		t.Fatalf("case-insensitive account collision must be rejected: %+v", v)
	}
	if v := EvaluateReviewer(rec, Reviewer{Seat: "grok", Provider: "xai", Account: "acct-grok", ProviderTrust: ProviderTrustOfficial}); !v.Allowed || !v.CanStampIndependent {
		t.Fatalf("independent Grok must pass: %+v", v)
	}
	if v := EvaluateReviewer(rec, Reviewer{Seat: "codex", Provider: "openai", Account: "acct-codex", ProviderTrust: ProviderTrustOfficial}); !v.Allowed || !v.CanStampIndependent {
		t.Fatalf("independent Codex must pass: %+v", v)
	}

	// Case 2: AGY unknown attempts to narrow ReachableProviders to ["google"] -> default {"google","anthropic"} MUST still be unioned!
	recNarrow := Record{
		ArtifactID:             "draft-unk",
		OriginSeat:             "agy",
		AuthorProviders:        []string{"google"},
		AuthorAccounts:         []string{"agy-account"},
		NestedStatus:           NestedUnknown,
		ReachableProviders:     []string{"google"},
		ProviderTrust:          ProviderTrustOfficial,
		RemoteAccountOwnership: "verified_owner",
	}
	if v := EvaluateReviewer(recNarrow, Reviewer{Seat: "claude", Provider: "anthropic", Account: "acct-c", ProviderTrust: ProviderTrustOfficial}); v.Allowed {
		t.Fatalf("narrowed ReachableProviders MUST NOT bypass default anthropic exclusion: %+v", v)
	}
	if v := EvaluateReviewer(recNarrow, Reviewer{Seat: "codex", Provider: "openai", Account: "acct-o", ProviderTrust: ProviderTrustOfficial}); !v.Allowed || v.CanStampIndependent {
		t.Fatalf("unknown nested MUST NOT stamp independent: %+v", v)
	}

	// Case 3: Fail-closed on zero-value, missing origin, missing providers, invalid enum, missing reviewer account
	badCases := []struct {
		name string
		r    Record
		rev  Reviewer
	}{
		{"zero_record", Record{}, Reviewer{Seat: "grok", Provider: "xai", Account: "a"}},
		{"empty_origin", Record{ArtifactID: "a1", AuthorProviders: []string{"google"}, NestedStatus: NestedNone}, Reviewer{Seat: "grok", Provider: "xai", Account: "a"}},
		{"empty_providers", Record{ArtifactID: "a1", OriginSeat: "agy", NestedStatus: NestedNone}, Reviewer{Seat: "grok", Provider: "xai", Account: "a"}},
		{"invalid_enum", Record{ArtifactID: "a1", OriginSeat: "agy", AuthorProviders: []string{"google"}, AuthorAccounts: []string{"agy-account"}, NestedStatus: "bogus"}, Reviewer{Seat: "grok", Provider: "xai", Account: "a"}},
		{"empty_rev_account", rec, Reviewer{Seat: "grok", Provider: "xai", Account: ""}},
	}
	for _, tc := range badCases {
		if v := EvaluateReviewer(tc.r, tc.rev); v.Allowed || v.CanStampIndependent {
			t.Fatalf("%s must fail closed, got %+v", tc.name, v)
		}
	}
	for _, tc := range []struct {
		name     string
		accounts []string
	}{
		{"nil_accounts", nil},
		{"empty_accounts", []string{}},
		{"blank_accounts", []string{"", " \t ", "\n"}},
	} {
		missing := rec
		missing.AuthorAccounts = tc.accounts
		if v := EvaluateReviewer(missing, Reviewer{Seat: "grok", Provider: "xai", Account: "acct-grok", ProviderTrust: ProviderTrustOfficial}); v.Allowed || v.CanStampIndependent || v.Reason != "REJECT_INCOMPLETE_PROVENANCE" {
			t.Fatalf("%s must reject incomplete provenance, got %+v", tc.name, v)
		}
	}
}

func TestSameProviderSubscriptionAndAPICrossReviewDenied(t *testing.T) {
	r := Record{ArtifactID: "artifact", OriginSeat: "agy", AuthorProviders: []string{"openai"}, AuthorAccounts: []string{"subscription"}, NestedStatus: NestedNone, TransportKind: "official_cli", AuthBinding: "official_cli_session"}
	v := EvaluateReviewer(r, Reviewer{Seat: "codex", Provider: "openai", Account: "api", TransportKind: "compat_http", AuthBinding: "api_key"})
	if v.Allowed || v.CanStampIndependent {
		t.Fatalf("same provider crossed transport boundary: %+v", v)
	}
}

func TestV014UnverifiedRelayCannotStampIndependentOrClaimKnownNested(t *testing.T) {
	r := Record{ArtifactID: "relay", OriginSeat: "agy", AuthorProviders: []string{"google"}, AuthorAccounts: []string{"a"}, NestedStatus: NestedUnknown, ProviderTrust: ProviderTrustUnverifiedRelay, RemoteAccountOwnership: RemoteOwnershipUnverified}
	reviewer := Reviewer{Seat: "grok", Provider: "xai", Account: "b", ProviderTrust: ProviderTrustUnverifiedRelay}
	if v := EvaluateReviewer(r, reviewer); v.Allowed || v.CanStampIndependent {
		t.Fatalf("relay reviewer stamped: %+v", v)
	}
	r.NestedStatus = NestedObserved
	reviewer.ProviderTrust = ProviderTrustOfficial
	if v := EvaluateReviewer(r, reviewer); v.Allowed || v.CanStampIndependent {
		t.Fatalf("relay nested status forged: %+v", v)
	}
}
