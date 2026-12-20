//go:build unix

package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func openCharterFile(workspace string) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	dir, err := unix.Open(filepath.Join(workspace, charterDirName), flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dir)
	fd, err := unix.Openat(dir, charterFileName, flags, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), charterFileName), nil
}
