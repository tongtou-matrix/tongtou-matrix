//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

// Keep a real process alive past the deadline by simulating successful
// signal delivery with no effect. Never send a signal to a foreign PID.
func TestB03QuarantineAfterSingleBudget(t *testing.T) {
	dir := t.TempDir()
	seat := "test-" + filepath.Base(dir) + strconv.FormatInt(time.Now().UnixNano(), 10)
	cmd := exec.Command("/bin/sleep", "30")
	cmd.Dir = dir
	g, err := startSeat(t.Context(), cmd, seat)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		select {
		case <-g.tree.rt.Done():
		case <-time.After(time.Second):
			t.Error("fixture cleanup")
		}
	}()
	var signals []syscall.Signal
	g.send = func(target int, sig syscall.Signal) error {
		if target != -g.pid {
			t.Errorf("foreign target %d", target)
		}
		signals = append(signals, sig)
		return nil
	}
	start := time.Now()
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			report, _ := g.tree.Shutdown()
			if report.ZeroOrphansInScope || !hasResidual(report.AuditResiduals, "quarantine", errGroupUnconfirmed.Error()) {
				t.Error("unverified cleanup", report)
			}
		})
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed < 3*time.Second || elapsed > 3500*time.Millisecond {
		t.Fatalf("shutdown duration %s", elapsed)
	}
	if len(signals) != 2 || signals[0] != syscall.SIGTERM || signals[1] != syscall.SIGKILL || !processAlive(g.pid) {
		t.Fatalf("signals %v, expected live residual", signals)
	}
	for _, tc := range []struct{ dir, seat string }{{dir, "other"}, {t.TempDir(), seat}} {
		next := exec.Command("/usr/bin/true")
		next.Dir = tc.dir
		if err := runOwned(context.Background(), next, tc.seat); !errors.Is(err, ipc.ErrTreeQuarantined) || next.Process != nil {
			t.Fatal("writer escaped quarantine", err)
		}
	}
	studio := &studioState{busyWorktrees: make(map[string]string)}
	if studio.tryAcquireWorktreeWrite(dir, "new-owner") {
		t.Fatal("worktree lock admitted writer")
	}
	adjacent := exec.Command("/usr/bin/true")
	adjacent.Dir = t.TempDir()
	if err := runOwned(t.Context(), adjacent, "other"); err != nil {
		t.Fatal(err)
	}
}
