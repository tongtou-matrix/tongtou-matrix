//go:build unix

package main

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Suspend the entire managed caller group, including any parallel shell
// commands, until the synchronous write request has been fully reaped.
func (b *peerBridgeSession) pauseRoot() bool {
	if b.rootGroup == nil {
		return b.app.execSeatHook != nil
	}
	if !b.rootGroup.suspend(true) {
		return false
	}
	ctx, cancel := context.WithTimeout(b.callerCtx, 2*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		if meshGroupStopped(ctx, b.rootGroup.pid) {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	b.resumeRoot()
	return false
}
func (b *peerBridgeSession) resumeRoot() {
	if b.rootGroup == nil {
		return
	}
	if b.callerCtx.Err() == nil && !b.writePoisoned {
		if b.rootGroup.suspend(false) {
			return
		}
		b.writePoisoned = true
	}
	b.rootGroup.abort()
}

// A successful signal queues the stop. Observe the stopped group before
// starting any delegated command (including parallel shell descendants).
func meshGroupStopped(ctx context.Context, pid int) bool {
	cmd := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,pgid=,stat=")
	var raw lockedBuffer
	cmd.Stdout = &raw
	if err := runOwned(ctx, cmd, ""); err != nil {
		return false
	}
	id := strconv.Itoa(pid)
	found := false
	for _, ln := range strings.Split(raw.String(), "\n") {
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
