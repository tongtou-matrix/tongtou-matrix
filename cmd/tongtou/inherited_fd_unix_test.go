//go:build !windows

package main

import (
	"testing"

	"golang.org/x/sys/unix"
)

func duplicateTestFD(t *testing.T, fd uintptr) int {
	t.Helper()
	dup, err := unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	return dup
}
