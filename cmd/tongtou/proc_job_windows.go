//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const jobProcessLimit = 64

var assignDenialConfirmed atomic.Uint32

type winTree struct {
	pid       int
	born      int64
	mode      string
	limits    bool
	process   windows.Handle
	thread    windows.Handle
	job       windows.Handle
	members   []windows.Handle // wait-only handles owned by Shutdown
	stdinW    *os.File
	pipeR     []*os.File
	pipes     *sync.WaitGroup
	joinOnce  sync.Once
	outputCut bool
	mu        sync.Mutex
	waiting   bool
	waitErr   error
	done      chan struct{}
}

var _ treeRuntime = (*winTree)(nil)

// The job is anonymous and non-inheritable. Only the three standard handles
// may cross CreateProcess, and the child never runs outside this job.
func launchPlatformTree(name string, args []string, opt TreeOptions) (*ManagedProcessTree, error) {
	if hookTrue(&jobDenialHook) {
		return nil, errJobPolicyDenied
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create private job: %w", err)
	}
	if err := applyJobLimits(job); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("secure private job: %w", err)
	}
	child, err := createProcess(name, args, opt)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	child.job = job
	resume := func() error {
		if opt.ctx != nil && opt.ctx.Err() != nil {
			return opt.ctx.Err()
		}
		return child.resume()
	}
	if err := admitSuspended(child.assign, child.verifyBinding, resume, child.confirmTerminated); err != nil {
		return nil, err
	}
	child.mode, child.limits = modeJob, true
	diag := ""
	if opt.DenyJob {
		// The explicit legacy reporting test also stays inside a real job.
		child.mode, child.limits, diag = modeFallback, false, JobDeniedDiagnostic
	}
	child.armWaiter()
	return newManaged(child, diag, opt.Grace), nil
}

func (w *winTree) assign() error {
	if assignDeniedNow() {
		return errJobPolicyDenied
	}
	if err := windows.AssignProcessToJobObject(w.job, w.process); err != nil {
		return fmt.Errorf("%w: AssignProcessToJobObject: %w", errJobPolicyDenied, err)
	}
	return nil
}

func (w *winTree) verifyBinding() error {
	w.born, _ = creationOf(w.process)
	if !w.identityMatches(w.Direct()) {
		return errPIDReused
	}
	ids, err := jobMembers(w.job)
	if err != nil {
		return err
	}
	if len(ids) != 1 || ids[0] != uintptr(w.pid) {
		return errString("suspended leader not confirmed in private job")
	}
	return nil
}

func (w *winTree) resume() error {
	previous, err := windows.ResumeThread(w.thread)
	if err != nil {
		return err
	}
	if previous != 1 {
		return errString("unexpected thread suspend count")
	}
	return nil
}

func (w *winTree) confirmTerminated() error {
	defer w.Release()
	killErr := windows.TerminateProcess(w.process, 1)
	event, waitErr := windows.WaitForSingleObject(w.process, 2000)
	if waitErr != nil || event != windows.WAIT_OBJECT_0 {
		w.closePipeReads()
		return errors.Join(errGroupUnconfirmed, errString("suspended child termination unconfirmed"), killErr, waitErr)
	}
	assignDenialConfirmed.Add(1)
	return nil
}

func applyJobLimits(job windows.Handle) error {
	if err := windows.SetHandleInformation(job, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		return err
	}
	flags := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS)
	if err := setJobLimit(job, flags, jobProcessLimit); err != nil {
		return err
	}
	if !jobLimitsConfirmed(job) {
		return errString("job limits not confirmed")
	}
	return nil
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
	escape := uint32(windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK)
	return flags&want == want && flags&escape == 0 && got.BasicLimitInformation.ActiveProcessLimit == jobProcessLimit
}

func isAccessDenied(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

func (w *winTree) armWaiter() {
	// Release keeps the process handle open until the waiter stops using it.
	watch := w.process
	w.waiting = true
	go func() {
		event, exitErr := windows.WaitForSingleObject(watch, windows.INFINITE)
		var code uint32
		if exitErr == nil && event != windows.WAIT_OBJECT_0 {
			exitErr = errGroupUnconfirmed
		}
		if exitErr == nil {
			exitErr = windows.GetExitCodeProcess(watch, &code)
			if exitErr == nil && code != 0 {
				exitErr = exitStatusError{code: int(code)}
			}
		}
		w.mu.Lock()
		w.waitErr = exitErr
		w.mu.Unlock()
		close(w.done)
	}()
}

func (w *winTree) Done() <-chan struct{} { return w.done }
func (w *winTree) Input() io.WriteCloser { return w.stdinW }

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
	return w.stdinW.Close()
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
	if !w.identityMatches(w.Direct()) || w.exited() {
		return errPIDReused
	}
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(w.pid))
}

func (w *winTree) ForceDirect() error {
	if !w.identityMatches(w.Direct()) {
		return errPIDReused
	}
	return windows.TerminateProcess(w.process, 1)
}

func (w *winTree) ForceGroup() error {
	if w.job == 0 || !w.identityMatches(w.Direct()) {
		return errPIDReused
	}
	// Always terminate the job, even if we cannot confirm every exit.
	pinErr := w.pinJobMembers()
	return errors.Join(pinErr, windows.TerminateJobObject(w.job, 1))
}

func (w *winTree) identityMatches(id ProcIdentity) bool {
	if id.PID <= 4 || id.CreateTimeUnixNano == 0 || w.process == 0 {
		return false
	}
	pid, err := windows.GetProcessId(w.process)
	born, ok := creationOf(w.process)
	return err == nil && int(pid) == id.PID && ok && born == id.CreateTimeUnixNano
}

func (w *winTree) OutputIncomplete() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.outputCut
}

func (w *winTree) Release() {
	for _, h := range w.members {
		_ = windows.CloseHandle(h)
	}
	w.members = nil
	if w.job != 0 {
		_ = windows.CloseHandle(w.job)
		w.job = 0
	}
	if w.thread != 0 {
		_ = windows.CloseHandle(w.thread)
		w.thread = 0
	}
	if w.process != 0 {
		h := w.process
		if w.waiting && !w.exited() {
			go func() {
				<-w.done
				_ = windows.CloseHandle(h)
			}()
		} else {
			_ = windows.CloseHandle(h)
		}
		w.process = 0
	}
	_ = w.CloseStdin()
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
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return isAccessDenied(err)
	}
	defer windows.CloseHandle(h)
	event, err := windows.WaitForSingleObject(h, 0)
	return err != nil || event != windows.WAIT_OBJECT_0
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
