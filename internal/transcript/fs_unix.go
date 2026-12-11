//go:build !windows

package transcript

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func openTranscriptDir(root string, create bool) (int, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return -1, fmt.Errorf("state directory must be clean and absolute")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	parts := strings.Split(strings.TrimPrefix(filepath.Join(root, "transcripts"), "/"), "/")
	for _, part := range parts {
		if part == "" {
			continue
		}
		var git unix.Stat_t
		if err := unix.Fstatat(fd, ".git", &git, unix.AT_SYMLINK_NOFOLLOW); err == nil {
			unix.Close(fd)
			return -1, ErrGitWorktreeForbidden
		} else if err != unix.ENOENT {
			unix.Close(fd)
			return -1, err
		}
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			unix.Close(fd)
			return -1, err
		}
		if st.Mode&0o022 != 0 {
			unix.Close(fd)
			return -1, fmt.Errorf("writable ancestor directory")
		}
		next, e := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(e, unix.ENOENT) && create {
			if e = unix.Mkdirat(fd, part, 0o700); e != nil && !errors.Is(e, unix.EEXIST) {
				unix.Close(fd)
				return -1, e
			}
			next, e = unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		}
		unix.Close(fd)
		if e != nil {
			return -1, e
		}
		fd = next
	}
	var git unix.Stat_t
	if err := unix.Fstatat(fd, ".git", &git, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		unix.Close(fd)
		return -1, ErrGitWorktreeForbidden
	} else if err != unix.ENOENT {
		unix.Close(fd)
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if st.Mode&0o077 != 0 {
		unix.Close(fd)
		return -1, fmt.Errorf("transcript directory must be private")
	}
	return fd, nil
}
func openChildDir(parent int, name string, create bool) (int, error) {
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) && create {
		if err = unix.Mkdirat(parent, name, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, err
		}
		fd, err = unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if st.Mode&0o077 != 0 {
		unix.Close(fd)
		return -1, fmt.Errorf("transcript child directory must be private")
	}
	return fd, nil
}
func readAt(fd int, name string) ([]byte, error) {
	f, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(f), name)
	defer file.Close()
	var st unix.Stat_t
	if err := unix.Fstat(f, &st); err != nil {
		return nil, err
	}
	const maxTranscriptRead = 32 << 20
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Mode&0o077 != 0 || st.Size < 0 || st.Size > maxTranscriptRead {
		return nil, fmt.Errorf("unsafe transcript file")
	}
	if afterTranscriptPreStatHook != nil {
		afterTranscriptPreStatHook(name)
	}
	b, err := io.ReadAll(io.LimitReader(file, maxTranscriptRead+1))
	var after unix.Stat_t
	if err != nil || unix.Fstat(f, &after) != nil || len(b) > maxTranscriptRead || after.Dev != st.Dev || after.Ino != st.Ino || after.Size != st.Size || int64(len(b)) != st.Size {
		return nil, fmt.Errorf("transcript file changed during read")
	}
	return b, nil
}

var afterTranscriptPreStatHook func(string)

func writeAtomicAt(fd int, name string, data []byte) error {
	return writeAtomicWithMode(fd, name, data, false)
}
func writeAtomicWithMode(fd int, name string, data []byte, exclusive bool) error {
	random := make([]byte, 12)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	tmp := ".tmp-" + hex.EncodeToString(random)
	f, err := unix.Openat(fd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(f), tmp)
	defer unix.Unlinkat(fd, tmp, 0)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if e := file.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if exclusive {
		if err = unix.Linkat(fd, tmp, fd, name, 0); err != nil {
			return err
		}
	} else {
		var st unix.Stat_t
		if err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1) {
			return fmt.Errorf("unsafe destination")
		}
		if err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
		if err = unix.Renameat(fd, tmp, fd, name); err != nil {
			return err
		}
	}
	return unix.Fsync(fd)
}
func withLock(dirFD int, fn func() error) error {
	fd, err := -1, error(nil)
	for attempt := 0; attempt < 3; attempt++ {
		fd, err = unix.Openat(dirFD, ".transcript.lock", unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if !errors.Is(err, unix.ENOENT) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("open transcript lock: %w", err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("stat transcript lock: %w", err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Mode&0o077 != 0 {
		return fmt.Errorf("unsafe transcript lock")
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX); err != nil {
		return fmt.Errorf("flock transcript lock: %w", err)
	}
	defer syscall.Flock(fd, syscall.LOCK_UN)
	return fn()
}
func unlinkAt(fd int, name string) error {
	var st unix.Stat_t
	if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return fmt.Errorf("unsafe purge target")
	}
	if err := unix.Unlinkat(fd, name, 0); err != nil {
		return err
	}
	return unix.Fsync(fd)
}
func closeDir(fd int) { unix.Close(fd) }
func listNamesAt(fd int) ([]string, error) {
	dup, err := unix.Dup(fd)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "directory")
	defer f.Close()
	return f.Readdirnames(-1)
}
func fileBytesAt(fd int, name string) (int64, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return 0, fmt.Errorf("unsafe transcript file")
	}
	return st.Size, nil
}
func (s *Store) workspaceBytes(fd int) (int64, error) {
	names, err := listNamesAt(fd)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, name := range names {
		if !strings.HasSuffix(name, ".ndjson") {
			continue
		}
		if !validID(strings.TrimSuffix(name, ".ndjson")) {
			return 0, ErrCorruptTranscriptRecord
		}
		n, err := fileBytesAt(fd, name)
		if err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}
