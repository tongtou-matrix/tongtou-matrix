//go:build windows

package observe

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const auditName = "audit.jsonl"

// openLockedAudit pins the audit directory with os.Root (no reparse-point
// traversal), locks audit.jsonl exclusively with LockFileEx, and verifies
// file identity before and after acquiring the lock.
func openLockedAudit(dir string, create bool) (*os.File, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, errors.New("private audit directory required")
	}
	attrs, err := winFileAttrs(dir)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, errors.New("private audit directory required")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	flags := os.O_RDWR | os.O_APPEND
	if create {
		flags |= os.O_CREATE
	}
	f, err := root.OpenFile(auditName, flags, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockAuditWindows(root, f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func winFileAttrs(path string) (uint32, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.GetFileAttributes(p)
}

func lockAuditWindows(root *os.Root, f *os.File) error {
	h := windows.Handle(f.Fd())
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_DISK {
		return errors.New("unsafe audit journal")
	}
	var before windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &before); err != nil {
		return err
	}
	if before.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		before.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		before.NumberOfLinks != 1 {
		return errors.New("unsafe audit journal")
	}
	var ov windows.Overlapped
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, ^uint32(0), ^uint32(0), &ov); err != nil {
		return err
	}
	cur, err := root.Open(auditName)
	if err != nil {
		return err
	}
	var current windows.ByHandleFileInformation
	infoErr := windows.GetFileInformationByHandle(windows.Handle(cur.Fd()), &current)
	_ = cur.Close()
	if infoErr != nil ||
		current.VolumeSerialNumber != before.VolumeSerialNumber ||
		current.FileIndexHigh != before.FileIndexHigh ||
		current.FileIndexLow != before.FileIndexLow ||
		current.NumberOfLinks != 1 ||
		current.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("audit journal changed during lock")
	}
	return nil
}
