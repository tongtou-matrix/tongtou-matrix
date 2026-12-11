package observe

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func observeStore(t *testing.T) (*MemoryObserveStore, string) {
	t.Helper()
	st := NewMemoryObserveStore()
	st.PutTask(TaskRecord{TaskID: "task", State: "NEW", StageID: "Prep", LeadSeat: "agy", BudgetCapMicroUSD: 1_000_000})
	return st, t.TempDir()
}

func TestObserve_UnknownFieldsNeverFabricated(t *testing.T) {
	st, _ := observeStore(t)
	c := NewCollector(st)
	snap, err := c.Collect(context.Background(), "task", nil)
	if err != nil {
		t.Fatal(err)
	}
	if snap.ContextWaterlinePct != nil || snap.TokenCount != nil || snap.ActualModel != nil ||
		snap.ContextWaterlineStatus != "unknown" || snap.TokenCountStatus != "unknown" || snap.ActualModelStatus != "unknown" || snap.CompactSuggested {
		t.Fatalf("unknown observation fabricated: %+v", snap)
	}
	waterline := 61.0
	snap, err = c.Collect(context.Background(), "task", []SeatObserveInput{{Seat: "codex", ContextWaterlinePct: &waterline}})
	if err != nil || !snap.CompactSuggested || snap.ContextWaterlineStatus != "measured" {
		t.Fatalf("measured waterline lost: %+v %v", snap, err)
	}
	snap, err = c.Collect(context.Background(), "task", []SeatObserveInput{{ContextWaterlinePct: &waterline, InFlight: true}})
	if err != nil || snap.CompactSuggested {
		t.Fatalf("in-flight compaction suggested: %+v %v", snap, err)
	}
}

func TestObserve_AuditChainTamperDetected(t *testing.T) {
	st, _ := observeStore(t)
	if _, err := st.AppendEventAndAudit("task", "test", "agy", `{}`, "", ""); err != nil {
		t.Fatal(err)
	}
	c := NewCollector(st)
	report, err := c.QueryAuditChain(context.Background(), 100)
	if err != nil || !report.Valid || report.Count != 1 || report.LatestAuditHash == "" {
		t.Fatalf("valid audit chain rejected: %+v %v", report, err)
	}
	st.mu.Lock()
	st.events[0].Kind = "forged"
	st.mu.Unlock()
	report, err = NewCollector(st).QueryAuditChain(context.Background(), 100)
	if err == nil || report.Valid || report.FirstError == nil {
		t.Fatalf("tamper missed: %+v %v", report, err)
	}
}

func TestObserve_DefaultTelemetryOffZeroEgress(t *testing.T) {
	st, _ := observeStore(t)
	snap, err := NewCollector(st).Collect(context.Background(), "task", nil)
	if err != nil || snap.RemoteTelemetryEnabled {
		t.Fatalf("remote telemetry enabled: %+v %v", snap, err)
	}
	if _, wire, err := BuildCrashPreview(false, CrashInput{PanicStackSymbolized: "private"}); !errors.Is(err, ErrCrashReportOptOut) || len(wire) != 0 {
		t.Fatalf("default crash opt-out emitted bytes: %q %v", wire, err)
	}
}

func TestObserve_CrashPreviewFourFieldWhitelistAndRevoke(t *testing.T) {
	in := CrashInput{AppVersion: "0.1.0-dev", OSArch: "darwin/arm64",
		PanicStackSymbolized: "panic at " + strings.Join([]string{"", "synthetic", "dir", "code.go"}, "/") +
			" token=abc123456 and " + strings.Join([]string{"C:", "synthetic", "code.go"}, "\\"),
		RedactedErrCode: "ERR_01"}
	preview, wire, err := BuildCrashPreview(true, in)
	if err != nil || preview == nil {
		t.Fatalf("opt-in preview failed: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(wire, &fields); err != nil || len(fields) != 4 {
		t.Fatalf("wrong crash schema: %s %v", wire, err)
	}
	for _, key := range []string{"app_version", "os_arch", "panic_stack_symbolized", "redacted_err_code"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("missing crash field %s", key)
		}
	}
	if strings.Contains(string(wire), "synthetic/dir") || strings.Contains(string(wire), "abc123456") || strings.Contains(string(wire), "synthetic\\code") {
		t.Fatalf("crash preview leaked path or secret: %s", wire)
	}
	preview, wire, err = BuildCrashPreview(false, in)
	if !errors.Is(err, ErrCrashReportOptOut) || preview != nil || wire != nil {
		t.Fatalf("revoked preview emitted data: %v %q %v", preview, wire, err)
	}
}

func TestObserve_CrashPreviewPreservesBenignSkHyphens(t *testing.T) {
	const benign = "task-1 disk-io"
	preview, wire, err := BuildCrashPreview(true, CrashInput{RedactedErrCode: benign})
	if err != nil || preview == nil || preview.RedactedErrCode != benign || !strings.Contains(string(wire), benign) {
		t.Fatalf("benign error code rejected or altered: %+v %q %v", preview, wire, err)
	}
}

func TestObserve_CrashPreviewRedactsPathsAndTokenKinds(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"path after equals", "path=/Users/secret/file", "path=[PATH]"},
		{"path after double quote", `"/Users/secret/file"`, `"[PATH]"`},
		{"path after single quote", `'/Users/secret/file'`, `'[PATH]'`},
		{"path after colon", "at:/Users/secret/file", "at:[PATH]"},
		{"openai token", "sk-abcdefgh1234", "[REDACTED]"},
		{"github token", "ghp_abcdefgh1234", "[REDACTED]"},
		{"aws access id", strings.Join([]string{"AK", "IA", "ABCDEFGHIJKLMNOP"}, ""), "[REDACTED]"},
		{"bearer token", "Bearer abcdefgh1234", "[REDACTED]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			preview, wire, err := BuildCrashPreview(true, CrashInput{PanicStackSymbolized: tc.input})
			if err != nil || preview == nil || len(wire) == 0 {
				t.Fatalf("preview failed: %+v %q %v", preview, wire, err)
			}
			if preview.PanicStackSymbolized != tc.want || strings.Contains(preview.PanicStackSymbolized, tc.input) {
				t.Fatalf("unredacted preview: got %q want %q", preview.PanicStackSymbolized, tc.want)
			}
		})
	}
}
