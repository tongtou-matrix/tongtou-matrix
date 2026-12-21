//go:build unix

package main

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Suspend the entire managed caller group, including any parallel shell
// commands, until the synchronous write request has been fully reaped.
func (b *peerBridgeSession) pauseRoot() bool {
	if b.rootPID <= 0 {
		return b.app.execSeatHook != nil
	}
	if syscall.Kill(-b.rootPID, syscall.SIGSTOP) != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(b.callerCtx, 2*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		if meshGroupStopped(ctx, b.rootPID) {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	b.resumeRoot()
	return false
}
func (b *peerBridgeSession) resumeRoot() {
	if b.rootPID <= 0 {
		return
	}
	if b.callerCtx.Err() == nil && !b.writePoisoned {
		if err := syscall.Kill(-b.rootPID, syscall.SIGCONT); err == nil || err == syscall.ESRCH {
			return
		}
		b.writePoisoned = true
	}
	_ = syscall.Kill(-b.rootPID, syscall.SIGKILL)
}

// A successful signal queues the stop. Observe the stopped group before
// starting any delegated command (including parallel shell descendants).
func meshGroupStopped(ctx context.Context, pid int) bool {
	raw, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,pgid=,stat=").Output()
	if err != nil {
		return false
	}
	id := strconv.Itoa(pid)
	found := false
	for _, ln := range strings.Split(string(raw), "\n") {
		f := strings.Fields(ln)
		if len(f) != 3 || f[1] != id {
			continue
		}
		if !strings.HasPrefix(f[2], "T") {
			return false
		}
		found = found || f[0] == id
	}
	return found
}

func meshGroupExited(pid int) bool {
	if syscall.Kill(-pid, 0) == syscall.ESRCH {
		return true
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	for range 100 {
		if syscall.Kill(-pid, 0) == syscall.ESRCH {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
