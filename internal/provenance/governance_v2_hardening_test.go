package provenance

import "testing"

func TestU_A03_ProvenanceStrictModelProviderAccountAndDigestBinding(t *testing.T) {
	for model, want := range map[string]string{
		"gemini-pro1": "google", "qwen-o1": "qwen", "o4-mini": "openai", "custom-demo1": "unknown",
	} {
		if got := ModelProvider(model); got != want {
			t.Fatalf("model %q: got %q, want %q", model, got, want)
		}
	}
	snap, pack, rec, grok, codex := studioFixture()
	if !EvaluateQuorum(snap, pack, rec, []ReviewVoteV2{grok, codex}).OfficialPass {
		t.Fatal("positive strict fixture rejected")
	}
	checkReject := func(name string, a, b ReviewVoteV2, policy PolicySnapshotV2) {
		t.Helper()
		if EvaluateQuorum(policy, pack, rec, []ReviewVoteV2{a, b}).OfficialPass {
			t.Fatalf("%s admitted", name)
		}
	}
	bad := codex
	bad.ModelID = ""
	snap.FrozenSeatBindings["codex"] = SeatBinding{ProviderID: "openai", ModelID: "", AccountID: bad.AccountID, TransportKind: bad.TransportKind, ProviderTrust: bad.ProviderTrust, ProfileID: bad.ProfileID, RouteEpoch: bad.RouteEpoch}
	bad.VotePayloadSHA256 = ComputeVotePayloadSHA256(bad)
	checkReject("empty model", grok, bad, snap)
	snap, _, _, grok, codex = studioFixture()
	bad = codex
	bad.ModelID = "gemini-pro1"
	snap.FrozenSeatBindings["codex"] = SeatBinding{ProviderID: "openai", ModelID: bad.ModelID, AccountID: bad.AccountID, TransportKind: bad.TransportKind, ProviderTrust: bad.ProviderTrust, ProfileID: bad.ProfileID, RouteEpoch: bad.RouteEpoch}
	bad.VotePayloadSHA256 = ComputeVotePayloadSHA256(bad)
	checkReject("model/provider mismatch", grok, bad, snap)
	snap, _, _, grok, codex = studioFixture()
	bad = codex
	bad.ActualModels = []string{"grok-4.6"}
	bad.NestedStatus = NestedObserved
	bad.VotePayloadSHA256 = ComputeVotePayloadSHA256(bad)
	checkReject("nested provider collision", grok, bad, snap)
	bad = codex
	bad.AccountID = grok.AccountID
	bind := snap.FrozenSeatBindings["codex"]
	bind.AccountID = bad.AccountID
	snap.FrozenSeatBindings["codex"] = bind
	bad.VotePayloadSHA256 = ComputeVotePayloadSHA256(bad)
	checkReject("reviewer account collision", grok, bad, snap)
	snap, _, _, grok, codex = studioFixture()
	bad = codex
	bad.VotePayloadSHA256 = ""
	checkReject("missing single seat digest", grok, bad, snap)
	bad = codex
	bad.VotePayloadSHA256 = grok.VotePayloadSHA256
	checkReject("wrong digest", grok, bad, snap)
}
