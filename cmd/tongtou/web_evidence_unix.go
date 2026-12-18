//go:build unix

package main

import (
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Walk every component relative to a held descriptor. A worktree may be
// mutable, so checking the resolved path and reopening it would not suffice.
func syncDir(f *os.File) error { return f.Sync() }

func openEvidenceInput(path, forbidden string, directory bool) (*os.File, error) {
	var blocked os.FileInfo
	if forbidden != "" {
		var err error
		blocked, err = os.Stat(forbidden)
		if err != nil {
			return nil, err
		}
	}
	at, err := os.Open("/")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		dir := directory || i < len(parts)-1
		if dir {
			flags |= unix.O_DIRECTORY
		}
		var before unix.Stat_t
		if !dir && (unix.Fstatat(int(at.Fd()), part, &before, unix.AT_SYMLINK_NOFOLLOW) != nil ||
			before.Mode&unix.S_IFMT != unix.S_IFREG || before.Nlink != 1) {
			at.Close()
			return nil, errEvidenceInput
		}
		fd, err := unix.Openat(int(at.Fd()), part, flags, 0)
		at.Close()
		if err != nil {
			return nil, err
		}
		// ReadDir may need the complete name for a directory entry stat.
		at = os.NewFile(uintptr(fd), path)
		var opened unix.Stat_t
		if !dir && (unix.Fstat(fd, &opened) != nil || before.Dev != opened.Dev || before.Ino != opened.Ino) {
			at.Close()
			return nil, errEvidenceInput
		}
		info, err := at.Stat()
		if err != nil || blocked != nil && os.SameFile(info, blocked) {
			at.Close()
			return nil, errEvidenceInput
		}
	}
	return at, nil
}

// The byte limit also applies if a file grows after the first size check.
func readEvidenceInput(path, forbidden string, maxBytes int) ([]byte, error) {
	f, err := openEvidenceInput(path, forbidden, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var before, after unix.Stat_t
	if unix.Fstat(int(f.Fd()), &before) != nil || before.Mode&unix.S_IFMT != unix.S_IFREG ||
		before.Nlink != 1 || before.Size < 0 || before.Size > int64(maxBytes) {
		return nil, errEvidenceInput
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil || unix.Fstat(int(f.Fd()), &after) != nil || after.Size != before.Size ||
		int64(len(data)) != before.Size || after.Nlink != 1 || after.Mtim != before.Mtim {
		return nil, errEvidenceInput
	}
	return data, nil
}
