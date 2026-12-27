//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// acquireUpdateTargetLock acquires an OS-enforced non-blocking exclusive flock on
// targetBin+".update.lock". Kernel releases the lock automatically on crash/SIGKILL.
func acquireUpdateTargetLock(targetPath string) (func(), error) {
	lockPath := targetPath + ".update.lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, err
	}
	fd, err := unix.Open(lockPath, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("ERR_UPDATE_LOCKED: 无法打开更新锁文件 (%w)", err)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("ERR_UPDATE_LOCKED: 另一更新或回滚进程正在操作同一安装目标 (%w)", err)
	}
	return func() {
		_ = unix.Flock(fd, unix.LOCK_UN)
		_ = unix.Close(fd)
	}, nil
}
