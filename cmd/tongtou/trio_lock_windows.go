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

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32DLL.NewProc("LockFileEx")
	procUnlockFileEx = kernel32DLL.NewProc("UnlockFileEx")
)

const (
	winLockfileExclusiveLock   = 0x00000002
	winLockfileFailImmediately = 0x00000001
)

func acquireTrioSendLock(stateDirOverride, sid, role string) (func(), error) {
	return acquireTrioSendLockWithTimeout(stateDirOverride, sid, role, 3*time.Second)
}

func unlockAndCloseTrioLock(f *os.File) {
	var uol syscall.Overlapped
	_, _, _ = procUnlockFileEx.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&uol)))
	_ = f.Close()
}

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
	if st, err := os.Lstat(lockPath); err == nil && (st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular()) {
		return nil, fmt.Errorf("invalid lock file: %s", filepath.Base(lockPath))
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		var ol syscall.Overlapped
		r1, _, callErr := procLockFileEx.Call(
			f.Fd(),
			uintptr(winLockfileExclusiveLock|winLockfileFailImmediately),
			0,
			1,
			0,
			uintptr(unsafe.Pointer(&ol)),
		)
		if r1 != 0 {
			if err := f.Truncate(0); err != nil {
				unlockAndCloseTrioLock(f)
				return nil, fmt.Errorf("truncate lock %s: %w", filepath.Base(lockPath), err)
			}
			if _, err := f.Seek(0, 0); err != nil {
				unlockAndCloseTrioLock(f)
				return nil, fmt.Errorf("seek lock %s: %w", filepath.Base(lockPath), err)
			}
			if _, err := fmt.Fprintf(f, "%d\n", os.Getpid()); err != nil {
				unlockAndCloseTrioLock(f)
				return nil, fmt.Errorf("write lock %s: %w", filepath.Base(lockPath), err)
			}
			return func() {
				unlockAndCloseTrioLock(f)
			}, nil
		}
		if callErr != winErrLockViolation && callErr != winErrIOPending {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", filepath.Base(lockPath), callErr)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("ERR_SEND_LOCK_TIMEOUT: concurrent dispatch lock held on %s/%s", sid, role)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
