package protocol

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResolveCompositeRecoveryPriorityAndUnion(t *testing.T) {
	// T-R-03: unknown + drift -> title unknown, prohibitions = unknown U drift
	d, err := ResolveCompositeRecovery([]RecoveryState{RecoveryDrift, RecoveryUnknown})
	if err != nil || d.PrimaryState != RecoveryUnknown {
		t.Fatalf("primary=%s err=%v want unknown", d.PrimaryState, err)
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
	d2, err := ResolveCompositeRecovery([]RecoveryState{RecoveryVersionBack, RecoveryUnknown})
	if err != nil || d2.PrimaryState != RecoveryUnknown || !slices.Contains(d2.Prohibitions, ProhibNoAutoWrite) {
		t.Fatalf("T-R-04 failed: %+v err=%v", d2, err)
	}

	// T-R-05: drift_unverified + forked -> title drift_unverified + 3 guide options
	d3, err := ResolveCompositeRecovery([]RecoveryState{RecoveryForked, RecoveryDriftUnverified})
	if err != nil || d3.PrimaryState != RecoveryDriftUnverified || len(d3.DriftUnverifiedGuide) != 3 {
		t.Fatalf("T-R-05 failed: %+v err=%v", d3, err)
	}
	if !slices.Contains(d3.Prohibitions, ProhibNoAutoWrite) {
		t.Fatalf("T-R-05 missing NO_AUTO_WRITE: %v", d3.Prohibitions)
	}

	// T-R-06: Halted + version_back -> title Halted + full union
	d4, err := ResolveCompositeRecovery([]RecoveryState{RecoveryVersionBack, RecoveryHalted})
	if err != nil || d4.PrimaryState != RecoveryHalted || !slices.Contains(d4.Prohibitions, ProhibNoWrite) || !slices.Contains(d4.Prohibitions, ProhibNoDispatch) || !slices.Contains(d4.Prohibitions, ProhibNoAutoWrite) {
		t.Fatalf("T-R-06 failed: %+v err=%v", d4, err)
	}

	// Empty or unknown state returns ErrInvalidRecoveryHits without fabricating Halted headline (Grok B1).
	if got, err := ResolveCompositeRecovery(nil); !errors.Is(err, ErrInvalidRecoveryHits) || got.HeadlineZH != "" {
		t.Fatalf("empty hits must return ErrInvalidRecoveryHits without Halted headline, got %+v err=%v", got, err)
	}
	if got, err := ResolveCompositeRecovery([]RecoveryState{"bogus"}); !errors.Is(err, ErrInvalidRecoveryHits) || got.HeadlineZH != "" {
		t.Fatalf("invalid hit must return ErrInvalidRecoveryHits without Halted headline, got %+v err=%v", got, err)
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
		Prohibitions:        []ProhibitionToken{ProhibNoAutoContinue, ProhibNoResume},
		Summary:             "bounded summary",
		WorktreeFingerprint: strings.Repeat("a", 64),
		CreatedAt:           time.Now().UTC(),
	}
	if err := pkt.Validate(); err != nil {
		t.Fatalf("valid packet rejected: %v", err)
	}
	// B-01 / B2: primary clean with Halted hit and empty prohibitions MUST be rejected.
	mismatched := pkt
	mismatched.PrimaryState = RecoveryClean
	mismatched.HitStates = []RecoveryState{RecoveryHalted}
	mismatched.Prohibitions = nil
	if err := mismatched.Validate(); err == nil {
		t.Fatal("primary clean with Halted hit and no prohibitions must fail")
	}
	// Empty hits or missing prohibition must fail.
	missingProhib := pkt
	missingProhib.Prohibitions = []ProhibitionToken{ProhibNoResume}
	if err := missingProhib.Validate(); err == nil {
		t.Fatal("incomplete prohibitions must fail")
	}
	emptyHits := pkt
	emptyHits.HitStates = nil
	if err := emptyHits.Validate(); err == nil {
		t.Fatal("empty hit_states must fail")
	}

	// B-02: RouteDisclosure explicit presence (omitted, partial, null rejected; explicit false accepted).
	route := RouteEntry{
		ID:         "cli:grok",
		Vendor:     "xAI",
		Channel:    "cli",
		Status:     RouteAvailable,
		Icon:       "check",
		LabelZH:    "可用",
		Disclosure: NewRouteDisclosure(false, false, false),
		Verified:   true,
	}
	if err := route.Validate(); err != nil {
		t.Fatalf("explicit false disclosure route rejected: %v", err)
	}
	for _, raw := range []string{
		`{"id":"r1","vendor":"v","channel":"cli","status":"available","icon":"ok","label_zh":"可用","verified":true}`,
		`{"id":"r1","vendor":"v","channel":"cli","status":"available","icon":"ok","label_zh":"可用","disclosure":{"reads_local_files":true}}`,
		`{"id":"r1","vendor":"v","channel":"cli","status":"available","icon":"ok","label_zh":"可用","disclosure":{"reads_local_files":false,"sends_external":null,"may_bill":false}}`,
	} {
		var dec RouteEntry
		if err := json.Unmarshal([]byte(raw), &dec); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		if err := dec.Validate(); err == nil {
			t.Fatalf("expected omitted/partial/null disclosure to fail: %s", raw)
		}
	}
}
