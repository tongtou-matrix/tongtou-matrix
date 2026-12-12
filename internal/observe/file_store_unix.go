//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly || solaris

package observe

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

const auditName = "audit.jsonl"

// The caller validates the state path's ancestors. Pin the private directory
// here and open its journal relative to that descriptor on every operation.
func openLockedAudit(dir string, create bool) (*os.File, error) {
	const flags = unix.O_NOFOLLOW | unix.O_CLOEXEC
	parent, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|flags, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(parent)
	var st unix.Stat_t
	if err := unix.Fstat(parent, &st); err != nil {
		return nil, err
	}
	if st.Mode&0o777 != 0o700 || int(st.Uid) != os.Geteuid() {
		return nil, errors.New("private audit directory required")
	}
	const journalFlags = flags | unix.O_NONBLOCK | unix.O_RDWR | unix.O_APPEND
	fd, err := unix.Openat(parent, auditName, journalFlags, 0)
	created := false
	if create && errors.Is(err, unix.ENOENT) {
		fd, err = unix.Openat(parent, auditName, journalFlags|unix.O_CREAT|unix.O_EXCL, 0o600)
		created = err == nil
		if errors.Is(err, unix.EEXIST) {
			fd, err = unix.Openat(parent, auditName, journalFlags, 0)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := lockAudit(parent, fd, created); err != nil {
		unix.Close(fd)
		return nil, err
	}
	// Closing this open file description releases its flock.
	return os.NewFile(uintptr(fd), auditName), nil
}

func lockAudit(parent, fd int, created bool) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 ||
		st.Mode&0o777 != 0o600 || int(st.Uid) != os.Geteuid() {
		return errors.New("unsafe audit journal")
	}
	err := unix.Flock(fd, unix.LOCK_EX)
	for errors.Is(err, unix.EINTR) {
		err = unix.Flock(fd, unix.LOCK_EX)
	}
	if err != nil {
		return err
	}
	var current unix.Stat_t
	if err := unix.Fstatat(parent, auditName, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if current.Dev != st.Dev || current.Ino != st.Ino || current.Nlink != 1 || current.Mode != st.Mode {
		return errors.New("audit journal changed during lock")
	}
	if created {
		return unix.Fsync(parent)
	}
	return nil
}
