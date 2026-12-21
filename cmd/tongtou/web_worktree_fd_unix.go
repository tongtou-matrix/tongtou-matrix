//go:build unix

package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// openEvidenceInput walks from / using openat(O_NOFOLLOW|O_DIRECTORY)
// and rejects non-regular or multiply linked leaf files. Keep the descriptors
// live across both checks so a removed inode cannot be recycled in between.
func wtOpen(path string, dir bool) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errWTChanged
	}
	return openEvidenceInput(path, "", dir)
}

func wtOwned(f *os.File, perm uint32) bool {
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || int(st.Uid) != os.Geteuid() {
		return false
	}
	mode := uint32(st.Mode) & 07777
	if perm != 0 {
		return mode == perm
	}
	return mode&0022 == 0
}

func wtLockCommon(f *os.File) bool {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil
}

func wtMkdir(parent *os.File, name string) bool {
	err := unix.Mkdirat(int(parent.Fd()), name, 0700)
	return err == nil || err == unix.EEXIST
}

func wtLeafAbsent(parent *os.File, name string) bool {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_DIRECTORY|unix.O_NONBLOCK, 0)
	if err == nil {
		unix.Close(fd)
	}
	return err == unix.ENOENT
}
