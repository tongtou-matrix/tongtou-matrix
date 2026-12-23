//go:build windows

package main

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const stillActive uint32 = 259

var assignDenialConfirmed atomic.Uint32

type winTree struct {
	pid       int
	born      int64
	mode      string
	limits    bool
	process   windows.Handle
	thread    windows.Handle
	job       windows.Handle
	stdinW    *os.File
	extra     []*os.File
	pipeR     []*os.File
	pipes     *sync.WaitGroup
	joinOnce  sync.Once
	outputCut bool
	mu        sync.Mutex
	once      sync.Once
	waitErr   error
	done      chan struct{}
}

var _ treeRuntime = (*winTree)(nil)

// LaunchManagedTree prefers a nested Job, then the denial matrix.
// Attribute-list order is a candidate; this seat has not measured it on Windows.
func LaunchManagedTree(name string, args []string, opt TreeOptions) (*ManagedProcessTree, error) {
	if jobDeniedNow(opt) {
		return startWinFallback(name, args, opt)
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		if isAccessDenied(err) {
			return startWinFallback(name, args, opt)
		}
		return nil, err
	}
	enforced, err := applyJobLimits(job)
	if err != nil {
		_ = windows.CloseHandle(job)
		if isAccessDenied(err) {
			return startWinFallback(name, args, opt)
		}
		return nil, err
	}
	child, err := spawnIntoJob(job, name, args, opt, enforced)
	if err != nil {
		_ = windows.CloseHandle(job)
		if err == errJobPolicyDenied {
			return startWinFallback(name, args, opt)
		}
		return nil, err
	}
	child.job = job
	return newManaged(child, "", opt.Grace), nil
}

func startWinFallback(name string, args []string, opt TreeOptions) (*ManagedProcessTree, error) {
	child, err := createProcess(name, args, opt, processSpec{})
	if err != nil {
		return nil, err
	}
	child.mode = modeFallback
	child.captureBorn()
	child.armWaiter()
	return newManaged(child, JobDeniedDiagnostic, opt.Grace), nil
}

func spawnIntoJob(job windows.Handle, name string, args []string, opt TreeOptions, limits bool) (*winTree, error) {
	if assignDeniedNow() {
		child, err := createProcess(name, args, opt, processSpec{suspended: true})
		if err != nil {
			return nil, err
		}
		if err := confirmTerminated(child); err != nil {
			return nil, err
		}
		return nil, errJobPolicyDenied
	}
	child, err := createProcess(name, args, opt, processSpec{job: job, jobList: true, suspended: true})
	if err != nil {
		child, err = createProcess(name, args, opt, processSpec{suspended: true})
		if err != nil {
			return nil, err
		}
		aerr := windows.AssignProcessToJobObject(job, child.process)
		if aerr != nil {
			if terr := confirmTerminated(child); terr != nil {
				return nil, terr
			}
			if isAccessDenied(aerr) {
				return nil, errJobPolicyDenied
			}
			return nil, aerr
		}
	}
	if _, rerr := windows.ResumeThread(child.thread); rerr != nil {
		if terr := confirmTerminated(child); terr != nil {
			return nil, terr
		}
		return nil, rerr
	}
	child.mode = modeJob
	child.limits = limits
	child.captureBorn()
	child.armWaiter()
	return child, nil
}

func confirmTerminated(child *winTree) error {
	if child == nil || child.process == 0 {
		return errString("suspended child termination unconfirmed")
	}
	if err := windows.TerminateProcess(child.process, 1); err != nil {
		child.Release()
		return err
	}
	ev, werr := windows.WaitForSingleObject(child.process, 2000)
	child.Release()
	if werr != nil || ev != windows.WAIT_OBJECT_0 {
		return errString("suspended child termination unconfirmed")
	}
	assignDenialConfirmed.Add(1)
	return nil
}

func applyJobLimits(job windows.Handle) (bool, error) {
	both := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS)
	if err := setJobLimit(job, both, 64); err != nil {
		if err2 := setJobLimit(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, 0); err2 != nil {
			return false, err2
		}
		return false, nil
	}
	return jobLimitsConfirmed(job), nil
}

func setJobLimit(job windows.Handle, flags, active uint32) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = flags
	info.BasicLimitInformation.ActiveProcessLimit = active
	_, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	runtime.KeepAlive(&info)
	return err
}

func jobLimitsConfirmed(job windows.Handle) bool {
	var got windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&got)),
		uint32(unsafe.Sizeof(got)),
		nil,
	)
	runtime.KeepAlive(&got)
	if err != nil {
		return false
	}
	want := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS)
	flags := got.BasicLimitInformation.LimitFlags
	return flags&want == want && got.BasicLimitInformation.ActiveProcessLimit == 64
}

func isAccessDenied(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

func (w *winTree) captureBorn() {
	if w.process == 0 {
		return
	}
	if ns, ok := creationOf(w.process); ok {
		w.mu.Lock()
		w.born = ns
		w.mu.Unlock()
	}
}

func (w *winTree) armWaiter() {
	if w.done == nil {
		w.done = make(chan struct{})
	}
	proc := w.process
	watch := proc
	if proc != 0 {
		var dup windows.Handle
		err := windows.DuplicateHandle(windows.CurrentProcess(), proc, windows.CurrentProcess(), &dup, 0, false, windows.DUPLICATE_SAME_ACCESS)
		if err == nil {
			watch = dup
		}
	}
	go func() {
		var exitErr error
		if watch != 0 {
			_, _ = windows.WaitForSingleObject(watch, windows.INFINITE)
			var code uint32
			if err := windows.GetExitCodeProcess(watch, &code); err != nil {
				exitErr = err
			} else if code != 0 {
				exitErr = exitStatusError{code: int(code)}
			}
			if watch != proc {
				_ = windows.CloseHandle(watch)
			}
		}
		w.mu.Lock()
		w.waitErr = exitErr
		w.mu.Unlock()
		w.once.Do(func() { close(w.done) })
	}()
}

func (w *winTree) ExitError() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.waitErr
}

func (w *winTree) Direct() ProcIdentity {
	w.mu.Lock()
	born := w.born
	w.mu.Unlock()
	return ProcIdentity{PID: w.pid, CreateTimeUnixNano: born}
}

func (w *winTree) Mode() string { return w.mode }
func (w *winTree) Limits() bool { return w.limits }
func (w *winTree) Stamp(ns int64) {
	w.mu.Lock()
	w.born = ns
	w.mu.Unlock()
}

func (w *winTree) CloseStdin() error {
	if w.stdinW == nil {
		return nil
	}
	err := w.stdinW.Close()
	w.stdinW = nil
	return err
}

func (w *winTree) WaitFor(d time.Duration) error {
	if w.exited() {
		return nil
	}
	if d < 0 {
		d = 0
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-w.done:
		return nil
	case <-timer.C:
		if w.exited() {
			return nil
		}
		return errWaitTimeout
	}
}

func (w *winTree) exited() bool {
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}

func (w *winTree) SignalGraceful() error {
	id := w.Direct()
	live, ok := creationOf(w.process)
	if w.process == 0 || !ok {
		live, ok = lookupProcessCreateTime(id.PID)
	}
	if id.PID <= 4 || !mayTerminate(id.PID, id.CreateTimeUnixNano, live, ok) {
		return errPIDReused
	}
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(id.PID))
}

func (w *winTree) ForceDirect() error {
	return terminatePID(w.pid, w.Direct().CreateTimeUnixNano)
}

func (w *winTree) ForceGroup() error {
	if w.mode == modeFallback || w.job == 0 {
		if w.exited() {
			return nil
		}
		return w.ForceDirect()
	}
	if !w.identityMatches(w.Direct()) {
		return errPIDReused
	}
	err := windows.TerminateJobObject(w.job, 1)
	_ = windows.CloseHandle(w.job)
	w.job = 0
	return err
}

func (w *winTree) identityMatches(id ProcIdentity) bool {
	if id.PID <= 4 || id.CreateTimeUnixNano == 0 || w.process == 0 {
		return false
	}
	born, ok := creationOf(w.process)
	return ok && born == id.CreateTimeUnixNano
}

func (w *winTree) Enumerate() ([]ProcIdentity, []ProcIdentity) {
	kids, err := enumerateChildren(w.pid)
	if err != nil {
		return nil, nil
	}
	leaderBorn := w.Direct().CreateTimeUnixNano
	kept := make([]childProc, 0, len(kids))
	for _, k := range kids {
		if leaderBorn == 0 || !k.BornOK || k.Born < leaderBorn {
			continue
		}
		kept = append(kept, k)
	}
	return splitEnumerated(w.pid, kept)
}

func (w *winTree) OutputIncomplete() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.outputCut
}

func (w *winTree) Release() {
	if w.job != 0 {
		_ = windows.CloseHandle(w.job)
		w.job = 0
	}
	if w.thread != 0 {
		_ = windows.CloseHandle(w.thread)
		w.thread = 0
	}
	if w.process != 0 {
		_ = windows.CloseHandle(w.process)
		w.process = 0
	}
	_ = w.CloseStdin()
	for _, f := range w.extra {
		if f != nil {
			_ = f.Close()
		}
	}
	w.extra = nil
}

func terminatePID(pid int, expect int64) error {
	if pid <= 4 || pid == os.Getpid() || pid == os.Getppid() || expect == 0 {
		return errPIDReused
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	born, ok := creationOf(h)
	if !ok || born != expect {
		return errPIDReused
	}
	return windows.TerminateProcess(h, 1)
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return isAccessDenied(err)
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == stillActive
}

func lookupProcessCreateTime(pid int) (int64, bool) {
	if pid <= 4 {
		return 0, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	return creationOf(h)
}

func creationOf(h windows.Handle) (int64, bool) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return 0, false
	}
	ns := created.Nanoseconds()
	if ns == 0 {
		return 0, false
	}
	return ns, true
}

func enumerateChildren(parent int) ([]childProc, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil, err
	}
	var out []childProc
	for {
		if child, ok := childFromSnapshot(pe, parent); ok {
			out = append(out, child)
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return out, nil
}

func childFromSnapshot(pe windows.ProcessEntry32, parent int) (childProc, bool) {
	pid := int(pe.ProcessID)
	if pid <= 4 || int(pe.ParentProcessID) != parent {
		return childProc{}, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID)
	if err != nil {
		return childProc{}, false
	}
	born, ok := creationOf(h)
	_ = windows.CloseHandle(h)
	if !ok || !toolhelpParentIs(pid, parent) {
		return childProc{}, false
	}
	return childProc{
		PID:    pid,
		PPID:   parent,
		Image:  windows.UTF16ToString(pe.ExeFile[:]),
		Born:   born,
		BornOK: true,
	}, true
}
