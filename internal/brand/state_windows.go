//go:build windows

package brand

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows state operations retain a directory handle and resolve only one
// component per NT open. No junction, symlink, device or alternate stream.
var ErrStateGit = errors.New("state inside Git worktree")

// ErrStateUnsafeAncestor indicates an untrusted parent owner or ACL.
var ErrStateUnsafeAncestor = errors.New("unsafe Windows state ancestor")

var errUnsafeState = errors.New("private local Windows state required")

func validLeaf(s string) bool {
	return filepath.IsLocal(s) && filepath.Base(s) == s && strings.TrimRight(s, ". ") == s &&
		!strings.ContainsAny(s, ":/\\") && !strings.EqualFold(s, ".git")
}

func winErr(err error) error {
	var status windows.NTStatus
	if errors.As(err, &status) {
		return status.Errno()
	}
	return err
}

// The Windows servicing account may own and maintain system ancestors.
// It is never a trusted owner or grantee on private state.
var trustedInstaller, installerErr = windows.StringToSid("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464")

func trustedSID(sid, user *windows.SID, private bool) bool {
	return sid != nil && (sid.Equals(user) || sid.IsWellKnown(windows.WinLocalSystemSid) ||
		sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		(!private && installerErr == nil && sid.Equals(trustedInstaller)))
}

func checkACL(h windows.Handle, private bool) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return checkStateDescriptor(sd, user.User.Sid, private)
}

func checkStateDescriptor(sd *windows.SECURITY_DESCRIPTOR, user *windows.SID, private bool) error {
	unsafeDir := errUnsafeState
	if !private {
		unsafeDir = ErrStateUnsafeAncestor
	}
	owner, _, err := sd.Owner()
	if err != nil || !trustedSID(owner, user, private) {
		return unsafeDir
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return unsafeDir
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil {
			return unsafeDir
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return unsafeDir
		}
		if trustedSID((*windows.SID)(unsafe.Pointer(&ace.SidStart)), user, private) {
			continue
		}
		// Ancestors may permit listing and creating siblings, but not replacing
		// an existing child, rewriting its ACL or turning it into a junction.
		const fileDeleteChild = 0x40
		const change = windows.WRITE_DAC | windows.WRITE_OWNER | windows.DELETE | windows.FILE_WRITE_ATTRIBUTES | fileDeleteChild | windows.GENERIC_ALL | windows.GENERIC_WRITE
		if private || (ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 && ace.Mask&change != 0) {
			return unsafeDir
		}
	}
	return nil
}

func ntOpen(parent windows.Handle, name string, access, disp, options uint32) (windows.Handle, error) {
	leaf, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: leaf, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	if disp != windows.FILE_OPEN {
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return 0, err
		}
		oa.SecurityDescriptor, err = windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
		if err != nil {
			return 0, err
		}
	}
	var h windows.Handle
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	if (disp == windows.FILE_OPEN && options&windows.FILE_DIRECTORY_FILE != 0) ||
		(options&windows.FILE_NON_DIRECTORY_FILE != 0 && access&windows.GENERIC_WRITE == 0) {
		share |= windows.FILE_SHARE_DELETE
	}
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL,
		&oa, &windows.IO_STATUS_BLOCK{}, nil, 0, share, disp, options|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		return 0, winErr(err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DEVICE|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		(options&windows.FILE_NON_DIRECTORY_FILE != 0 && info.NumberOfLinks != 1) {
		windows.CloseHandle(h)
		return 0, errUnsafeState
	}
	return h, nil
}

func noGit(h windows.Handle) error {
	probe, err := ntOpen(h, ".git", 0, windows.FILE_OPEN, 0)
	if err == nil {
		windows.CloseHandle(probe)
		return ErrStateGit
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func openVolume(path string) (windows.Handle, error) {
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || len(path) <= 3 || filepath.Clean(path) != path {
		return 0, errUnsafeState
	}
	drive, err := windows.UTF16PtrFromString(path[:3])
	if err != nil || windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return 0, errUnsafeState
	}
	h, err := windows.CreateFile(drive, windows.FILE_READ_ATTRIBUTES|windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, err
	}
	return h, nil
}

// OpenLocalInput walks read-only inputs from a fixed drive without following
// reparse points. Reject the private state directory even via a short alias.
func OpenLocalInput(path, blocked string, directory bool) (*os.File, error) {
	var forbidden os.FileInfo
	var err error
	if blocked != "" {
		forbidden, err = os.Stat(blocked)
		if err != nil {
			return nil, err
		}
	}
	h, err := openVolume(path)
	if err != nil {
		return nil, err
	}
	current := os.NewFile(uintptr(h), path[:3])
	parts := strings.Split(path[3:], "\\")
	for i, name := range parts {
		if !validLeaf(name) {
			current.Close()
			return nil, errUnsafeState
		}
		kind := uint32(windows.FILE_DIRECTORY_FILE)
		if i == len(parts)-1 && !directory {
			kind = windows.FILE_NON_DIRECTORY_FILE
		}
		next, err := ntOpen(windows.Handle(current.Fd()), name, windows.GENERIC_READ, windows.FILE_OPEN, kind)
		current.Close()
		if err != nil {
			return nil, err
		}
		current = os.NewFile(uintptr(next), path)
		st, err := current.Stat()
		if err != nil || forbidden != nil && os.SameFile(st, forbidden) {
			current.Close()
			return nil, errUnsafeState
		}
	}
	return current, nil
}

// OpenStateDir requires a clean fixed-drive path. Only the final directory
// needs owner-only access. The volume root is managed by the OS.
func OpenStateDir(path string, create bool) (windows.Handle, error) {
	h, err := openVolume(path)
	if err != nil {
		return 0, err
	}
	if err = noGit(h); err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	parts := strings.Split(path[3:], "\\")
	for i, name := range parts {
		next, e := openDir(h, name, create, i == len(parts)-1, false)
		windows.CloseHandle(h)
		if e != nil {
			return 0, e
		}
		h = next
	}
	return h, nil
}

func openDir(parent windows.Handle, name string, create, private, exclusive bool) (windows.Handle, error) {
	if !validLeaf(name) {
		return 0, errUnsafeState
	}
	access, disp := uint32(windows.FILE_LIST_DIRECTORY|windows.FILE_TRAVERSE), uint32(windows.FILE_OPEN)
	if exclusive {
		access |= windows.DELETE
		disp = windows.FILE_CREATE
	}
	h, err := ntOpen(parent, name, access, disp, windows.FILE_DIRECTORY_FILE)
	if !exclusive && create && errors.Is(err, os.ErrNotExist) {
		h, err = ntOpen(parent, name, access, windows.FILE_OPEN_IF, windows.FILE_DIRECTORY_FILE)
	}
	if err != nil {
		return 0, err
	}
	if err = checkACL(h, private); err == nil {
		err = noGit(h)
	}
	if err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

// StateChild can create an exclusive staging directory with rename access.
func StateChild(parent windows.Handle, name string, create, exclusive bool) (windows.Handle, error) {
	return openDir(parent, name, create, true, exclusive)
}

func StateFile(parent windows.Handle, name string, access, disp uint32) (*os.File, error) {
	if !validLeaf(name) {
		return nil, errUnsafeState
	}
	h, err := ntOpen(parent, name, access, disp, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	if err = checkACL(h, true); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), name), nil
}

func LockStateFile(parent windows.Handle, name string, create bool) (*os.File, error) {
	disp := uint32(windows.FILE_OPEN)
	if create {
		disp = windows.FILE_OPEN_IF
	}
	f, err := StateFile(parent, name, windows.GENERIC_READ|windows.GENERIC_WRITE, disp)
	if err != nil {
		return nil, err
	}
	if err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil // Closing releases the lock.
}

func ReadStateFile(parent windows.Handle, name string, limit int64) ([]byte, error) {
	f, err := StateFile(parent, name, windows.GENERIC_READ, windows.FILE_OPEN)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() < 0 || st.Size() > limit {
		return nil, errUnsafeState
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	end, err := f.Stat()
	if err != nil || int64(len(b)) != st.Size() || end.Size() != st.Size() || !end.ModTime().Equal(st.ModTime()) {
		return nil, errUnsafeState
	}
	return b, nil
}

func StateNames(dir windows.Handle) ([]string, error) {
	var dup windows.Handle
	proc := windows.CurrentProcess()
	if err := windows.DuplicateHandle(proc, dir, proc, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "directory")
	defer f.Close()
	return f.Readdirnames(-1)
}

// OpenStateForMove opens an existing private leaf for handle-relative,
// same-volume rename. The caller owns the returned handle.
func OpenStateForMove(parent windows.Handle, name string, directory bool) (windows.Handle, error) {
	if !validLeaf(name) {
		return 0, errUnsafeState
	}
	kind := uint32(windows.FILE_NON_DIRECTORY_FILE)
	access := uint32(windows.DELETE)
	if directory {
		kind = windows.FILE_DIRECTORY_FILE
		access |= windows.FILE_TRAVERSE | windows.FILE_LIST_DIRECTORY
	}
	h, err := ntOpen(parent, name, access, windows.FILE_OPEN, kind|windows.FILE_WRITE_THROUGH)
	if err != nil {
		return 0, err
	}
	if err = checkACL(h, true); err == nil && directory {
		err = noGit(h)
	}
	if err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

func RenameState(h, parent windows.Handle, name string, replace bool) error {
	if !validLeaf(name) {
		return errUnsafeState
	}
	chars, err := windows.UTF16FromString(name)
	if err != nil || len(chars) > 256 {
		return errUnsafeState
	}
	var info struct {
		Replace uint32
		Parent  windows.Handle
		Length  uint32
		Name    [256]uint16
	}
	if replace {
		info.Replace = windows.FILE_RENAME_REPLACE_IF_EXISTS
	}
	info.Parent = parent
	info.Length = uint32(2 * (len(chars) - 1))
	copy(info.Name[:], chars)
	size := uint32(unsafe.Offsetof(info.Name)) + info.Length
	return winErr(windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&info)), size, windows.FileRenameInformation))
}

// WriteStateFile publishes a flushed temporary file by its handle.
func WriteStateFile(parent windows.Handle, name string, data []byte, exclusive bool) error {
	if !validLeaf(name) {
		return errUnsafeState
	}
	if !exclusive {
		old, err := StateFile(parent, name, windows.GENERIC_READ, windows.FILE_OPEN)
		if err == nil {
			old.Close()
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	f, err := StateFile(parent, ".tmp-"+rand.Text(), windows.GENERIC_WRITE|windows.DELETE, windows.FILE_CREATE)
	if err != nil {
		return err
	}
	h := windows.Handle(f.Fd())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = RenameState(h, parent, name, !exclusive)
	}
	if err != nil {
		_ = DeleteState(h)
	}
	return errors.Join(err, f.Close())
}

func DeleteState(h windows.Handle) error {
	flag := byte(1)
	return winErr(windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{}, &flag, 1, windows.FileDispositionInformation))
}
