package provenance

import (
	"errors"
	"slices"
	"testing"
)

func studioFixture() (PolicySnapshotV2, PackContextV2, AuthorRecordV2, ReviewVoteV2, ReviewVoteV2) {
	snap := PolicySnapshotV2{
		GovernanceDomain: DomainStudio,
		PolicyMode:       PolicyStrict,
		FrozenSeatBindings: map[string]SeatBinding{
			"agy":   {ProviderID: "google", ModelID: "gemini-4-neon", AccountID: "acct-agy", TransportKind: "official_cli", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-agy", RouteEpoch: 1},
			"grok":  {ProviderID: "xai", ModelID: "grok-4.6", AccountID: "acct-grok", TransportKind: "official_cli", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-grok", RouteEpoch: 2},
			"codex": {ProviderID: "openai", ModelID: "gpt-6-sol", AccountID: "acct-codex", TransportKind: "official_cli", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-codex", RouteEpoch: 3},
		},
	}
	pack := PackContextV2{
		WorkflowContext:          WorkflowFormalGate,
		ArtifactHash:             "art-hash-001",
		Revision:                 "rev-1",
		EffectiveConfigDigest:    "cfg-digest-001",
		CriteriaVersion:          "criteria-v2",
		InputAndDependencyDigest: "input-digest-001",
	}
	rec := AuthorRecordV2{
		OriginSeat:       "agy",
		InvocationID:     "inv-author-1",
		AuthorProviders:  []string{"google"},
		ActualModels:     []string{"gemini-4-neon"},
		AuthorAccounts:   []string{"acct-agy"},
		ArtifactHash:     pack.ArtifactHash,
		Revision:         pack.Revision,
		NestedStatus:     NestedObserved,
		SupervisorDirect: true,
		TransportKind:    "official_cli",
		ProviderTrust:    ProviderTrustOfficial,
	}
	grok := ReviewVoteV2{
		GovernanceDomain:               DomainStudio,
		SeatRole:                       "grok",
		InvocationID:                   "inv-grok-1",
		SignedInvocationPurpose:        PurposeFormalGateReview,
		ProviderID:                     "xai",
		ModelID:                        "grok-4.6",
		AccountID:                      "acct-grok",
		ProfileID:                      "prof-grok",
		RouteEpoch:                     2,
		TransportKind:                  "official_cli",
		ProviderTrust:                  ProviderTrustOfficial,
		NestedStatus:                   NestedNone,
		TargetArtifactHash:             pack.ArtifactHash,
		TargetRevision:                 pack.Revision,
		TargetEffectiveConfigDigest:    pack.EffectiveConfigDigest,
		TargetCriteriaVersion:          pack.CriteriaVersion,
		TargetInputAndDependencyDigest: pack.InputAndDependencyDigest,
		Verdict:                        VerdictAccept,
		OpenBlockers:                   0,
	}
	grok.VotePayloadSHA256 = ComputeVotePayloadSHA256(grok)
	codex := ReviewVoteV2{
		GovernanceDomain:               DomainStudio,
		SeatRole:                       "codex",
		InvocationID:                   "inv-codex-1",
		SignedInvocationPurpose:        PurposeFormalGateReview,
		ProviderID:                     "openai",
		ModelID:                        "gpt-6-sol",
		AccountID:                      "acct-codex",
		ProfileID:                      "prof-codex",
		RouteEpoch:                     3,
		TransportKind:                  "official_cli",
		ProviderTrust:                  ProviderTrustOfficial,
		NestedStatus:                   NestedNone,
		TargetArtifactHash:             pack.ArtifactHash,
		TargetRevision:                 pack.Revision,
		TargetEffectiveConfigDigest:    pack.EffectiveConfigDigest,
		TargetCriteriaVersion:          pack.CriteriaVersion,
		TargetInputAndDependencyDigest: pack.InputAndDependencyDigest,
		Verdict:                        VerdictAccept,
		OpenBlockers:                   0,
	}
	codex.VotePayloadSHA256 = ComputeVotePayloadSHA256(codex)
	return snap, pack, rec, grok, codex
}

func workspaceFixture() (PolicySnapshotV2, PackContextV2, AuthorRecordV2, ReviewVoteV2, ReviewVoteV2) {
	snap, pack, rec, v1, v2 := studioFixture()
	snap.GovernanceDomain = DomainWorkspace
	snap.FrozenSeatBindings = map[string]SeatBinding{
		"lead":     {ProviderID: "qwen", ModelID: "qwen-max", AccountID: "acct-lead", TransportKind: "compat_http", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-lead", RouteEpoch: 1},
		"deputy_a": {ProviderID: "glm", ModelID: "glm-4-plus", AccountID: "acct-a", TransportKind: "compat_http", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-a", RouteEpoch: 1},
		"deputy_b": {ProviderID: "minimax", ModelID: "MiniMax-M1", AccountID: "acct-b", TransportKind: "compat_http", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-b", RouteEpoch: 1},
	}
	rec.OriginSeat = "lead"
	rec.AuthorProviders = []string{"qwen"}
	rec.ActualModels = []string{"qwen-max"}
	rec.AuthorAccounts = []string{"acct-lead"}

	v1.GovernanceDomain, v1.SeatRole, v1.ProviderID, v1.ModelID, v1.AccountID, v1.ProfileID, v1.RouteEpoch = DomainWorkspace, "deputy_a", "glm", "glm-4-plus", "acct-a", "prof-a", 1
	v1.TransportKind = "compat_http"
	v1.VotePayloadSHA256 = ComputeVotePayloadSHA256(v1)

	v2.GovernanceDomain, v2.SeatRole, v2.ProviderID, v2.ModelID, v2.AccountID, v2.ProfileID, v2.RouteEpoch = DomainWorkspace, "deputy_b", "minimax", "MiniMax-M1", "acct-b", "prof-b", 1
	v2.TransportKind = "compat_http"
	v2.VotePayloadSHA256 = ComputeVotePayloadSHA256(v2)
	return snap, pack, rec, v1, v2
}

func TestModelProviderExpansionAndLegacySupervisorDirect(t *testing.T) {
	cases := map[string]string{
		"  Qwen2.5-Max ":     "qwen",
		"GLM-4-Plus":         "glm",
		"Kimi-k2":            "kimi",
		"moonshot-v1-32k":    "kimi",
		"MiniMax-M1":         "minimax",
		"doubao-1-5-pro-32k": "doubao",
		"claude-opus":        "anthropic",
		"gpt-5":              "openai",
		"gemini-4":           "google",
		"grok-4.6":           "xai",
		"deepseek-r1":        "deepseek",
		"unrecognized-llm":   "unknown",
		"":                   "unknown",
	}
	for model, want := range cases {
		if got := ModelProvider(model); got != want {
			t.Fatalf("ModelProvider(%q)=%q want %q", model, got, want)
		}
	}
	rec := Record{
		ArtifactID:       "art-sd",
		OriginSeat:       "agy",
		AuthorProviders:  []string{"google"},
		ActualModels:     []string{"gemini-4-neon"},
		AuthorAccounts:   []string{"acct-a"},
		NestedStatus:     NestedObserved,
		TransportKind:    TransportSupervisorDirect,
		SupervisorDirect: false,
		ProviderTrust:    ProviderTrustOfficial,
	}
	v := EvaluateReviewer(rec, Reviewer{Seat: "codex", Provider: "openai", Account: "acct-c", ProviderTrust: ProviderTrustOfficial})
	if v.CanStampIndependent {
		t.Fatalf("black-box supervisor_direct must not stamp independent in legacy EvaluateReviewer: %+v", v)
	}
}

func TestIdentityObservableSymmetricAndQAConsultation(t *testing.T) {
	_, pack, rec, grok, _ := studioFixture()
	if !IdentityObservable(rec) || !IdentityObservable(grok) || !CanStampIndependent(pack, rec, grok) {
		t.Fatal("baseline studio fixture must be observable and independent")
	}

	// Author observable + reviewer nested unknown -> false
	revUnk := grok
	revUnk.NestedStatus = NestedUnknown
	if IdentityObservable(revUnk) || EligibleReviewer(rec, revUnk) || CanStampIndependent(pack, rec, revUnk) {
		t.Fatal("reviewer nested=unknown must be rejected")
	}

	// Author nested unknown + reviewer observable -> false
	recUnk := rec
	recUnk.NestedStatus = NestedUnknown
	if IdentityObservable(recUnk) || EligibleReviewer(recUnk, grok) || CanStampIndependent(pack, recUnk, grok) {
		t.Fatal("author nested=unknown must be rejected")
	}

	// Observed with unrecognized model -> false
	recBadModel := rec
	recBadModel.ActualModels = []string{"mystery-box-7b"}
	if IdentityObservable(recBadModel) {
		t.Fatal("observed unrecognized model must fail IdentityObservable")
	}
	recEmptyModel := rec
	recEmptyModel.ActualModels = nil
	if IdentityObservable(recEmptyModel) {
		t.Fatal("observed with empty actual models must fail IdentityObservable")
	}

	// Black-box supervisor_direct override on author and reviewer
	recBlackBox := rec
	recBlackBox.TransportKind = TransportSupervisorDirect
	recBlackBox.SupervisorDirect = false
	if IdentityObservable(recBlackBox) || CanStampIndependent(pack, recBlackBox, grok) {
		t.Fatal("author black-box supervisor_direct must fail")
	}
	revBlackBox := grok
	revBlackBox.TransportKind = TransportSupervisorDirect
	revBlackBox.SupervisorDirect = false
	if IdentityObservable(revBlackBox) || CanStampIndependent(pack, rec, revBlackBox) {
		t.Fatal("reviewer black-box supervisor_direct must fail")
	}

	// QA consultation: identity independent == true, CanStampIndependent == false
	qaVote := grok
	qaVote.SignedInvocationPurpose = PurposeQAConsultation
	if !EligibleReviewer(rec, qaVote) {
		t.Fatal("qa_consultation vote with distinct official providers must remain identity-independent")
	}
	if FormalReviewContext(pack, qaVote) || CanStampIndependent(pack, rec, qaVote) {
		t.Fatal("qa_consultation must never stamp independent")
	}
	qaPack := pack
	qaPack.WorkflowContext = WorkflowQAConsultation
	if FormalReviewContext(qaPack, grok) || CanStampIndependent(qaPack, rec, grok) {
		t.Fatal("qa_consultation pack workflow must never stamp independent")
	}
}

func TestDualDomainPositiveAndFastPolicy(t *testing.T) {
	// Studio positive (Strict + Balanced)
	snap, pack, rec, grok, codex := studioFixture()
	res := EvaluateQuorum(snap, pack, rec, []ReviewVoteV2{grok, codex})
	if !res.QuorumSatisfied || !res.ReviewSatisfied || !res.OfficialPass || !res.CanStampIndependent {
		t.Fatalf("studio strict quorum failed: %+v", res)
	}
	if res.SeatHeterogeneity != HeterogeneityVerified || len(res.DegradedSeats) != 0 {
		t.Fatalf("unexpected studio heterogeneity/degraded: %+v", res)
	}

	// Workspace positive (Strict)
	wSnap, wPack, wRec, depA, depB := workspaceFixture()
	wRes := EvaluateQuorum(wSnap, wPack, wRec, []ReviewVoteV2{depA, depB})
	if !wRes.QuorumSatisfied || !wRes.OfficialPass || wRes.SeatHeterogeneity != HeterogeneityVerified {
		t.Fatalf("workspace strict quorum failed: %+v", wRes)
	}

	// Fast policy always false even with two valid votes
	fastSnap := snap
	fastSnap.PolicyMode = PolicyFast
	fRes := EvaluateQuorum(fastSnap, pack, rec, []ReviewVoteV2{grok, codex})
	if fRes.QuorumSatisfied || fRes.ReviewSatisfied || fRes.OfficialPass || fRes.CanStampIndependent {
		t.Fatalf("fast policy must never pass: %+v", fRes)
	}

	// Balanced with 1 accept + 1 absent passes and records absent in DegradedSeats
	balSnap := snap
	balSnap.PolicyMode = PolicyBalanced
	bRes := EvaluateQuorum(balSnap, pack, rec, []ReviewVoteV2{grok})
	if !bRes.QuorumSatisfied || !bRes.OfficialPass || len(bRes.DegradedSeats) != 1 || bRes.DegradedSeats[0].SeatRole != "codex" || bRes.DegradedSeats[0].Status != SeatStatusAbsent {
		t.Fatalf("balanced 1-accept + 1-absent mismatch: %+v", bRes)
	}
}

func TestNegativeRegressionsDomainReplayDedupRebindAndHomogeneous(t *testing.T) {
	snap, pack, rec, grok, codex := studioFixture()

	// 1. Missing seat key / unknown domain / cross-domain / non-G1 voter / qa_consultation
	missingSnap := snap
	missingSnap.FrozenSeatBindings = map[string]SeatBinding{
		"agy":   snap.FrozenSeatBindings["agy"],
		"codex": snap.FrozenSeatBindings["codex"],
	}
	if AuthorizedVoter(missingSnap, grok, pack) {
		t.Fatal("missing seat key must be rejected")
	}
	unkDomain := snap
	unkDomain.GovernanceDomain = "custom_domain"
	if AuthorizedVoter(unkDomain, grok, pack) {
		t.Fatal("unknown domain must be rejected")
	}
	crossDomain := grok
	crossDomain.GovernanceDomain = DomainWorkspace
	if AuthorizedVoter(snap, crossDomain, pack) {
		t.Fatal("cross-domain vote must be rejected")
	}
	pollutedSnap := snap
	pollutedSnap.FrozenSeatBindings = map[string]SeatBinding{
		"agy": snap.FrozenSeatBindings["agy"], "grok": snap.FrozenSeatBindings["grok"],
		"codex": snap.FrozenSeatBindings["codex"], "deputy_a": snap.FrozenSeatBindings["grok"],
	}
	if AuthorizedVoter(pollutedSnap, grok, pack) {
		t.Fatal("cross-domain binding key pollution must be rejected")
	}
	qaVote := grok
	qaVote.SignedInvocationPurpose = PurposeQAConsultation
	if AuthorizedVoter(snap, qaVote, pack) {
		t.Fatal("qa_consultation must not be an authorized voter")
	}
	deepseekVote := grok
	deepseekVote.SeatRole = "deepseek"
	if AuthorizedVoter(snap, deepseekVote, pack) {
		t.Fatal("deepseek must not substitute G1_studio")
	}

	// 2. Old revision replay excluded
	oldRev := grok
	oldRev.TargetRevision = "rev-0"
	oldRev.VotePayloadSHA256 = ComputeVotePayloadSHA256(oldRev)
	if VoteBindingValid(pack, snap, oldRev) {
		t.Fatal("stale revision vote must be excluded")
	}
	rOld := EvaluateQuorum(snap, pack, rec, []ReviewVoteV2{oldRev, codex})
	if rOld.QuorumSatisfied || rOld.SeatStatuses["grok"] != SeatStatusAbsent {
		t.Fatalf("stale revision must put grok into S_absent: %+v", rOld)
	}

	// 3. Identical vote_payload_sha256 folds idempotently to 1 seat (cannot satisfy strict 2-seat quorum)
	rDup := EvaluateQuorum(snap, pack, rec, []ReviewVoteV2{grok, grok})
	if rDup.QuorumSatisfied || len(rDup.AcceptSeats) != 1 || rDup.SeatStatuses["grok"] != SeatStatusValidAccept {
		t.Fatalf("idempotent duplicate must fold to 1 accept seat: %+v", rDup)
	}

	// 4. Conflicting payloads (same invocation or different invocation) -> S_reject (SEAT_CONFLICT_REJECT)
	grokConflict := grok
	grokConflict.InvocationID = "inv-grok-2"
	grokConflict.VotePayloadSHA256 = ComputeVotePayloadSHA256(grokConflict)
	balSnap := snap
	balSnap.PolicyMode = PolicyBalanced
	rConflict := EvaluateQuorum(balSnap, pack, rec, []ReviewVoteV2{grok, grokConflict, codex})
	if rConflict.QuorumSatisfied || rConflict.SeatStatuses["grok"] != SeatStatusConflictReject || !slices.Contains(rConflict.RejectSeats, "grok") {
		t.Fatalf("conflicting payloads must enter S_reject and break quorum: %+v", rConflict)
	}

	// 5. Rebind stale vote excluded + ValidateSeatRebindEpoch enforcement
	reboundSnap := snap
	reboundBindings := map[string]SeatBinding{}
	for k, v := range snap.FrozenSeatBindings {
		reboundBindings[k] = v
	}
	prevGrok := reboundBindings["grok"]
	badNext := prevGrok
	badNext.TransportKind = "compat_http"
	if !errors.Is(ValidateSeatRebindEpoch(prevGrok, badNext), ErrRouteEpochMustIncrement) {
		t.Fatal("transport_kind change without incrementing route_epoch must fail")
	}
	badTrust := prevGrok
	badTrust.ProviderTrust = ProviderTrustUnverifiedRelay
	if !errors.Is(ValidateSeatRebindEpoch(prevGrok, badTrust), ErrRouteEpochMustIncrement) {
		t.Fatal("provider_trust change without incrementing route_epoch must fail")
	}
	goodNext := badNext
	goodNext.RouteEpoch = prevGrok.RouteEpoch + 1
	if err := ValidateSeatRebindEpoch(prevGrok, goodNext); err != nil {
		t.Fatalf("incremented route_epoch must pass: %v", err)
	}
	reboundBindings["grok"] = goodNext
	reboundSnap.FrozenSeatBindings = reboundBindings
	if VoteBindingValid(pack, reboundSnap, grok) {
		t.Fatal("pre-rebind vote with old route_epoch must be excluded")
	}

	// 6. Invalid verdict enum -> S_reject (SEAT_REJECT_OR_INVALID)
	badVerdict := grok
	badVerdict.Verdict = "approve_maybe"
	badVerdict.VotePayloadSHA256 = ComputeVotePayloadSHA256(badVerdict)
	rBadEnum := EvaluateQuorum(balSnap, pack, rec, []ReviewVoteV2{badVerdict, codex})
	if rBadEnum.QuorumSatisfied || rBadEnum.SeatStatuses["grok"] != SeatStatusRejectOrInvalid {
		t.Fatalf("invalid verdict enum must enter S_reject: %+v", rBadEnum)
	}

	// 7. Homogeneous same-provider accept -> S_ineligible, recorded in DegradedSeats, HOMOGENEOUS_OR_UNVERIFIED + NO_HETEROGENEOUS_AUDIT
	homoSnap := snap
	homoSnap.PolicyMode = PolicyBalanced
	homoSnap.FrozenSeatBindings = map[string]SeatBinding{
		"agy":   snap.FrozenSeatBindings["agy"],
		"grok":  {ProviderID: "google", ModelID: "gemini-4-carbon", AccountID: "acct-grok", TransportKind: "official_cli", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-grok", RouteEpoch: 2},
		"codex": {ProviderID: "google", ModelID: "gemini-4-neon", AccountID: "acct-codex", TransportKind: "official_cli", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-codex", RouteEpoch: 3},
	}
	homoGrok := grok
	homoGrok.ProviderID, homoGrok.ModelID = "google", "gemini-4-carbon"
	homoGrok.VotePayloadSHA256 = ComputeVotePayloadSHA256(homoGrok)
	homoCodex := codex
	homoCodex.ProviderID, homoCodex.ModelID = "google", "gemini-4-neon"
	homoCodex.VotePayloadSHA256 = ComputeVotePayloadSHA256(homoCodex)
	rHomo := EvaluateQuorum(homoSnap, pack, rec, []ReviewVoteV2{homoGrok, homoCodex})
	if rHomo.QuorumSatisfied || rHomo.OfficialPass || len(rHomo.IneligibleSeats) != 2 || len(rHomo.DegradedSeats) != 2 {
		t.Fatalf("homogeneous accepts must enter S_ineligible and DegradedSeats: %+v", rHomo)
	}
	if rHomo.SeatHeterogeneity != HeterogeneityUnverified || !slices.Contains(rHomo.BypassedItems, BypassNoHeteroAudit) {
		t.Fatalf("homogeneous markers missing: %+v", rHomo)
	}

	// Same-provider block still enters S_reject and breaks Balanced quorum even when the other seat is valid!
	sameProvBlock := homoGrok
	sameProvBlock.Verdict = VerdictBlock
	sameProvBlock.OpenBlockers = 1
	sameProvBlock.VotePayloadSHA256 = ComputeVotePayloadSHA256(sameProvBlock)
	mixedSnap := snap
	mixedSnap.PolicyMode = PolicyBalanced
	mixedSnap.FrozenSeatBindings = map[string]SeatBinding{
		"agy":   snap.FrozenSeatBindings["agy"],
		"grok":  homoSnap.FrozenSeatBindings["grok"],
		"codex": snap.FrozenSeatBindings["codex"],
	}
	rBlock := EvaluateQuorum(mixedSnap, pack, rec, []ReviewVoteV2{sameProvBlock, codex})
	if rBlock.QuorumSatisfied || rBlock.SeatStatuses["grok"] != SeatStatusRejectOrInvalid {
		t.Fatalf("same-provider block must enter S_reject and break balanced quorum: %+v", rBlock)
	}

	// Strict with two same-provider reviewers (distinct from author) fails distinct_providers >= 2
	sameRevSnap := snap
	sameRevSnap.FrozenSeatBindings = map[string]SeatBinding{
		"agy":   snap.FrozenSeatBindings["agy"],
		"grok":  snap.FrozenSeatBindings["grok"],
		"codex": {ProviderID: "xai", ModelID: "grok-4.6", AccountID: "acct-codex", TransportKind: "official_cli", ProviderTrust: ProviderTrustOfficial, ProfileID: "prof-codex", RouteEpoch: 3},
	}
	codexXai := codex
	codexXai.ProviderID, codexXai.ModelID = "xai", "grok-4.6"
	codexXai.VotePayloadSHA256 = ComputeVotePayloadSHA256(codexXai)
	rSameRev := EvaluateQuorum(sameRevSnap, pack, rec, []ReviewVoteV2{grok, codexXai})
	if rSameRev.QuorumSatisfied || len(rSameRev.AcceptSeats) != 2 {
		t.Fatalf("strict must require >= 2 distinct reviewer providers: %+v", rSameRev)
	}

	// Regression (Codex finding_1 / Claude A1): a frozen unverified_relay binding MUST NOT accept an official vote at the same route_epoch!
	relaySnap := snap
	relaySnap.FrozenSeatBindings = map[string]SeatBinding{
		"agy":   snap.FrozenSeatBindings["agy"],
		"grok":  {ProviderID: "xai", ModelID: "grok-4.6", AccountID: "acct-grok", TransportKind: "relay_http", ProviderTrust: ProviderTrustUnverifiedRelay, ProfileID: "prof-grok", RouteEpoch: 2},
		"codex": snap.FrozenSeatBindings["codex"],
	}
	if VoteBindingValid(pack, relaySnap, grok) {
		t.Fatal("official vote against frozen unverified_relay binding at same route_epoch must be rejected")
	}
	badTransportVote := grok
	badTransportVote.TransportKind = "relay_http"
	badTransportVote.VotePayloadSHA256 = ComputeVotePayloadSHA256(badTransportVote)
	if VoteBindingValid(pack, snap, badTransportVote) {
		t.Fatal("vote with mismatched transport_kind against frozen official_cli binding must be rejected")
	}
}
