package main

import (
	"context"
	"io"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

const (
	reportApp     = "A-JOB-01"
	reportConsole = "A-JOB-02"

	modeJob          = "job"
	modeProcessGroup = "process_group"
	modeFallback     = "fallback"

	// JobDeniedDiagnostic is the user-facing downgrade text.
	JobDeniedDiagnostic = "受系统策略限制，已切换为兼容回收方式"

	directChildShutdown = 3 * time.Second
	managedExecTimeout  = 30 * time.Second

	residualUnenumerated    = "unenumerated_grandchild"
	residualExternalConsole = "external_console"
	residualPIDReuse        = "pid_reuse"
	residualNotGuaranteed   = "not_guaranteed"
	residualClaimWithdrawn  = "claim_withdrawn"

	outcomeExited       = "exited"
	outcomeKilled       = "killed"
	outcomeSkippedReuse = "skipped_reuse"
	outcomeAlive        = "alive"
	outcomeUnknown      = "unknown"

	residualTerminateFailed  = "terminate_failed"
	residualIncompleteOutput = "incomplete_output"
)

var (
	errAlreadyExited   = errString("process already exited")
	errPIDReused       = errString("pid creation time mismatch")
	errJobPolicyDenied = errString("job policy denied")
	errWaitTimeout     = errString("wait timeout")
)

type errString string

func (e errString) Error() string { return string(e) }

// ProcIdentity is a pid plus the creation time captured for reuse checks.
type ProcIdentity struct {
	PID                int
	CreateTimeUnixNano int64
	Image              string
}

// AuditResidual records a process that this tree does not guarantee to reap.
type AuditResidual struct {
	Kind     string
	Detail   string
	Identity ProcIdentity
}

type directOutcome struct {
	Identity ProcIdentity
	Outcome  string
}

// AppJobReport is A-JOB-01. It is never merged with ConsoleJobReport.
type AppJobReport struct {
	Code                    string
	Mode                    string
	Diagnostic              string
	ResourceLimitsEnforced  bool
	Direct                  []directOutcome
	EnumeratedGrandchildren []ProcIdentity
	AuditResiduals          []AuditResidual
	ZeroOrphansInScope      bool
}

// ConsoleJobReport is A-JOB-02. ExternalConsoleGuaranteed stays false until a native Windows receipt exists.
type ConsoleJobReport struct {
	Code                      string
	Mode                      string
	Diagnostic                string
	ExternalConsoleGuaranteed bool
	Observed                  []ProcIdentity
	AuditResiduals            []AuditResidual
}

// TreeOptions configures one managed launch.
type TreeOptions struct {
	Seat        string
	command     *exec.Cmd
	preStart    func() error
	ctx         context.Context
	DenyJob     bool
	Grace       time.Duration
	ExecTimeout time.Duration
	Dir         string
	Env         []string
	Stdout      io.Writer
	Stderr      io.Writer
}

type treeRuntime interface {
	Done() <-chan struct{}
	Input() io.WriteCloser
	Reap(time.Time) bool
	Direct() ProcIdentity
	Mode() string
	Limits() bool
	Stamp(int64)
	CloseStdin() error
	WaitFor(time.Duration) error
	SignalGraceful() error
	ForceDirect() error
	ForceGroup() error
	Enumerate() (grand []ProcIdentity, consoles []ProcIdentity)
	Release()
	ExitError() error
	JoinOutputs(time.Duration)
	OutputIncomplete() bool
	NoteRegistered([]ProcIdentity)
}

// ManagedProcessTree is the shared Job / process-group / fallback handle.
type ManagedProcessTree struct {
	lease      *ipc.TreeLease
	identity   ipc.TreeIdentity
	deadline   time.Time
	rt         treeRuntime
	grace      time.Duration
	diagnostic string
	extras     []ProcIdentity

	mu   sync.Mutex
	once sync.Once
	app  AppJobReport
	con  ConsoleJobReport
}

var jobDenialHook atomic.Value

// SetJobDenialHook installs a process-wide denial predicate. A nil hook clears it.
// The hook is read before any Job API call so the downgrade path is deterministic.
func SetJobDenialHook(fn func() bool) {
	if fn == nil {
		jobDenialHook.Store(func() bool { return false })
		return
	}
	jobDenialHook.Store(fn)
}

func jobDeniedNow(opt TreeOptions) bool {
	if opt.DenyJob {
		return true
	}
	return hookTrue(&jobDenialHook)
}

var assignDenialHook atomic.Value

// SetAssignDenialHook forces the Windows AssignProcessToJobObject path to fail.
// A nil hook clears it. Tests must not run this in parallel with a launch.
func SetAssignDenialHook(fn func() bool) {
	if fn == nil {
		assignDenialHook.Store(func() bool { return false })
		return
	}
	assignDenialHook.Store(fn)
}

func assignDeniedNow() bool {
	return hookTrue(&assignDenialHook)
}

func hookTrue(v *atomic.Value) bool {
	loaded := v.Load()
	if loaded == nil {
		return false
	}
	fn, ok := loaded.(func() bool)
	return ok && fn != nil && fn()
}

func newManaged(rt treeRuntime, diagnostic string, grace time.Duration) *ManagedProcessTree {
	if grace <= 0 || grace > directChildShutdown {
		grace = directChildShutdown
	}
	return &ManagedProcessTree{rt: rt, diagnostic: diagnostic, grace: grace}
}

// UserDiagnostic returns the downgrade text captured at launch.
func (t *ManagedProcessTree) UserDiagnostic() string {
	if t == nil {
		return ""
	}
	return t.diagnostic
}

// Direct returns the registered leader identity.
func (t *ManagedProcessTree) Direct() ProcIdentity {
	return t.rt.Direct()
}

// StampCreateTime replaces the leader creation time used by later kill checks.
func (t *ManagedProcessTree) StampCreateTime(ns int64) {
	t.rt.Stamp(ns)
}

// NoteIdentity records an extra PID for audit, without granting signal rights.
func (t *ManagedProcessTree) NoteIdentity(id ProcIdentity) {
	t.mu.Lock()
	t.extras = append(t.extras, id)
	t.mu.Unlock()
}

// Shutdown is idempotent. The second call returns the same reports.
func (t *ManagedProcessTree) Shutdown() (AppJobReport, ConsoleJobReport) {
	t.once.Do(func() {
		t.mu.Lock()
		grace := t.grace
		diag := t.diagnostic
		extras := append([]ProcIdentity(nil), t.extras...)
		t.mu.Unlock()
		t.deadline = t.lease.BeginDrain(grace)
		app, con := t.finish(grace, diag, extras)
		t.lease.Finish(app.ZeroOrphansInScope)
		t.mu.Lock()
		t.app, t.con = app, con
		t.mu.Unlock()
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.app, t.con
}

// mayTerminate is true only when the live creation time matches the registered one.
// An unverified time or pid <= 1 fails closed.
func mayTerminate(pid int, expect, live int64, liveOK bool) bool {
	if pid <= 1 || expect == 0 || !liveOK || live != expect {
		return false
	}
	return true
}

func isExternalConsole(image string) bool {
	base := image
	for i := len(image) - 1; i >= 0; i-- {
		if image[i] == '/' || image[i] == '\\' {
			base = image[i+1:]
			break
		}
	}
	switch asciiLower(base) {
	case "conhost.exe", "openconsole.exe":
		return true
	default:
		return false
	}
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func setEnv(base []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	out = append(out, prefix+val)
	for _, e := range base {
		if len(e) >= len(prefix) && e[:len(prefix)] == prefix {
			continue
		}
		out = append(out, e)
	}
	return out
}

func splitEnumerated(parent int, kids []childProc) (grand, consoles []ProcIdentity) {
	for _, k := range kids {
		if k.PID <= 1 || k.PID == parent {
			continue
		}
		id := ProcIdentity{PID: k.PID, Image: k.Image}
		if k.BornOK && k.Born != 0 {
			id.CreateTimeUnixNano = k.Born
		}
		if isExternalConsole(k.Image) {
			consoles = append(consoles, id)
			continue
		}
		grand = append(grand, id)
	}
	return grand, consoles
}

type childProc struct {
	PID    int
	PPID   int
	Image  string
	Born   int64
	BornOK bool
}

// memberMatchesSnapshot accepts a pre-shutdown (PID, Born) hit, or a lineage
// that walks through living members to one. PPID==1 and an unregistered parent
// are not enough, including when Born is at or after the leader.
func memberMatchesSnapshot(m childProc, pgid int, leaderBorn int64, known []ProcIdentity, live map[int]childProc) bool {
	if m.PID <= 1 || m.PID == pgid || !m.BornOK || m.Born == 0 || leaderBorn == 0 || m.Born < leaderBorn {
		return false
	}
	if registeredBirth(known, m.PID) == m.Born {
		return true
	}
	return lineageFromRegistered(m, pgid, leaderBorn, known, live, 0)
}

func registeredBirth(known []ProcIdentity, pid int) int64 {
	for _, id := range known {
		if id.PID == pid && id.CreateTimeUnixNano != 0 {
			return id.CreateTimeUnixNano
		}
	}
	return 0
}

func lineageFromRegistered(m childProc, pgid int, leaderBorn int64, known []ProcIdentity, live map[int]childProc, depth int) bool {
	if depth >= 16 {
		return false
	}
	parent, ok := live[m.PPID]
	if !ok || parent.PID <= 1 || parent.PID == pgid || !parent.BornOK || parent.Born == 0 {
		return false
	}
	if parent.Born < leaderBorn || parent.Born > m.Born {
		return false
	}
	if registeredBirth(known, parent.PID) == parent.Born {
		return true
	}
	return lineageFromRegistered(parent, pgid, leaderBorn, known, live, depth+1)
}
