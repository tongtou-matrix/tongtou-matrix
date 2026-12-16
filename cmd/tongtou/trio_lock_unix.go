//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func acquireTrioSendLock(stateDirOverride, sid, role string) (func(), error) {
	return acquireTrioSendLockWithTimeout(stateDirOverride, sid, role, 3*time.Second)
}

// acquireTrioSendLockWithTimeout acquires an exclusive kernel flock on a stable,
// never-unlinked lock file so concurrent dispatches to the same seat serialize
// cleanly and crashed holders release automatically via the OS kernel.
func acquireTrioSendLockWithTimeout(stateDirOverride, sid, role string, timeout time.Duration) (func(), error) {
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(sdir, "trio")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dir, fmt.Sprintf("send-%s-%s.lock", sid, role))
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			_ = f.Truncate(0)
			_, _ = f.Seek(0, 0)
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("acquire trio send lock: %w", err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("ERR_SEND_LOCK_TIMEOUT: concurrent dispatch lock held on %s/%s", sid, role)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
