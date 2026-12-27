package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

func duplicateTestFD(t *testing.T, fd uintptr) int {
	t.Helper()
	proc := windows.CurrentProcess()
	var dup windows.Handle
	err := windows.DuplicateHandle(proc, windows.Handle(fd), proc, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	return int(dup)
}
