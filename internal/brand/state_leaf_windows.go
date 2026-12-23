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

func openNoReparseDirHandle(path string) (windows.Handle, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	flags := uint32(windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT)
	h, err := windows.CreateFile(p16, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return 0, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		_ = windows.CloseHandle(h)
		return 0, errUnsafeState
	}
	return h, nil
}

func verifyLeafProtectedDACL(h windows.Handle) error {
	if err := checkACL(h, true); err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		return err
	}
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		return fmt.Errorf("%w: leaf DACL missing SE_DACL_PROTECTED break-inheritance bit", errUnsafeState)
	}
	return nil
}

// VerifyDirAncestorsNoFollow verifies the parent directory is a real non-reparse
// directory. For OS-owned ProgramData parents, it verifies trusted system
// ownership without applying private-leaf Users-ACE bans (B8).
func VerifyDirAncestorsNoFollow(dir string) error {
	clean := filepath.Clean(dir)
	if !filepath.IsAbs(clean) {
		return errors.New("path must be absolute")
	}
	h, err := openNoReparseDirHandle(clean)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	// Allow OS-owned ProgramData parent without triggering private-user ancestor ban (B8).
	if progData, pErr := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0); pErr == nil &&
		filepath.Clean(progData) == clean {
		sd, sErr := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		if sErr != nil {
			return sErr
		}
		owner, _, oErr := sd.Owner()
		if oErr != nil || !trustedSID(owner, nil, false) {
			return ErrStateUnsafeAncestor
		}
		return nil
	}
	return checkACL(h, false)
}

// VerifyProtectedLeafReadOnly verifies an existing leaf strictly without
// modifying ACLs or creating directories (F1-02 / F1-08 / B8).
func VerifyProtectedLeafReadOnly(path string) error {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return errors.New("state leaf path must be absolute")
	}
	if err := VerifyDirAncestorsNoFollow(filepath.Dir(clean)); err != nil {
		return err
	}
	h, err := openNoReparseDirHandle(clean)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return verifyLeafProtectedDACL(h)
}

// EnsureProtectedLeaf verifies parent first, creates a single-level leaf with
// protective break-inheritance SDDL (D:P) if absent, and verifies both private
// ACL and SE_DACL_PROTECTED without mutating insecure pre-existing dirs (B8 / F1-08).
func EnsureProtectedLeaf(path string) error {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return errors.New("state leaf path must be absolute")
	}
	if err := VerifyDirAncestorsNoFollow(filepath.Dir(clean)); err != nil {
		return err
	}
	if _, err := os.Lstat(clean); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		sid, sErr := WindowsUserSID()
		if sErr != nil {
			return sErr
		}
		sd, dErr := windows.SecurityDescriptorFromString(buildProtectedLeafSDDL(sid))
		if dErr != nil {
			return fmt.Errorf("parse protective SDDL: %w", dErr)
		}
		pathUTF16, uErr := windows.UTF16PtrFromString(clean)
		if uErr != nil {
			return uErr
		}
		sa := windows.SecurityAttributes{
			Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			SecurityDescriptor: sd,
		}
		if cErr := windows.CreateDirectory(pathUTF16, &sa); cErr != nil && !errors.Is(cErr, windows.ERROR_ALREADY_EXISTS) {
			return cErr
		}
	}
	return VerifyProtectedLeafReadOnly(clean)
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
// Win32 LockFileEx after verifying leaf safety (F1-04 / F1-08 / EG-26a).
func LockExclusiveFile(path string) (*os.File, error) {
	dir := filepath.Dir(filepath.Clean(path))
	if err := EnsureProtectedLeaf(dir); err != nil {
		return nil, err
	}
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.FILE_ATTRIBUTE_NORMAL | windows.FILE_FLAG_OPEN_REPARSE_POINT)
	h, err := windows.CreateFile(p16, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_ALWAYS, flags, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(h)
		return nil, errUnsafeState
	}
	var ol windows.Overlapped
	lockFlags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(h, lockFlags, 0, 1, 0, &ol); err != nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("exclusive state lock held: %w", err)
	}
	return os.NewFile(uintptr(h), path), nil
}
