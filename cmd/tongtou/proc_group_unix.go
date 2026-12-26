//go:build !windows

package main

import (
	"io"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type unixTree struct {
	cmd              *exec.Cmd
	leader           *os.Process
	stdin            *os.File
	pid              int
	born, captured   int64
	kernelBirth      bool
	mode             string
	mu               sync.Mutex
	sealed, stopping bool
	send             func(int, syscall.Signal) error
	waitErr          error
	done             chan struct{}
	observed         error
	pumps            sync.WaitGroup
	readers          []*os.File
	cut              atomic.Bool
}

var _ treeRuntime = (*unixTree)(nil)

// Keep sole ownership of Wait until the last modifying signal. Even if the
// leader exits immediately its unreaped PID pins the original process group.
func launchPlatformTree(name string, args []string, opt TreeOptions) (*ManagedProcessTree, error) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return nil, errString("process group observation unsupported")
	}
	if name == "" {
		return nil, errString("empty command")
	}
	cmd := opt.command
	if cmd == nil {
		cmd = exec.Command(name, args...)
		cmd.Dir, cmd.Env = opt.Dir, opt.Env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	u := &unixTree{cmd: cmd, mode: modeProcessGroup, done: make(chan struct{}), send: syscall.Kill}
	diag := ""
	if jobDeniedNow(opt) {
		u.mode, diag = modeFallback, JobDeniedDiagnostic
	}
	if err := u.start(opt); err != nil {
		return nil, err
	}
	u.leader = cmd.Process
	u.pid = u.leader.Pid
	// A birth signature from before Start remains valid only with this
	// unreaped *os.Process when the kernel has no timestamp for a zombie.
	if born, ok := lookupProcessCreateTime(u.pid); ok && born != 0 {
		u.captured, u.kernelBirth = born, true
	}
	u.born = u.captured
	go func() {
		u.observed = observeLeader(u.pid)
		close(u.done)
	}()
	return newManaged(u, diag, opt.Grace), nil
}

// Own all pipe ends explicitly. cmd.Wait never waits for descendants
// retaining a pipe or for a blocked stdin copy.
func (u *unixTree) start(opt TreeOptions) error {
	in, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer in.Close()
	u.stdin = writer
	u.cmd.Stdin = in
	u.cmd.Stdout, u.cmd.Stderr = nil, nil
	var writers []*os.File
	defer func() {
		for _, w := range writers {
			_ = w.Close()
		}
	}()
	for i, dst := range []io.Writer{opt.Stdout, opt.Stderr} {
		if dst == nil {
			continue
		}
		if i == 1 && opt.Stdout != nil && reflect.ValueOf(opt.Stdout).Comparable() && opt.Stdout == dst {
			u.cmd.Stderr = u.cmd.Stdout
			continue
		}
		r, w, err := os.Pipe()
		if err != nil {
			_ = writer.Close()
			return err
		}
		u.readers = append(u.readers, r)
		writers = append(writers, w)
		if i == 0 {
			u.cmd.Stdout = w
		} else {
			u.cmd.Stderr = w
		}
		u.pumps.Go(func() {
			defer r.Close()
			if err := copyTreeOutput(dst, r); err != nil {
				u.cut.Store(true)
			}
		})
	}
	u.captured = time.Now().UnixNano()
	if err := u.cmd.Start(); err != nil {
		_ = writer.Close()
		return err
	}
	return nil
}

func (u *unixTree) Done() <-chan struct{} { return u.done }
func (u *unixTree) Input() io.WriteCloser { return u.stdin }
func (u *unixTree) ExitError() error      { u.mu.Lock(); defer u.mu.Unlock(); return u.waitErr }
func (u *unixTree) Direct() ProcIdentity {
	u.mu.Lock()
	defer u.mu.Unlock()
	return ProcIdentity{PID: u.pid, CreateTimeUnixNano: u.born}
}
func (u *unixTree) Mode() string      { return u.mode }
func (u *unixTree) Limits() bool      { return false }
func (u *unixTree) Stamp(ns int64)    { u.mu.Lock(); u.born = ns; u.mu.Unlock() }
func (u *unixTree) CloseStdin() error { return u.stdin.Close() }

func (u *unixTree) WaitFor(d time.Duration) error {
	select {
	case <-u.done:
		return u.observed
	default:
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-u.done:
		return u.observed
	case <-timer.C:
		return errWaitTimeout
	}
}

func (u *unixTree) SignalGraceful() error { return u.signal(syscall.SIGTERM, u.mode != modeFallback) }
func (u *unixTree) ForceDirect() error    { return u.signal(syscall.SIGKILL, false) }
func (u *unixTree) ForceGroup() error     { return u.signal(syscall.SIGKILL, true) }

func (u *unixTree) signal(sig syscall.Signal, group bool) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sealed || u.pid <= 1 || u.cmd.Process != u.leader || u.leader.Pid != u.pid ||
		u.born == 0 || u.born != u.captured || u.pid == syscall.Getpgrp() {
		return errPIDReused
	}
	if u.kernelBirth {
		if now, ok := lookupProcessCreateTime(u.pid); ok && now != u.born {
			return errPIDReused
		}
	}
	if sig == syscall.SIGSTOP || sig == syscall.SIGCONT {
		if u.stopping {
			return errAlreadyExited
		}
	} else {
		u.stopping = true
	}
	pid := u.pid
	if group {
		pid = -pid
	}
	err := u.send(pid, sig)
	// Darwin may report EPERM for a zombie-only group. Reap still
	// requires an independent ESRCH before reporting zero.
	if sig == syscall.SIGKILL && (err == syscall.ESRCH || group && err == syscall.EPERM) {
		return nil
	}
	return err
}

func (u *unixTree) Reap(deadline time.Time) bool {
	u.mu.Lock()
	u.sealed = true
	u.mu.Unlock()
	reaped := make(chan bool, 1)
	go func() {
		<-u.done
		err := u.cmd.Wait()
		u.mu.Lock()
		u.waitErr = err
		u.mu.Unlock()
		reaped <- u.observed == nil && u.cmd.ProcessState != nil
	}()
	select {
	case ok := <-reaped:
		if !ok {
			return false
		}
	case <-time.After(time.Until(deadline)):
		return false
	}
	for time.Now().Before(deadline) {
		if syscall.Kill(-u.pid, 0) == syscall.ESRCH {
			return true
		}
		time.Sleep(min(10*time.Millisecond, time.Until(deadline)))
	}
	return false
}

func (u *unixTree) JoinOutputs(limit time.Duration) {
	if len(u.readers) == 0 {
		return
	}
	if drainWithin(limit, u.pumps.Wait, func() {
		for _, r := range u.readers {
			_ = r.Close()
		}
	}) {
		u.cut.Store(true)
	}
}

func (u *unixTree) OutputIncomplete() bool        { return u.cut.Load() }
func (u *unixTree) NoteRegistered([]ProcIdentity) {}
func (u *unixTree) Enumerate() ([]ProcIdentity, []ProcIdentity) {
	kids, _ := enumerateChildren(u.pid)
	return splitEnumerated(u.pid, kids)
}
func (u *unixTree) Release() { _ = u.CloseStdin() }

func terminatePID(pid int, expect int64) error {
	live, ok := lookupProcessCreateTime(pid)
	if !mayTerminate(pid, expect, live, ok) {
		return errPIDReused
	}
	err := syscall.Kill(pid, syscall.SIGKILL)
	if err == syscall.ESRCH {
		return errAlreadyExited
	}
	return err
}

func processAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil || err == syscall.EPERM {
		return true
	}
	return false
}

func waitCreateTime(pid int) int64 {
	deadline := time.Now().Add(200 * time.Millisecond)
	for {
		born, ok := lookupProcessCreateTime(pid)
		if ok && born != 0 {
			return born
		}
		if time.Now().After(deadline) {
			return 0
		}
		time.Sleep(5 * time.Millisecond)
	}
}
