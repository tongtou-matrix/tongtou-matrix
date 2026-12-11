package provenance

import "testing"

func TestEvaluateReviewerRejectsUnknownAuthorAndObservedModels(t *testing.T) {
	rec := Record{ArtifactID: "artifact", OriginSeat: "agy", AuthorProviders: []string{"google", "unknown"}, AuthorAccounts: []string{"acct-agy"}, NestedStatus: NestedNone, ProviderTrust: ProviderTrustOfficial, RemoteAccountOwnership: "verified_owner"}
	rev := Reviewer{Seat: "grok", Provider: "xai", Account: "acct-grok", ProviderTrust: ProviderTrustOfficial}
	if v := EvaluateReviewer(rec, rev); v.Allowed || v.CanStampIndependent || v.Reason != "REJECT_UNKNOWN_AUTHOR_PROVIDER" {
		t.Fatalf("unknown author provider admitted: %+v", v)
	}
	rec.AuthorProviders = []string{"google"}
	rec.NestedStatus = NestedObserved
	for _, model := range []string{" ", "custom-demo1"} {
		rec.ActualModels = []string{model}
		if v := EvaluateReviewer(rec, rev); v.Allowed || v.CanStampIndependent || v.Reason != "REJECT_UNKNOWN_ACTUAL_MODEL" {
			t.Fatalf("unclassified model %q admitted: %+v", model, v)
		}
	}
}
