//go:build windows

package main

import (
	"os"
	"runtime"

	"golang.org/x/sys/windows"
)

func interactiveTerminal(f *os.File) bool {
	ok := winConsole(f.Fd(), func(h uintptr, mode *uint32) error {
		return windows.GetConsoleMode(windows.Handle(h), mode)
	})
	runtime.KeepAlive(f)
	return ok
}

// The caller passes an inherited native HANDLE, not a CRT descriptor.
// GetFileType distinguishes pipes from disk files, not named from anonymous.
func privatePairPipe(fd int) bool {
	// Standard streams may themselves be redirected to inherited pipes.
	for _, stream := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		if uintptr(fd) == stream.Fd() {
			return false
		}
	}
	return winPairPipe(fd, func(h uintptr) (uint32, error) {
		return windows.GetFileType(windows.Handle(h))
	}, windows.FILE_TYPE_PIPE)
}
