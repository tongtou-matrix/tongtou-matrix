package observe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"time"
)

const (
	KeyIsolationUnix0700          = "SINGLE_UID_UNIX_0700_ONLY"
	KeyIsolationWindowsUnverified = "WINDOWS_KEY_ISOLATION_UNVERIFIED"
	KeyIsolationUnverified        = "UNVERIFIED_KEY_ISOLATION"
)

// VerifyStateDirKeyIsolation reports only the local directory checks.
func VerifyStateDirKeyIsolation(goos, stateDir string) string {
	switch goos {
	case "windows":
		return KeyIsolationWindowsUnverified
	case "darwin", "linux", "freebsd", "openbsd", "netbsd", "dragonfly":
		if stateDir != "" && privateUnixState(stateDir) {
			return KeyIsolationUnix0700
		}
	}
	return KeyIsolationUnverified
}

func DetectStateDirKeyIsolation(stateDir string) string {
	return VerifyStateDirKeyIsolation(runtime.GOOS, stateDir)
}

type DiagnosticError struct {
	ReasonCode  string `json:"reason_code"`
	Gate        string `json:"gate"`
	HumanReason string `json:"human_reason"`
	NextCmd     string `json:"next_cmd"`
}

// RouteDiagnostic keeps route halts in existing SA-G2/SA-G3 families.
func RouteDiagnostic(code string) DiagnosticError {
	if d := FaultDiagnostic(code); d.ReasonCode != "UNKNOWN_ROUTE_STATUS" {
		return d
	}
	switch code {
	case "CREDENTIAL_REVOKED_HALT":
		return DiagnosticError{code, "SA-G2", "credential revoked", "tongtou routes"}
	case "SWITCHER_BRIDGE_UNSUPPORTED", "CLI_SANDBOX_REQUIRED":
		return DiagnosticError{code, "SA-G3", "transport unavailable", "tongtou routes"}
	case "WAIT_QUOTA":
		return DiagnosticError{code, "SA-G2", "subscription route paused", "tongtou status --explain"}
	case "RELAY_DISABLED":
		return DiagnosticError{code, "SA-G2", "relay route disabled", "tongtou routes"}
	case "RELAY_GUARD_DENIED":
		return DiagnosticError{code, "SA-G3", "relay guard denied", "tongtou routes"}
	default:
		return DiagnosticError{"UNKNOWN_ROUTE_STATUS", "SA-G3", "unclassified route state", "tongtou doctor"}
	}
}

func (e DiagnosticError) Error() string { return fmt.Sprintf("%s: %s", e.ReasonCode, e.HumanReason) }
func (e DiagnosticError) JSON() []byte  { b, _ := json.Marshal(e); return b }

type DoctorCheck struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	ReasonCode string `json:"reason_code"`
	Detail     string `json:"detail"`
	NextCmd    string `json:"next_cmd"`
}
type DoctorReport struct {
	EngineVersion          string        `json:"engine_version"`
	Locale                 string        `json:"locale"`
	KeyIsolationStatus     string        `json:"key_isolation_status"`
	RemoteTelemetryEnabled bool          `json:"remote_telemetry_enabled"`
	Healthy                bool          `json:"healthy"`
	Checks                 []DoctorCheck `json:"checks"`
}
type TaskExplanation struct {
	TaskID               string        `json:"task_id"`
	State                string        `json:"state"`
	StageID              string        `json:"stage_id"`
	BlockedReason        string        `json:"blocked_reason"`
	BlockedReasonCode    string        `json:"blocked_reason_code,omitempty"`
	NextCmd              string        `json:"next_cmd"`
	PendingApprovals     int           `json:"pending_approvals"`
	IndeterminateActions int           `json:"indeterminate_actions"`
	Events               []EventRecord `json:"events"`
}

func (c *Collector) Diagnose(ctx context.Context, version, locale, keyStatus string) (DoctorReport, error) {
	out := DoctorReport{EngineVersion: version, Locale: locale, KeyIsolationStatus: keyStatus, Healthy: true}
	if c == nil || c.st == nil {
		return out, errors.New("collector store required")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	add := func(name string, ok bool, reason, detail, next string) {
		status := "PASS"
		if !ok {
			status = "WARN"
			out.Healthy = false
		}
		out.Checks = append(out.Checks, DoctorCheck{name, status, reason, detail, next})
	}
	_, err := c.st.VerifyAuditChain()
	add("audit_chain", err == nil, "AUDIT_CHAIN", fmt.Sprint(err), "tongtou verify")
	tasks, e := c.st.ListTasks()
	if e != nil {
		return out, e
	}
	indeterminate := 0
	locks := 0
	for _, task := range tasks {
		actions, e := c.st.ListExternalActions(task.TaskID)
		if e != nil {
			return out, e
		}
		for _, a := range actions {
			if a.Phase == "indeterminate" {
				indeterminate++
			}
		}
		ls, e := c.st.ListFileLocks(task.TaskID)
		if e != nil {
			return out, e
		}
		locks += len(ls)
	}
	add("indeterminate_actions", indeterminate == 0, "INDETERMINATE_ACTION", fmt.Sprintf("%d unresolved", indeterminate), "tongtou reconcile")
	leases, e := c.st.ListLeases()
	if e != nil {
		return out, e
	}
	abnormal := 0
	for _, l := range leases {
		if l.PanePID <= 0 || l.PIDStartUS <= 0 || l.Holder == "" || time.Since(time.Unix(0, l.UpdatedAt)) > 24*time.Hour {
			abnormal++
		}
	}
	add("leases", abnormal == 0, "LEASE_DENIED", fmt.Sprintf("%d abnormal", abnormal), "tongtou status --explain")
	add("file_locks", locks == 0, "FILE_LOCK_CONFLICT", fmt.Sprintf("%d active", locks), "tongtou status --explain")
	add("remote_reporting", !out.RemoteTelemetryEnabled, "REMOTE_REPORTING_DISABLED", "disabled", "")
	if keyStatus == KeyIsolationUnix0700 || keyStatus == "PARTIAL" || strings.HasSuffix(keyStatus, "_PARTIAL") {
		detail := "Partial isolation only. No OS sandbox verified."
		if keyStatus == KeyIsolationUnix0700 {
			detail = "Only single-UID 0700 directory permissions and ancestor chain checked. No OS sandbox verified."
		}
		if locale == "zh-CN" {
			detail = "仅部分隔离，未核实完整 OS 沙箱"
			if keyStatus == KeyIsolationUnix0700 {
				detail = "仅验证单 UID 目录权限与祖先链，非完整 OS 沙箱"
			}
		}
		out.Checks = append(out.Checks, DoctorCheck{Name: "key_isolation", Status: "INFO", ReasonCode: keyStatus, Detail: detail})
	} else {
		add("key_isolation", false, "UNVERIFIED_KEY_ISOLATION", keyStatus, "")
	}
	return out, nil
}

func (c *Collector) ExplainTask(ctx context.Context, taskID string) (TaskExplanation, error) {
	out := TaskExplanation{TaskID: taskID}
	if c == nil || c.st == nil || taskID == "" {
		return out, errors.New("collector store and task required")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	task, err := c.st.GetTask(taskID)
	if err != nil {
		return out, err
	}
	out.State, out.StageID = task.State, task.StageID
	out.Events, err = c.st.ListEvents(taskID, math.MaxInt)
	if err != nil {
		return out, err
	}
	approvals, err := c.st.ListApprovals(taskID)
	if err != nil {
		return out, err
	}
	for _, a := range approvals {
		if a.Status == "PENDING" {
			out.PendingApprovals++
		}
	}
	actions, err := c.st.ListExternalActions(taskID)
	if err != nil {
		return out, err
	}
	for _, a := range actions {
		if a.Phase == "indeterminate" {
			out.IndeterminateActions++
		}
	}
	switch {
	case out.IndeterminateActions > 0:
		out.BlockedReasonCode = "INDETERMINATE_ACTION"
		out.BlockedReason = "external action indeterminate"
		out.NextCmd = "tongtou reconcile"
	case out.PendingApprovals > 0:
		out.BlockedReasonCode = "WAIT_HUMAN_PERMISSION"
		out.BlockedReason = "approval pending"
		out.NextCmd = "tongtou approve"
	case task.UnknownCostLocked:
		out.BlockedReasonCode = "UNKNOWN_COST_LOCKED"
		out.BlockedReason = "budget locked"
		out.NextCmd = "tongtou reconcile"
	case task.State == "WAIT_NETWORK":
		out.BlockedReasonCode = "WAIT_NETWORK"
		out.BlockedReason = "network unavailable"
		out.NextCmd = "tongtou status --explain"
	default:
		out.NextCmd = "tongtou status --help"
	}
	return out, nil
}

func FaultDiagnostic(code string) DiagnosticError {
	gate, next, reason := "SA-G6", "tongtou status --explain", ""
	switch code {
	case "WAIT_NETWORK":
		reason = "network unavailable"
	case "PROVIDER_AUTH_HALT":
		gate, next, reason = "SA-G2", "tongtou doctor", "provider authentication halted"
	case "PROVIDER_RATE_LIMITED":
		gate, next, reason = "SA-G2", "tongtou doctor", "provider rate limited"
	case "CAPABILITY_DRIFT_HALT":
		gate, next, reason = "SA-G2", "tongtou doctor", "capability changed; Owner acknowledgement required"
	case "UNKNOWN_COST_LOCKED":
		gate, next, reason = "SA-G4", "tongtou reconcile", "unknown cost locked"
	case "INDETERMINATE_ACTION":
		gate, next, reason = "SA-G4", "tongtou reconcile", "external action indeterminate"
	case "WAIT_HUMAN_PERMISSION":
		gate, next, reason = "SA-G3", "tongtou approve", "human permission required"
	case "FILE_LOCK_CONFLICT":
		reason = "file lock conflict"
	case "LEASE_DENIED":
		reason = "lease denied"
	default:
		return DiagnosticError{"UNKNOWN_ROUTE_STATUS", "SA-G3", "unclassified route state", "tongtou doctor"}
	}
	return DiagnosticError{code, gate, reason, next}
}
