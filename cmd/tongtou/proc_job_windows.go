//go:build windows

package main

import (
	"errors"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type winTree struct {
	pid     int
	born    int64
	mode    string
	limits  bool
	process windows.Handle
	thread  windows.Handle
	job     windows.Handle
	stdinW  *os.File
	extra   []*os.File
	mu      sync.Mutex
	once    sync.Once
	done    chan struct{}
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
	if err := applyKillOnJobClose(job); err != nil {
		_ = windows.CloseHandle(job)
		if isAccessDenied(err) {
			return startWinFallback(name, args, opt)
		}
		return nil, err
	}
	child, err := spawnIntoJob(job, name, args, opt)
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

func spawnIntoJob(job windows.Handle, name string, args []string, opt TreeOptions) (*winTree, error) {
	child, err := createProcess(name, args, opt, processSpec{job: job, jobList: true, suspended: true})
	if err != nil {
		child, err = createProcess(name, args, opt, processSpec{suspended: true})
		if err != nil {
			return nil, err
		}
		if aerr := windows.AssignProcessToJobObject(job, child.process); aerr != nil {
			_ = windows.TerminateProcess(child.process, 1)
			child.Release()
			if isAccessDenied(aerr) {
				return nil, errJobPolicyDenied
			}
			return nil, aerr
		}
	}
	if _, rerr := windows.ResumeThread(child.thread); rerr != nil {
		_ = windows.TerminateProcess(child.process, 1)
		child.Release()
		return nil, rerr
	}
	child.mode = modeJob
	child.limits = true
	child.captureBorn()
	child.armWaiter()
	return child, nil
}

func applyKillOnJobClose(job windows.Handle) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	return err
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
	go func() {
		if proc != 0 {
			_, _ = windows.WaitForSingleObject(proc, windows.INFINITE)
		}
		w.once.Do(func() { close(w.done) })
	}()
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
	if w.pid <= 4 {
		return errPIDReused
	}
	// Ctrl-break needs a console. Failure is non-fatal; force follows.
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(w.pid))
}

func (w *winTree) ForceDirect() error {
	return terminatePID(w.pid, w.Direct().CreateTimeUnixNano)
}

func (w *winTree) ForceGroup() error {
	if w.mode == modeFallback || w.job == 0 {
		return w.ForceDirect()
	}
	born, ok := creationOf(w.process)
	if !ok || born != w.Direct().CreateTimeUnixNano {
		return errPIDReused
	}
	err := windows.TerminateJobObject(w.job, 1)
	_ = windows.CloseHandle(w.job)
	w.job = 0
	return err
}

func (w *winTree) Enumerate() ([]ProcIdentity, []ProcIdentity) {
	kids, err := enumerateChildren(w.pid)
	if err != nil {
		return nil, nil
	}
	return splitEnumerated(w.pid, kids)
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
		return err == windows.ERROR_ACCESS_DENIED
	}
	_ = windows.CloseHandle(h)
	return true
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
		if int(pe.ParentProcessID) == parent && int(pe.ProcessID) > 4 {
			out = append(out, childProc{
				PID:   int(pe.ProcessID),
				Image: windows.UTF16ToString(pe.ExeFile[:]),
			})
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return out, nil
}
