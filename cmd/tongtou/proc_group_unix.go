//go:build !windows

package main

import (
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type unixTree struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	pid        int
	born       int64
	mode       string
	mu         sync.Mutex
	waitErr    error
	done       chan struct{}
	registered []ProcIdentity
}

var _ treeRuntime = (*unixTree)(nil)

// LaunchManagedTree starts a process-group leader. DenyJob selects the fallback matrix.
func LaunchManagedTree(name string, args []string, opt TreeOptions) (*ManagedProcessTree, error) {
	if name == "" {
		return nil, errString("empty command")
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = opt.Dir
	if opt.Env != nil {
		cmd.Env = opt.Env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if opt.Stdout != nil {
		cmd.Stdout = opt.Stdout
	} else {
		cmd.Stdout = io.Discard
	}
	if opt.Stderr != nil {
		cmd.Stderr = opt.Stderr
	} else {
		cmd.Stderr = io.Discard
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	born := waitCreateTime(cmd.Process.Pid)
	mode := modeProcessGroup
	diag := ""
	if jobDeniedNow(opt) {
		mode = modeFallback
		diag = JobDeniedDiagnostic
	}
	u := &unixTree{
		cmd:   cmd,
		stdin: stdin,
		pid:   cmd.Process.Pid,
		born:  born,
		mode:  mode,
		done:  make(chan struct{}),
	}
	go u.wait()
	return newManaged(u, diag, opt.Grace), nil
}

func (u *unixTree) wait() {
	err := u.cmd.Wait()
	u.mu.Lock()
	u.waitErr = err
	u.mu.Unlock()
	close(u.done)
}

func (u *unixTree) ExitError() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.waitErr
}

func (u *unixTree) Direct() ProcIdentity {
	u.mu.Lock()
	born := u.born
	u.mu.Unlock()
	return ProcIdentity{PID: u.pid, CreateTimeUnixNano: born}
}

func (u *unixTree) Mode() string { return u.mode }

func (u *unixTree) Limits() bool { return false }

func (u *unixTree) Stamp(ns int64) {
	u.mu.Lock()
	u.born = ns
	u.mu.Unlock()
}

func (u *unixTree) CloseStdin() error {
	if u.stdin == nil {
		return nil
	}
	err := u.stdin.Close()
	u.stdin = nil
	return err
}

func (u *unixTree) WaitFor(d time.Duration) error {
	if u.exited() {
		return nil
	}
	if d < 0 {
		d = 0
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-u.done:
		return nil
	case <-timer.C:
		if u.exited() {
			return nil
		}
		return errWaitTimeout
	}
}

func (u *unixTree) exited() bool {
	select {
	case <-u.done:
		return true
	default:
		return false
	}
}

func (u *unixTree) SignalGraceful() error {
	return u.signal(syscall.SIGTERM, u.mode != modeFallback)
}

func (u *unixTree) ForceDirect() error {
	return u.signal(syscall.SIGKILL, false)
}

func (u *unixTree) ForceGroup() error {
	if u.mode == modeFallback {
		return u.ForceDirect()
	}
	return u.signal(syscall.SIGKILL, true)
}

func (u *unixTree) JoinOutputs(time.Duration) {}

func (u *unixTree) OutputIncomplete() bool { return false }

func (u *unixTree) signal(sig syscall.Signal, group bool) error {
	id := u.Direct()
	if id.PID <= 1 || id.CreateTimeUnixNano == 0 {
		return errPIDReused
	}
	live, ok := lookupProcessCreateTime(id.PID)
	alive := processAlive(id.PID)
	if alive {
		if !mayTerminate(id.PID, id.CreateTimeUnixNano, live, ok) {
			return errPIDReused
		}
	} else if ok && live != id.CreateTimeUnixNano {
		return errPIDReused
	} else if group {
		return u.signalRegisteredMembers(id.PID, id.CreateTimeUnixNano, sig)
	}
	pid := id.PID
	if group {
		pid = -pid
	}
	err := syscall.Kill(pid, sig)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

func (u *unixTree) NoteRegistered(ids []ProcIdentity) {
	u.mu.Lock()
	u.registered = mergeIdentities(u.registered, ids)
	u.mu.Unlock()
}

// signalRegisteredMembers signals only living members that hit the pre-shutdown
// snapshot or a chain from one. A reused PGID member is not signaled.
func (u *unixTree) signalRegisteredMembers(pgid int, leaderBorn int64, sig syscall.Signal) error {
	if !u.pgidHasVerifiedMember(pgid, leaderBorn) {
		return nil
	}
	u.mu.Lock()
	known := append([]ProcIdentity(nil), u.registered...)
	u.mu.Unlock()
	members, live := groupMembers(pgid)
	var first error
	for _, m := range members {
		if !memberMatchesSnapshot(m, pgid, leaderBorn, known, live) || !processAlive(m.PID) {
			continue
		}
		err := syscall.Kill(m.PID, sig)
		if err != nil && err != syscall.ESRCH && first == nil {
			first = err
		}
	}
	return first
}

func (u *unixTree) pgidHasVerifiedMember(pgid int, leaderBorn int64) bool {
	if pgid <= 1 || leaderBorn == 0 {
		return false
	}
	u.mu.Lock()
	known := append([]ProcIdentity(nil), u.registered...)
	u.mu.Unlock()
	members, live := groupMembers(pgid)
	for _, m := range members {
		if memberMatchesSnapshot(m, pgid, leaderBorn, known, live) && processAlive(m.PID) {
			return true
		}
	}
	return false
}

func groupMembers(pgid int) ([]childProc, map[int]childProc) {
	members := processesInGroup(pgid)
	live := make(map[int]childProc, len(members))
	for _, m := range members {
		if m.BornOK && m.Born != 0 {
			live[m.PID] = m
		}
	}
	return members, live
}

func (u *unixTree) Enumerate() ([]ProcIdentity, []ProcIdentity) {
	kids, err := enumerateChildren(u.pid)
	if err != nil {
		return nil, nil
	}
	return splitEnumerated(u.pid, kids)
}

func (u *unixTree) Release() {
	_ = u.CloseStdin()
}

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
