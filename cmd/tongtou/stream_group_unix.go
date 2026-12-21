//go:build darwin || linux

package main

import (
	"context"

	"os/exec"
	"sync"
	"syscall"
	"time"
)

// The unreaped leader pins the PGID. All modifying signals, including
// peer pause/resume, must pass this gate before the sole Wait starts.
type ownedGroup struct {
	mu                       sync.Mutex
	pid                      int
	closed, stopping, paused bool
	send                     func(int, syscall.Signal) error
}

func startOwned(ctx context.Context, cmd *exec.Cmd) (*ownedGroup, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd.Cancel = nil
	cmd.WaitDelay = 0
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return newOwnedGroup(cmd.Process.Pid), nil
}

func newOwnedGroup(pid int) *ownedGroup {
	return &ownedGroup{pid: pid, send: syscall.Kill}
}

func (g *ownedGroup) signalLocked(sig syscall.Signal) bool {
	if g.closed || g.pid <= 1 || g.pid == syscall.Getpgrp() {
		return false
	}
	err := g.send(-g.pid, sig)
	return err == nil || err == syscall.ESRCH && sig == syscall.SIGKILL
}

func (g *ownedGroup) suspend(pause bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopping || g.closed {
		return false
	}
	sig := syscall.SIGCONT
	if pause {
		sig = syscall.SIGSTOP
	}
	if !g.signalLocked(sig) {
		return false
	}
	g.paused = pause
	return true
}

func (g *ownedGroup) abort() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.stopping {
		g.stopping = true
		g.signalLocked(syscall.SIGKILL)
	}
}

func (g *ownedGroup) terminate() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopping {
		return
	}
	g.stopping = true
	if g.paused {
		g.signalLocked(syscall.SIGKILL)
		return
	}
	g.signalLocked(syscall.SIGTERM)
}

func (g *ownedGroup) wait(ctx context.Context, cmd *exec.Cmd) (error, bool) {
	exited := make(chan error, 1)
	go func() { exited <- observeLeader(g.pid) }()
	var observed error
	select {
	case observed = <-exited:
	case <-ctx.Done():
		g.terminate()
		select {
		case observed = <-exited:
		case <-time.After(time.Second):
			g.mu.Lock()
			g.signalLocked(syscall.SIGKILL)
			g.mu.Unlock()
			observed = <-exited
		}
	}
	// A leader may exit while descendants still hold either pipe.
	g.mu.Lock()
	// Darwin can report EPERM with only a zombie left. Require a
	// successful Wait and an independent ESRCH below in every case.
	g.signalLocked(syscall.SIGKILL)
	g.closed = true
	g.mu.Unlock()
	err := cmd.Wait()
	if observed != nil || cmd.ProcessState == nil {
		return err, false
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		// Signal zero is a read-only existence query, never a second kill.
		probe := syscall.Kill(-g.pid, 0)
		if probe == syscall.ESRCH {
			return err, true
		}
		if !time.Now().Before(deadline) {
			return err, false
		}
		time.Sleep(15 * time.Millisecond)
	}
}
