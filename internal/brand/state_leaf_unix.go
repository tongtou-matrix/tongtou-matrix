//go:build !windows

package brand

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

// DurabilityHooks allows tests to inject deterministic fsync/rename failures
// (EG-27a) without weakening production durability primitives.
type DurabilityHooks struct {
	BeforeFileSync func(path string) error
	BeforeDirSync  func(dir string) error
	BeforeRename   func(src, dst string) error
}

var (
	durabilityMu    sync.RWMutex
	durabilityHooks DurabilityHooks
)

// SetDurabilityHooks installs test-only durability fault hooks and returns a
// restore function.
func SetDurabilityHooks(h DurabilityHooks) func() {
	durabilityMu.Lock()
	prev := durabilityHooks
	durabilityHooks = h
	durabilityMu.Unlock()
	return func() {
		durabilityMu.Lock()
		durabilityHooks = prev
		durabilityMu.Unlock()
	}
}

func getDurabilityHooks() DurabilityHooks {
	durabilityMu.RLock()
	h := durabilityHooks
	durabilityMu.RUnlock()
	return h
}

// DefaultStateLeaf returns the private single-level leaf directory for POSIX.
func DefaultStateLeaf(home string) (string, error) {
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	clean := filepath.Clean(home)
	if !filepath.IsAbs(clean) {
		return "", errors.New("home directory must be absolute")
	}
	return filepath.Join(clean, ".tongtou-leaf"), nil
}

// VerifyDirAncestorsNoFollow walks from "/" to parent using O_NOFOLLOW|O_DIRECTORY
// so no symlinked or untrusted ancestor can be followed (B7 / F1-08).
func VerifyDirAncestorsNoFollow(dir string) error {
	clean := filepath.Clean(dir)
	if !filepath.IsAbs(clean) {
		return errors.New("path must be absolute")
	}
	parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
	}()
	euid := uint32(os.Geteuid())
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return errors.New("parent traversal forbidden")
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("unsafe or symlinked ancestor %q: %w", part, err)
		}
		_ = unix.Close(fd)
		fd = next
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		if st.Uid != 0 && st.Uid != euid {
			return fmt.Errorf("ancestor %q owned by untrusted uid %d", part, st.Uid)
		}
		// Reject world-writable without sticky bit, or group-writable on non-root dirs.
		perm := st.Mode & 0o777
		sticky := st.Mode&unix.S_ISVTX != 0
		if perm&0o002 != 0 && !sticky {
			return fmt.Errorf("ancestor %q is world-writable without sticky bit (%04o)", part, perm)
		}
		if st.Uid != 0 && perm&0o020 != 0 {
			return fmt.Errorf("ancestor %q is group-writable (%04o)", part, perm)
		}
	}
	return nil
}

// VerifyProtectedLeafReadOnly verifies an existing leaf strictly without
// modifying permissions or creating directories (F1-02 / F1-08).
func VerifyProtectedLeafReadOnly(path string) error {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return errors.New("state leaf path must be absolute")
	}
	if err := VerifyDirAncestorsNoFollow(filepath.Dir(clean)); err != nil {
		return err
	}
	parentFD, err := unix.Open(filepath.Dir(clean), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(parentFD)
	leafFD, err := unix.Openat(parentFD, filepath.Base(clean), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(leafFD)
	var st unix.Stat_t
	if err := unix.Fstat(leafFD, &st); err != nil {
		return err
	}
	euid := uint32(os.Geteuid())
	if st.Uid != euid {
		return fmt.Errorf("state leaf owner mismatch: got uid %d, want %d", st.Uid, euid)
	}
	if st.Mode&0o077 != 0 {
		return fmt.Errorf("state leaf mode %04o exposes group/other permissions", st.Mode&0o777)
	}
	return nil
}

// EnsureProtectedLeaf verifies all ancestors via O_NOFOLLOW first, then creates
// the leaf (0700) if absent—NEVER chmod-ing an existing insecure leaf (B7 / F1-08).
func EnsureProtectedLeaf(path string) error {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return errors.New("state leaf path must be absolute")
	}
	parent := filepath.Dir(clean)
	if err := VerifyDirAncestorsNoFollow(parent); err != nil {
		return err
	}
	if _, err := os.Lstat(clean); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Mkdir(clean, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := SyncDir(parent); err != nil {
			return err
		}
	}
	return VerifyProtectedLeafReadOnly(clean)
}

// SyncFile flushes file data and metadata to durable storage.
func SyncFile(f *os.File) error {
	if f == nil {
		return errors.New("nil file")
	}
	if fn := getDurabilityHooks().BeforeFileSync; fn != nil {
		if err := fn(f.Name()); err != nil {
			return err
		}
	}
	return syncFilePlatform(f)
}

// SyncDir flushes directory metadata entries to durable storage.
// Only EINVAL (filesystem lacks dir fsync) is tolerated; EBADF propagates (N3/F1-11).
func SyncDir(dir string) error {
	if fn := getDurabilityHooks().BeforeDirSync; fn != nil {
		if err := fn(dir); err != nil {
			return err
		}
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		if errors.Is(err, unix.EINVAL) {
			return nil
		}
		return err
	}
	return nil
}

// AtomicRenameDurable performs an atomic rename and syncs destination (and
// source when across directories) parent metadata (F1-11).
func AtomicRenameDurable(src, dst string) error {
	if fn := getDurabilityHooks().BeforeRename; fn != nil {
		if err := fn(src, dst); err != nil {
			return err
		}
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	dstParent := filepath.Dir(dst)
	if err := SyncDir(dstParent); err != nil {
		return err
	}
	srcParent := filepath.Dir(src)
	if srcParent != dstParent {
		return SyncDir(srcParent)
	}
	return nil
}

// LockExclusiveFile acquires a non-blocking exclusive advisory lock on path
// after verifying ancestor safety via O_NOFOLLOW (F1-04 / F1-08).
func LockExclusiveFile(path string) (*os.File, error) {
	dir := filepath.Dir(filepath.Clean(path))
	if err := EnsureProtectedLeaf(dir); err != nil {
		return nil, err
	}
	dirFD, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dirFD)
	fd, err := unix.Openat(dirFD, filepath.Base(path), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("exclusive state lock held: %w", err)
	}
	return f, nil
}
