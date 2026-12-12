//go:build darwin || linux

package main

import (
	"golang.org/x/sys/unix"
	"os"
)

func interactiveTerminal(f *os.File) bool {
	_, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	return err == nil
}
