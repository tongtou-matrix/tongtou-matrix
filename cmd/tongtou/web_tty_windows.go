//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func interactiveTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}
