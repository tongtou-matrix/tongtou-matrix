//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// acquireUpdateTargetLock acquires an OS-enforced non-blocking LockFileEx on
// targetBin+".update.lock". Kernel releases the lock automatically on crash/termination.
func acquireUpdateTargetLock(targetPath string) (func(), error) {
	lockPath := targetPath + ".update.lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, err
	}
	p, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("ERR_UPDATE_LOCKED: 无法打开更新锁文件 (%w)", err)
	}
	var ov windows.Overlapped
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(h, flags, 0, 1, 0, &ov); err != nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("ERR_UPDATE_LOCKED: 另一更新或回滚进程正在操作同一安装目标 (%w)", err)
	}
	return func() {
		var uov windows.Overlapped
		_ = windows.UnlockFileEx(h, 0, 1, 0, &uov)
		_ = windows.CloseHandle(h)
	}, nil
}
