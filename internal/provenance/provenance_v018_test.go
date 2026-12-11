package provenance

import "testing"

func TestV018_AUDA02_ProvenanceTruthTableAndNestedUnion(t *testing.T) {
	base := Record{ArtifactID: "a", OriginSeat: "agy", AuthorProviders: []string{"google"}, ActualModels: []string{"gemini-4"}, AuthorAccounts: []string{"author"}, NestedStatus: NestedObserved, ProviderTrust: ProviderTrustOfficial, RemoteAccountOwnership: "verified_owner"}
	reviewer := Reviewer{Seat: "codex", Provider: "openai", Account: "reviewer", ProviderTrust: ProviderTrustOfficial}
	if v := EvaluateReviewer(base, reviewer); !v.CanStampIndependent {
		t.Fatalf("verified owner rejected: %+v", v)
	}
	for _, trust := range []string{"Official", " official ", "OFFICIAL", "unknown", "unverified_relay"} {
		r := base
		r.ProviderTrust = trust
		if v := EvaluateReviewer(r, reviewer); v.CanStampIndependent {
			t.Fatalf("noncanonical provider trust %q admitted", trust)
		}
	}
	for _, ownership := range []string{"unverified", "Unverified", " unverified ", "unknown"} {
		r := base
		r.RemoteAccountOwnership = ownership
		if v := EvaluateReviewer(r, reviewer); v.CanStampIndependent {
			t.Fatalf("unverified ownership %q admitted", ownership)
		}
	}
	base.ActualModels = []string{"gpt-5"}
	if v := EvaluateReviewer(base, reviewer); v.CanStampIndependent {
		t.Fatalf("nested actual model provider collision admitted: %+v", v)
	}
}
