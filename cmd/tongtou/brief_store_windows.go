//go:build windows

package main

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const maxBriefReceiptBytes = 2 << 20

var errBriefStoreUnsafe = errors.New("unsafe brief store path or file")

type winBriefInfo = windows.ByHandleFileInformation

type briefStore struct {
	path     string
	dirs     []windows.Handle
	dir      windows.Handle
	identity winBriefInfo
	listMu   sync.Mutex
	mu       sync.Mutex
	lockFile *os.File
}

func winBriefID(id string) bool { return validBriefStoreID(id) && filepath.IsLocal(id) }

// Retain each ancestor without delete sharing. The final directory may
// move between transactions; reads stay relative to its original handle.
func openBriefStore(root, workspaceID string, create bool) (*briefStore, error) {
	if !winBriefID(workspaceID) || !filepath.IsAbs(root) || root != filepath.Clean(root) ||
		len(filepath.VolumeName(root)) != 2 || len(root) <= 3 || !filepath.IsLocal(root[3:]) {
		return nil, errBriefStoreUnsafe
	}
	drive, err := windows.UTF16PtrFromString(root[:3])
	if err != nil || (windows.GetDriveType(drive) != windows.DRIVE_FIXED && windows.GetDriveType(drive) != windows.DRIVE_REMOVABLE) {
		return nil, errBriefStoreUnsafe
	}
	s := &briefStore{path: "\\\\?\\" + root[:3]}
	for _, part := range append([]string{""}, strings.Split(root[3:], "\\")...) {
		if strings.TrimRight(part, ". ") != part {
			s.close()
			return nil, errBriefStoreUnsafe
		}
		s.path = filepath.Join(s.path, part)
		h, _, err := openWinBriefDir(s.path, create && part != "", false)
		if err != nil {
			s.close()
			return nil, err
		}
		s.dirs = append(s.dirs, h)
	}
	s.path = filepath.Join(s.path, workspaceID)
	s.dir, s.identity, err = openWinBriefDir(s.path, create, true)
	if err != nil {
		s.close()
		return nil, err
	}
	s.dirs = append(s.dirs, s.dir)
	return s, nil
}

func openWinBriefDir(path string, create, movable bool) (windows.Handle, winBriefInfo, error) {
	var info winBriefInfo
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, info, err
	}
	access, share := uint32(windows.FILE_READ_ATTRIBUTES|windows.FILE_LIST_DIRECTORY), uint32(windows.FILE_SHARE_READ)
	if movable {
		share |= windows.FILE_SHARE_DELETE
	}
	h, err := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if create && errors.Is(err, fs.ErrNotExist) {
		if err := windows.CreateDirectory(p, nil); err != nil && !errors.Is(err, fs.ErrExist) {
			return 0, info, err
		}
		return openWinBriefDir(path, false, movable)
	}
	if err != nil {
		return 0, info, err
	}
	err = windows.GetFileInformationByHandle(h, &info)
	if err == nil && info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != windows.FILE_ATTRIBUTE_DIRECTORY {
		err = errBriefStoreUnsafe
	}
	if err != nil {
		windows.CloseHandle(h)
		return 0, info, err
	}
	return h, info, nil
}

func (s *briefStore) close() {
	if s.lockFile != nil {
		s.unlock()
	}
	for _, h := range s.dirs {
		windows.CloseHandle(h)
	}
}

func winBriefFileInfo(f *os.File) (winBriefInfo, error) {
	var info winBriefInfo
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return info, err
	}
	const bad = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_DEVICE
	if info.FileAttributes&bad != 0 || info.NumberOfLinks != 1 || info.FileSizeHigh != 0 || info.FileSizeLow > maxBriefReceiptBytes {
		return info, errBriefStoreUnsafe
	}
	return info, nil
}

// Only callers with a single validated leaf name may open a file here.
// FILE_OPEN_REPARSE_POINT lets us inspect the link itself, never its target.
func (s *briefStore) openFile(name string, access, share, disposition uint32) (*os.File, winBriefInfo, error) {
	leaf, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, winBriefInfo{}, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: s.dir, ObjectName: leaf, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES, &oa,
		&windows.IO_STATUS_BLOCK{}, nil, 0, share, disposition,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		var st windows.NTStatus
		if errors.As(err, &st) {
			return nil, winBriefInfo{}, st.Errno()
		}
		return nil, winBriefInfo{}, err
	}
	f := os.NewFile(uintptr(h), name)
	info, err := winBriefFileInfo(f)
	if err != nil {
		f.Close()
		return nil, info, err
	}
	return f, info, nil
}

func (s *briefStore) lock(nonblocking bool) error {
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK)
	if nonblocking {
		if !s.mu.TryLock() {
			return windows.ERROR_LOCK_VIOLATION
		}
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	} else {
		s.mu.Lock()
	}
	f, _, err := s.openFile(".brief.lock", windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN_IF)
	if err == nil {
		err = windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
		if err == nil {
			s.lockFile = f
			return nil
		}
		f.Close()
	}
	s.mu.Unlock()
	return err
}

func (s *briefStore) tryLock() (bool, error) {
	err := s.lock(true)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

func (s *briefStore) unlock() {
	windows.UnlockFileEx(windows.Handle(s.lockFile.Fd()), 0, 1, 0, &windows.Overlapped{})
	s.lockFile.Close()
	s.lockFile = nil
	s.mu.Unlock()
}

func (s *briefStore) write(id string, data []byte) error {
	if err := s.lock(false); err != nil {
		return err
	}
	defer s.unlock()
	return s.writeLocked(id, data)
}

func (s *briefStore) replace(id string, data []byte) error {
	if err := s.lock(false); err != nil {
		return err
	}
	defer s.unlock()
	return s.replaceLocked(id, data)
}

func (s *briefStore) writeLocked(id string, data []byte) error {
	return s.publish(id, data, false)
}

func (s *briefStore) replaceLocked(id string, data []byte) error {
	return s.publish(id, data, true)
}

func sameWinBriefFile(a, b winBriefInfo) bool {
	return a.VolumeSerialNumber == b.VolumeSerialNumber && a.FileIndexHigh == b.FileIndexHigh && a.FileIndexLow == b.FileIndexLow
}

func discardWinBriefTemp(f *os.File) error {
	remove := byte(1)
	return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &remove, 1)
}

func (s *briefStore) cleanTemps() error {
	names, err := s.directoryNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		suffix, ok := strings.CutPrefix(name, ".tmp-")
		if !ok || !validBriefStoreID(suffix) {
			continue
		}
		f, _, err := s.openFile(name, windows.DELETE, 0, windows.FILE_OPEN)
		if err != nil {
			continue
		}
		err = discardWinBriefTemp(f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *briefStore) publish(id string, data []byte, replace bool) (err error) {
	if !winBriefID(id) || len(data) > maxBriefReceiptBytes {
		return errBriefStoreUnsafe
	}
	// MoveFileEx is path-based. Pin the final directory against renames
	// too, and ensure it still names the original workspace.
	pin, workspace, err := openWinBriefDir(s.path, false, false)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(pin)
	if !sameWinBriefFile(workspace, s.identity) {
		return errBriefStoreUnsafe
	}
	if err := s.cleanTemps(); err != nil {
		return err
	}

	temp := ".tmp-" + rand.Text()
	f, info, err := s.openFile(temp, windows.GENERIC_WRITE|windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, windows.FILE_CREATE)
	if err != nil {
		return err
	}
	defer f.Close()
	defer func() {
		if err != nil {
			_ = discardWinBriefTemp(f)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	info.FileSizeLow = uint32(len(data))
	return s.moveTemp(temp, id+".json", info, replace)
}

func (s *briefStore) moveTemp(temp, name string, opened winBriefInfo, replace bool) error {
	from, err := windows.UTF16PtrFromString(filepath.Join(s.path, temp))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(filepath.Join(s.path, name))
	if err != nil {
		return err
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	for delay := time.Millisecond; ; delay *= 2 {
		if replace {
			old, _, err := s.openReceipt(name)
			if err != nil {
				return err
			}
			old.Close()
		}
		check, named, err := s.openFile(temp, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN)
		if err != nil {
			return err
		}
		check.Close()
		if !sameWinBriefFile(opened, named) || opened.FileSizeLow != named.FileSizeLow {
			return errBriefStoreUnsafe
		}
		err = windows.MoveFileEx(from, to, flags)
		// Windows may briefly refuse replacement while a reader is open.
		if !replace || delay >= 32*time.Millisecond || (err != windows.ERROR_SHARING_VIOLATION && err != windows.ERROR_ACCESS_DENIED) {
			return err
		}
		time.Sleep(delay)
	}
}

func (s *briefStore) openReceipt(name string) (*os.File, winBriefInfo, error) {
	return s.openFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, windows.FILE_OPEN)
}

func (s *briefStore) read(id string) ([]byte, error) {
	if !winBriefID(id) {
		return nil, errBriefStoreUnsafe
	}
	f, before, err := s.openReceipt(id + ".json")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBriefReceiptBytes+1))
	if err != nil {
		return nil, err
	}
	after, err := winBriefFileInfo(f)
	if err != nil {
		return nil, err
	}
	if after.FileSizeLow != uint32(len(data)) || after.FileSizeLow != before.FileSizeLow || after.LastWriteTime != before.LastWriteTime {
		return nil, errBriefStoreUnsafe
	}
	return data, nil
}

func (s *briefStore) directoryNames() ([]string, error) {
	// DuplicateHandle shares directory enumeration state, so serialize scans.
	s.listMu.Lock()
	defer s.listMu.Unlock()
	var h windows.Handle
	proc := windows.CurrentProcess()
	if err := windows.DuplicateHandle(proc, s.dir, proc, &h, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(h), s.path)
	defer dir.Close()
	return dir.Readdirnames(-1)
}

func (s *briefStore) list() ([]string, error) {
	names, err := s.directoryNames()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0)
	for _, name := range names {
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || !winBriefID(id) {
			continue
		}
		f, _, err := s.openReceipt(name)
		if err != nil {
			return nil, err
		}
		f.Close()
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}
