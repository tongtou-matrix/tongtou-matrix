//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

const (
	winLockFailImmediately = 0x00000001
	winLockExclusive       = 0x00000002
	winErrLockViolation    = syscall.Errno(33)
	winErrIOPending        = syscall.Errno(997)
)

var (
	winKernel32     = syscall.NewLazyDLL("kernel32.dll")
	winLockFileEx   = winKernel32.NewProc("LockFileEx")
	winUnlockFileEx = winKernel32.NewProc("UnlockFileEx")
)

func acquireFileLock(lockPath string, timeout time.Duration) (func(), error) {
	return acquireFileLockMode(lockPath, false, timeout)
}

func acquireFileLockShared(lockPath string, timeout time.Duration) (func(), error) {
	return acquireFileLockMode(lockPath, true, timeout)
}

func acquireFileLockMode(lockPath string, shared bool, timeout time.Duration) (func(), error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if st, err := os.Lstat(lockPath); err == nil && (st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular()) {
		return nil, fmt.Errorf("invalid lock file: %s", filepath.Base(lockPath))
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", filepath.Base(lockPath), err)
	}
	flags := uintptr(winLockFailImmediately)
	if !shared {
		flags |= winLockExclusive
	}
	deadline := time.Now().Add(timeout)
	for {
		var ov syscall.Overlapped
		r1, _, callErr := winLockFileEx.Call(f.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&ov)))
		if r1 != 0 {
			return func() {
				var uov syscall.Overlapped
				_, _, _ = winUnlockFileEx.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&uov)))
				_ = f.Close()
			}, nil
		}
		if callErr != winErrLockViolation && callErr != winErrIOPending {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", filepath.Base(lockPath), callErr)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("timed out acquiring lock %s", filepath.Base(lockPath))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
