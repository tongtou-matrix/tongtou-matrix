package main

import (
	"io"
	"sync"
	"sync/atomic"
	"time"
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

	residualUnenumerated    = "unenumerated_grandchild"
	residualExternalConsole = "external_console"
	residualPIDReuse        = "pid_reuse"
	residualNotGuaranteed   = "not_guaranteed"
	residualClaimWithdrawn  = "claim_withdrawn"

	outcomeExited       = "exited"
	outcomeKilled       = "killed"
	outcomeSkippedReuse = "skipped_reuse"
	outcomeAlive        = "alive"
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
	DenyJob bool
	Grace   time.Duration
	Dir     string
	Env     []string
	Stdout  io.Writer
	Stderr  io.Writer
}

type treeRuntime interface {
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
}

// ManagedProcessTree is the shared Job / process-group / fallback handle.
type ManagedProcessTree struct {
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
	v := jobDenialHook.Load()
	if v == nil {
		return false
	}
	fn, ok := v.(func() bool)
	return ok && fn != nil && fn()
}

func newManaged(rt treeRuntime, diagnostic string, grace time.Duration) *ManagedProcessTree {
	if grace <= 0 {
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

// NoteIdentity registers an extra pid that is killed only when its creation time still matches.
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
		app, con := t.finish(grace, diag, extras)
		t.mu.Lock()
		t.app, t.con = app, con
		t.mu.Unlock()
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.app, t.con
}

func (t *ManagedProcessTree) finish(grace time.Duration, diag string, extras []ProcIdentity) (AppJobReport, ConsoleJobReport) {
	mode := t.rt.Mode()
	leader := t.rt.Direct()
	deadline := time.Now().Add(grace)
	_ = t.rt.CloseStdin()
	poll := 50 * time.Millisecond
	if poll > grace {
		poll = grace / 4
		if poll < 0 {
			poll = 0
		}
	}
	exited := t.rt.WaitFor(poll) == nil
	if !exited {
		_ = t.rt.SignalGraceful()
		remain := time.Until(deadline)
		if remain < 0 {
			remain = 0
		}
		exited = t.rt.WaitFor(remain) == nil
	}
	forced := false
	if !exited {
		var err error
		if mode == modeFallback {
			err = t.rt.ForceDirect()
		} else {
			err = t.rt.ForceGroup()
		}
		forced = err == nil
		_ = t.rt.WaitFor(2 * time.Second)
	}

	grands, consoles := t.rt.Enumerate()
	if mode == modeFallback {
		for _, g := range grands {
			_ = terminatePID(g.PID, g.CreateTimeUnixNano)
		}
	}
	for _, extra := range extras {
		if extra.PID == leader.PID {
			continue
		}
		live, ok := lookupProcessCreateTime(extra.PID)
		if mayTerminate(extra.PID, extra.CreateTimeUnixNano, live, ok) {
			_ = terminatePID(extra.PID, extra.CreateTimeUnixNano)
		}
	}

	direct := []directOutcome{{Identity: leader, Outcome: leaderOutcome(leader, forced)}}
	for _, extra := range extras {
		if extra.PID == leader.PID {
			continue
		}
		direct = append(direct, directOutcome{Identity: extra, Outcome: extraOutcome(extra)})
	}

	app := AppJobReport{
		Code:                    reportApp,
		Mode:                    mode,
		Diagnostic:              diag,
		ResourceLimitsEnforced:  t.rt.Limits() && mode == modeJob,
		Direct:                  direct,
		EnumeratedGrandchildren: grands,
		ZeroOrphansInScope:      scopeClean(direct),
	}
	if mode == modeFallback {
		app.AuditResiduals = append(app.AuditResiduals, AuditResidual{
			Kind:   residualUnenumerated,
			Detail: residualNotGuaranteed,
		})
	}
	for _, d := range direct {
		if d.Outcome == outcomeSkippedReuse {
			app.AuditResiduals = append(app.AuditResiduals, AuditResidual{
				Kind:     residualPIDReuse,
				Detail:   residualNotGuaranteed,
				Identity: d.Identity,
			})
		}
	}

	consoleDetail := residualClaimWithdrawn
	if mode == modeFallback {
		consoleDetail = residualNotGuaranteed
	}
	con := ConsoleJobReport{
		Code:                      reportConsole,
		Mode:                      mode,
		Diagnostic:                diag,
		ExternalConsoleGuaranteed: false,
		Observed:                  consoles,
		AuditResiduals: []AuditResidual{{
			Kind:   residualExternalConsole,
			Detail: consoleDetail,
		}},
	}
	t.rt.Release()
	return app, con
}

func leaderOutcome(id ProcIdentity, forced bool) string {
	live, ok := lookupProcessCreateTime(id.PID)
	alive := processAlive(id.PID)
	if alive && !mayTerminate(id.PID, id.CreateTimeUnixNano, live, ok) {
		return outcomeSkippedReuse
	}
	if alive {
		return outcomeAlive
	}
	if forced {
		return outcomeKilled
	}
	return outcomeExited
}

func extraOutcome(id ProcIdentity) string {
	live, ok := lookupProcessCreateTime(id.PID)
	alive := processAlive(id.PID)
	if alive && !mayTerminate(id.PID, id.CreateTimeUnixNano, live, ok) {
		return outcomeSkippedReuse
	}
	if alive {
		return outcomeAlive
	}
	if mayTerminate(id.PID, id.CreateTimeUnixNano, live, ok) {
		return outcomeExited
	}
	if !alive {
		return outcomeExited
	}
	return outcomeAlive
}

func scopeClean(direct []directOutcome) bool {
	if len(direct) == 0 {
		return false
	}
	for _, d := range direct {
		switch d.Outcome {
		case outcomeExited, outcomeKilled, outcomeSkippedReuse:
		default:
			return false
		}
	}
	return true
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
		born, ok := lookupProcessCreateTime(k.PID)
		id := ProcIdentity{PID: k.PID, Image: k.Image}
		if ok {
			id.CreateTimeUnixNano = born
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
	PID   int
	Image string
}
