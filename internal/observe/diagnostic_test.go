package observe

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestV011DoctorAndExplainUseMeasuredStore(t *testing.T) {
	st, _ := observeStore(t)
	c := NewCollector(st)
	r, err := c.Diagnose(context.Background(), "0.1.1-dev", "en", KeyIsolationUnix0700)
	if err != nil || !r.Healthy || r.RemoteTelemetryEnabled || len(r.Checks) == 0 {
		t.Fatalf("doctor: %+v %v", r, err)
	}
	st.PutExternalAction(ExternalActionRecord{TaskID: "task", ActionID: "ext", Phase: "indeterminate"})
	r, err = c.Diagnose(context.Background(), "0.1.1-dev", "en", KeyIsolationUnix0700)
	if err != nil || r.Healthy {
		t.Fatalf("unknown cost hidden: %+v %v", r, err)
	}
	e, err := c.ExplainTask(context.Background(), "task")
	if err != nil || e.IndeterminateActions != 1 || e.NextCmd != "tongtou reconcile" || e.BlockedReasonCode != "INDETERMINATE_ACTION" {
		t.Fatalf("explain: %+v %v", e, err)
	}
	d := DiagnosticError{ReasonCode: "TEST", Gate: "doctor", HumanReason: "fixture", NextCmd: "tongtou doctor"}
	var decoded DiagnosticError
	if err := json.Unmarshal(d.JSON(), &decoded); err != nil || decoded.ReasonCode != "TEST" {
		t.Fatalf("diagnostic JSON: %+v %v", decoded, err)
	}
}

func TestV013RouteDiagnosticsStayInExistingGateFamilies(t *testing.T) {
	for code, gate := range map[string]string{"CREDENTIAL_REVOKED_HALT": "SA-G2", "SWITCHER_BRIDGE_UNSUPPORTED": "SA-G3", "CLI_SANDBOX_REQUIRED": "SA-G3", "WAIT_QUOTA": "SA-G2", "RELAY_DISABLED": "SA-G2", "RELAY_GUARD_DENIED": "SA-G3"} {
		got := RouteDiagnostic(code)
		if got.ReasonCode != code || got.Gate != gate {
			t.Fatalf("%s: %+v", code, got)
		}
	}
}

func TestV015FaultJSONContracts(t *testing.T) {
	cases := map[string]string{"WAIT_NETWORK": "tongtou status --explain", "PROVIDER_AUTH_HALT": "tongtou doctor", "PROVIDER_RATE_LIMITED": "tongtou doctor", "CAPABILITY_DRIFT_HALT": "tongtou doctor", "UNKNOWN_COST_LOCKED": "tongtou reconcile", "INDETERMINATE_ACTION": "tongtou reconcile", "WAIT_HUMAN_PERMISSION": "tongtou approve", "FILE_LOCK_CONFLICT": "tongtou status --explain", "LEASE_DENIED": "tongtou status --explain"}
	for code, next := range cases {
		for _, d := range []DiagnosticError{FaultDiagnostic(code), RouteDiagnostic(code)} {
			var got map[string]any
			if err := json.Unmarshal(d.JSON(), &got); err != nil {
				t.Fatal(err)
			}
			if len(got) != 4 || got["reason_code"] != code || got["next_cmd"] != next || got["gate"] == nil || got["human_reason"] == nil {
				t.Fatalf("%s: %v", code, got)
			}
		}
	}
}

func TestV015ExplainNetworkAndPending(t *testing.T) {
	st, _ := observeStore(t)
	st.PutTask(TaskRecord{TaskID: "task", State: "WAIT_NETWORK", StageID: "Prep", LeadSeat: "agy"})
	e, err := NewCollector(st).ExplainTask(context.Background(), "task")
	if err != nil || e.BlockedReasonCode != "WAIT_NETWORK" || e.NextCmd != "tongtou status --explain" {
		t.Fatalf("%+v %v", e, err)
	}
	st.PutApproval(ApprovalRecord{ApprovalID: "pending", TaskID: "task", Status: "PENDING"})
	e, err = NewCollector(st).ExplainTask(context.Background(), "task")
	if err != nil || e.BlockedReasonCode != "WAIT_HUMAN_PERMISSION" || e.NextCmd != "tongtou approve" {
		t.Fatalf("%+v %v", e, err)
	}
}

func TestV015DoctorConflictCodes(t *testing.T) {
	st, root := observeStore(t)
	st.PutFileLock(FileLock{RepoRoot: root, RelPath: "file", OwnerSeat: "codex", TaskID: "task", WorktreePath: root})
	st.PutLease(LeaseRecord{PaneID: "%1", SessionName: "fixture", PanePID: 123, PIDStartUS: 1, LeaseEpoch: 1, Holder: "codex", UIState: "IDLE", UpdatedAt: 1})
	report, err := NewCollector(st).Diagnose(context.Background(), "0.1.5-dev", "en", KeyIsolationUnix0700)
	if err != nil || report.Healthy {
		t.Fatalf("%+v %v", report, err)
	}
	found := 0
	for _, check := range report.Checks {
		if check.Name == "leases" || check.Name == "file_locks" {
			want := "LEASE_DENIED"
			if check.Name == "file_locks" {
				want = "FILE_LOCK_CONFLICT"
			}
			if check.ReasonCode != want || check.NextCmd != "tongtou status --explain" || check.Status != "WARN" {
				t.Fatalf("%+v", check)
			}
			found++
		}
	}
	if found != 2 {
		t.Fatal(report)
	}
}

func TestDoctorKeyIsolationUnix0700AndUnverifiedPlatforms(t *testing.T) {
	st, _ := observeStore(t)
	c := NewCollector(st)

	if runtime.GOOS != "windows" {
		privDir := filepath.Join(t.TempDir(), "state-0700")
		if err := os.Mkdir(privDir, 0o700); err != nil {
			t.Fatal(err)
		}
		linuxStatus := VerifyStateDirKeyIsolation("linux", privDir)
		if linuxStatus != KeyIsolationUnix0700 {
			t.Fatalf("linux 0700 status = %q, want %q", linuxStatus, KeyIsolationUnix0700)
		}
		r, err := c.Diagnose(context.Background(), "0.2.2", "en", linuxStatus)
		if err != nil || !r.Healthy {
			t.Fatalf("linux verified 0700 should be healthy: %+v %v", r, err)
		}

		openDir := filepath.Join(t.TempDir(), "state-0755")
		if err := os.Mkdir(openDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(openDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if got := VerifyStateDirKeyIsolation("linux", openDir); got != KeyIsolationUnverified {
			t.Fatalf("permissive 0755 dir status = %q, want unverified", got)
		}

		linkDir := filepath.Join(t.TempDir(), "state-link")
		if err := os.Symlink(privDir, linkDir); err != nil {
			t.Fatal(err)
		}
		if got := VerifyStateDirKeyIsolation("linux", linkDir); got != KeyIsolationUnverified {
			t.Fatalf("symlink dir status = %q, want unverified", got)
		}
	}

	for _, healthyStatus := range []string{
		"PARTIAL",
		KeyIsolationUnix0700,
	} {
		r, err := c.Diagnose(context.Background(), "0.2.2", "en", healthyStatus)
		if err != nil || !r.Healthy || r.Checks[len(r.Checks)-1].Status != "INFO" {
			t.Fatalf("status %q marked unhealthy: %+v %v", healthyStatus, r, err)
		}
	}

	winStatus := VerifyStateDirKeyIsolation("windows", `C:\Users\demo\.tongtou`)
	if winStatus != KeyIsolationWindowsUnverified {
		t.Fatalf("windows status = %q", winStatus)
	}
	for _, unverified := range []string{"", KeyIsolationUnverified, winStatus, "CUSTOM_UNVERIFIED", "UNIX_0700_KEY_ISOLATION_VERIFIED"} {
		r, err := c.Diagnose(context.Background(), "0.2.2", "en", unverified)
		if err != nil || r.Healthy {
			t.Fatalf("unverified status %q must mark report unhealthy: %+v %v", unverified, r, err)
		}
		warned := false
		for _, check := range r.Checks {
			if check.Name == "key_isolation" && check.Status == "WARN" && check.ReasonCode == "UNVERIFIED_KEY_ISOLATION" {
				warned = true
			}
		}
		if !warned {
			t.Fatalf("missing key_isolation WARN check for %q: %+v", unverified, r.Checks)
		}
	}
}
