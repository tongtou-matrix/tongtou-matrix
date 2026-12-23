//go:build !windows

package brand

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// EnsureProtectedLeaf creates (if needed) and verifies a private 0700 directory
// owned by the effective user without following symlinks on the leaf.
func EnsureProtectedLeaf(path string) error {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return errors.New("state leaf path must be absolute")
	}
	if err := os.MkdirAll(clean, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("state leaf must be a real directory, not a symlink")
	}
	if err := os.Chmod(clean, 0o700); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(clean, &st); err != nil {
		return err
	}
	euid := uint32(os.Geteuid())
	if st.Uid != euid {
		return fmt.Errorf("state leaf owner mismatch: got uid %d, want %d", st.Uid, euid)
	}
	if st.Mode&0o077 != 0 {
		return fmt.Errorf("state leaf mode %04o exposes group/other permissions", st.Mode&0o777)
	}
	return SyncDir(filepath.Dir(clean))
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
		// Some virtual/tmp filesystems return EINVAL on directory fsync.
		if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EBADF) {
			return nil
		}
		return err
	}
	return nil
}

// AtomicRenameDurable performs a same-volume atomic rename followed by parent
// directory fsync.
func AtomicRenameDurable(src, dst string) error {
	if fn := getDurabilityHooks().BeforeRename; fn != nil {
		if err := fn(src, dst); err != nil {
			return err
		}
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	return SyncDir(filepath.Dir(dst))
}

// LockExclusiveFile acquires a non-blocking exclusive advisory lock on path.
// The caller must close the returned file to release the lock.
func LockExclusiveFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("exclusive state lock held: %w", err)
	}
	return f, nil
}
