//go:build darwin || linux

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStreamGroupEscalationAndReap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	dir := t.TempDir()
	// The leader and its child ignore TERM and close their output before exit.
	cmd := exec.Command("/bin/sh", "-c", `trap '' TERM
 exec 1>&- 2>&-
 sleep 30 &
 echo $! > child
 wait`)
	cmd.Dir = dir
	g, err := startOwned(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	var signals []syscall.Signal
	g.send = func(pid int, sig syscall.Signal) error {
		if pid != -cmd.Process.Pid || cmd.ProcessState != nil {
			t.Errorf("unexpected target or post-Wait signal")
		}
		signals = append(signals, sig)
		return syscall.Kill(pid, sig)
	}
	var child int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		raw, _ := os.ReadFile(filepath.Join(dir, "child"))
		child, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if child > 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	err, ok := g.wait(ctx, cmd)
	if child < 2 || err == nil || !ok || cmd.ProcessState == nil || len(signals) < 2 || signals[0] != syscall.SIGTERM || signals[1] != syscall.SIGKILL {
		t.Fatalf("child=%d err=%v confirmed=%v signals=%v", child, err, ok, signals)
	}
	before := len(signals)
	g.abort()
	g.terminate()
	if g.suspend(true) || g.suspend(false) || len(signals) != before {
		t.Fatal("signalled after Wait")
	}
	requireRunnerExit(t, child)
	requireRunnerExit(t, g.pid)
}

func TestStreamGroupLeaderExitsFirst(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cmd := exec.Command("/bin/sh", "-c", `sleep 30 & echo $!; exit 0`)
	var raw []byte
	_, readErr, waitErr := drainOwned(ctx, cmd, nil, nil, func(r io.Reader) error {
		var err error
		raw, err = io.ReadAll(r)
		return err
	})
	child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || readErr != nil || waitErr != nil || ctx.Err() != nil || child < 2 {
		t.Fatalf("inherited pipes: %v %v %v", readErr, waitErr, err)
	}
	requireRunnerExit(t, child)
}

func TestStreamGroupStartCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if _, err := startOwned(ctx, cmd); err != context.Canceled || cmd.Process != nil {
		t.Fatal("started after cancellation")
	}
}
