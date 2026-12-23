package protocol

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResolveCompositeRecoveryPriorityAndUnion(t *testing.T) {
	// T-R-03: unknown + drift -> title unknown, prohibitions = unknown U drift
	d := ResolveCompositeRecovery([]RecoveryState{RecoveryDrift, RecoveryUnknown})
	if d.PrimaryState != RecoveryUnknown {
		t.Fatalf("primary=%s want unknown", d.PrimaryState)
	}
	for _, want := range []ProhibitionToken{ProhibNoResume, ProhibNoAutoContinue, ProhibNoAutoResend} {
		if !slices.Contains(d.Prohibitions, want) {
			t.Fatalf("missing prohibition %s in %v", want, d.Prohibitions)
		}
	}
	if !strings.Contains(d.HeadlineZH, "尚未确认上次任务是否已外发") {
		t.Fatalf("unexpected unknown headline: %q", d.HeadlineZH)
	}

	// T-R-04: unknown + version_back -> title unknown, prohibitions include NO_AUTO_WRITE
	d2 := ResolveCompositeRecovery([]RecoveryState{RecoveryVersionBack, RecoveryUnknown})
	if d2.PrimaryState != RecoveryUnknown || !slices.Contains(d2.Prohibitions, ProhibNoAutoWrite) {
		t.Fatalf("T-R-04 failed: %+v", d2)
	}

	// T-R-05: drift_unverified + forked -> title drift_unverified + 3 guide options
	d3 := ResolveCompositeRecovery([]RecoveryState{RecoveryForked, RecoveryDriftUnverified})
	if d3.PrimaryState != RecoveryDriftUnverified || len(d3.DriftUnverifiedGuide) != 3 {
		t.Fatalf("T-R-05 failed: %+v", d3)
	}
	if !slices.Contains(d3.Prohibitions, ProhibNoAutoWrite) {
		t.Fatalf("T-R-05 missing NO_AUTO_WRITE: %v", d3.Prohibitions)
	}

	// T-R-06: Halted + version_back -> title Halted + full union
	d4 := ResolveCompositeRecovery([]RecoveryState{RecoveryVersionBack, RecoveryHalted})
	if d4.PrimaryState != RecoveryHalted || !slices.Contains(d4.Prohibitions, ProhibNoWrite) || !slices.Contains(d4.Prohibitions, ProhibNoDispatch) || !slices.Contains(d4.Prohibitions, ProhibNoAutoWrite) {
		t.Fatalf("T-R-06 failed: %+v", d4)
	}

	// Empty or unknown state fails closed to Halted.
	if got := ResolveCompositeRecovery(nil); got.PrimaryState != RecoveryHalted {
		t.Fatalf("empty hits must fail closed to Halted, got %s", got.PrimaryState)
	}
	if got := ResolveCompositeRecovery([]RecoveryState{"bogus"}); got.PrimaryState != RecoveryHalted {
		t.Fatalf("invalid hit must fail closed to Halted, got %s", got.PrimaryState)
	}
}

func TestResumePacketAndRouteEntryValidation(t *testing.T) {
	pkt := ResumePacketV1{
		SchemaVersion:       ResumePacketSchemaV1,
		SessionID:           "sess-001",
		Generation:          2,
		ClearEpoch:          1,
		PrimaryState:        RecoveryDrift,
		HitStates:           []RecoveryState{RecoveryDrift},
		Prohibitions:        []ProhibitionToken{ProhibNoResume, ProhibNoAutoContinue},
		Summary:             "bounded summary",
		WorktreeFingerprint: strings.Repeat("a", 64),
		CreatedAt:           time.Now().UTC(),
	}
	if err := pkt.Validate(); err != nil {
		t.Fatalf("valid packet rejected: %v", err)
	}
	bad := pkt
	bad.WorktreeFingerprint = "not-sha256"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected bad fingerprint to fail")
	}

	route := RouteEntry{
		ID:         "cli:grok",
		Vendor:     "xAI",
		Channel:    "cli",
		Status:     RouteNeedsConfig,
		Icon:       "wrench",
		LabelZH:    "需配置",
		Disclosure: RouteDisclosure{ReadsLocalFiles: true, SendsExternal: true, MayBill: true},
	}
	if err := route.Validate(); err != nil {
		t.Fatalf("valid route rejected: %v", err)
	}
	route.Icon = ""
	if err := route.Validate(); err == nil {
		t.Fatal("route without non-color icon must fail validation")
	}
}
