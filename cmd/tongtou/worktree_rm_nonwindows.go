//go:build !windows

package main

import (
	"errors"
	"os"
)

// FileLockHolder is one read-only lock diagnostic row.
type FileLockHolder struct {
	PID int
	App string
}

// ErrRestartManagerUnsupported is returned where rstrtmgr.dll is absent.
var ErrRestartManagerUnsupported = errors.New("restart manager unsupported on this platform")

// DiagnoseFileLocks is the non-Windows stub. It does not touch processes.
func DiagnoseFileLocks(paths []string) ([]FileLockHolder, error) {
	return nil, ErrRestartManagerUnsupported
}

func isReparsePoint(info os.FileInfo) bool {
	return false
}
