//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package main

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const directoryFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW

func checkedDirectory(fd int, private bool) error {
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&0022 != 0 {
		return errState
	}
	if st.Uid != 0 && st.Uid != uint32(os.Geteuid()) {
		return errState
	}
	if private && (st.Mode&0777 != 0700 || st.Uid != uint32(os.Geteuid())) {
		return errState
	}
	if unix.Fstatat(fd, ".git", &st, unix.AT_SYMLINK_NOFOLLOW) != unix.ENOENT {
		return errState
	}
	return nil
}

func privateDirectory(root string) error {
	return checkPrivateDirectory(root, true)
}

// Never recreate a directory that disappears during a read.
func checkPrivateDirectory(root string, create bool) error {
	f, err := openPrivateDirectory(root, create)
	if err != nil {
		return err
	}
	return f.Close()
}

func openPrivateDirectory(root string, create bool) (*os.File, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, errState
	}
	fd, err := unix.Open("/", directoryFlags, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if fd >= 0 {
			unix.Close(fd)
		}
	}()
	for _, part := range strings.Split(strings.TrimPrefix(root, "/"), "/") {
		if err = checkedDirectory(fd, false); err != nil {
			return nil, err
		}
		next, e := unix.Openat(fd, part, directoryFlags, 0)
		if create && errors.Is(e, unix.ENOENT) {
			if e = unix.Mkdirat(fd, part, 0700); e != nil && !errors.Is(e, unix.EEXIST) {
				return nil, e
			}
			next, e = unix.Openat(fd, part, directoryFlags, 0)
		}
		if e != nil {
			return nil, e
		}
		unix.Close(fd)
		fd = next
	}
	if err := checkedDirectory(fd, true); err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), root)
	fd = -1 // f owns the checked descriptor
	return f, nil
}

func writePrivateFile(dir, name string, data []byte) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || privateDirectory(dir) != nil {
		return errState
	}
	return writeAtomicFile(filepath.Join(dir, name), data)
}

func readPrivateFile(dir, name string, limit int64) ([]byte, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || limit < 0 || int64(int(limit)) != limit {
		return nil, errState
	}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrNotExist
	} else if err != nil {
		return nil, errState
	}
	if err := checkPrivateDirectory(dir, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, errState
	}
	return readEvidenceInput(filepath.Join(dir, name), "", int(limit))
}

// Serialize first use across processes. Never rotate a missing or invalid key
// implicitly when the session directory already exists.
func stateKey(root string) ([]byte, error) {
	dir, err := unix.Open(root, directoryFlags, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dir)
	if err = unix.Flock(dir, unix.LOCK_EX); err != nil {
		return nil, err
	}
	defer unix.Flock(dir, unix.LOCK_UN)
	const flags = unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	const name = "transcript.key"
	fd, err := unix.Openat(dir, name, flags|unix.O_RDONLY, 0)
	if errors.Is(err, unix.ENOENT) {
		var st unix.Stat_t
		if unix.Fstatat(dir, "transcript/sessions", &st, unix.AT_SYMLINK_NOFOLLOW) != unix.ENOENT {
			return nil, errCipher
		}
		fd, err = unix.Openat(dir, name, flags|unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		f := os.NewFile(uintptr(fd), name)
		key := make([]byte, 32)
		if _, err = rand.Read(key); err == nil {
			_, err = f.Write(key)
		}
		if errors.Join(err, f.Sync(), f.Close(), unix.Fsync(dir)) != nil {
			clear(key)
			return nil, errCipher
		}
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 ||
		st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) || st.Size != 32 {
		return nil, errCipher
	}
	key, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil || len(key) != 32 {
		clear(key)
		return nil, errCipher
	}
	return key, nil
}
