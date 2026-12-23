//go:build windows

package brand

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DurabilityHooks allows tests to inject deterministic flush/rename failures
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

// WindowsUserSID returns the current process token user SID string.
func WindowsUserSID() (string, error) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return "", err
	}
	defer token.Close()
	tu, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	if tu == nil || tu.User.Sid == nil {
		return "", errors.New("empty process token user SID")
	}
	return tu.User.Sid.String(), nil
}

// DefaultStateLeaf resolves the Windows ProgramData single-level isolated leaf
// via Win32 SHGetKnownFolderPath(FOLDERID_ProgramData) + current user SID:
// <ProgramData>\TongtouMatrix-<UserSID> (Plan V3.6 §2.1 & §3.2).
// It never trusts environment variables for ProgramData discovery.
func DefaultStateLeaf(_ string) (string, error) {
	progData, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", fmt.Errorf("resolve FOLDERID_ProgramData: %w", err)
	}
	sid, err := WindowsUserSID()
	if err != nil {
		return "", fmt.Errorf("resolve current user SID: %w", err)
	}
	return filepath.Join(filepath.Clean(progData), "TongtouMatrix-"+sid), nil
}

// buildProtectedLeafSDDL constructs a break-inheritance (D:P) DACL granting
// full control exclusively to SYSTEM, Builtin Administrators, and current SID.
func buildProtectedLeafSDDL(userSID string) string {
	return fmt.Sprintf("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;%s)", userSID)
}

// EnsureProtectedLeaf creates (if needed) a single-level leaf directory with a
// protective break-inheritance SDDL DACL and verifies both ancestor and leaf
// ACLs via existing OpenStateDir / checkACL without relaxing any security check.
func EnsureProtectedLeaf(path string) error {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return errors.New("state leaf path must be absolute")
	}
	sid, err := WindowsUserSID()
	if err != nil {
		return err
	}
	sddl := buildProtectedLeafSDDL(sid)
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse protective SDDL: %w", err)
	}
	pathUTF16, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	if err := windows.CreateDirectory(pathUTF16, &sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	h, err := OpenStateDir(clean, false)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return checkACL(h, true)
}

// SyncFile flushes file data and metadata via Win32 FlushFileBuffers.
func SyncFile(f *os.File) error {
	if f == nil {
		return errors.New("nil file")
	}
	if fn := getDurabilityHooks().BeforeFileSync; fn != nil {
		if err := fn(f.Name()); err != nil {
			return err
		}
	}
	return windows.FlushFileBuffers(windows.Handle(f.Fd()))
}

// SyncDir is a durability checkpoint for directory metadata. On Windows,
// MoveFileExW(MOVEFILE_WRITE_THROUGH) provides write-through rename durability.
func SyncDir(dir string) error {
	if fn := getDurabilityHooks().BeforeDirSync; fn != nil {
		if err := fn(dir); err != nil {
			return err
		}
	}
	return nil
}

// AtomicRenameDurable performs a same-volume write-through rename via
// MoveFileExW(MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH).
func AtomicRenameDurable(src, dst string) error {
	if fn := getDurabilityHooks().BeforeRename; fn != nil {
		if err := fn(src, dst); err != nil {
			return err
		}
	}
	srcPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	flags := uint32(windows.MOVEFILE_REPLACE_EXISTING | windows.MOVEFILE_WRITE_THROUGH)
	return windows.MoveFileEx(srcPtr, dstPtr, flags)
}

// LockExclusiveFile acquires a non-blocking exclusive byte-range lock via
// Win32 LockFileEx for new-side anti-split-brain mutual exclusion (EG-26a).
func LockExclusiveFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var ol windows.Overlapped
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("exclusive state lock held: %w", err)
	}
	return f, nil
}
