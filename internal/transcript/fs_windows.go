//go:build windows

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
	"sync"

	"golang.org/x/sys/windows"
)

var (
	dirMu     sync.Mutex
	dirNextID = 1
	dirRoots  = map[int]*os.Root{}
)

func putDir(r *os.Root) int {
	dirMu.Lock()
	id := dirNextID
	dirNextID++
	dirRoots[id] = r
	dirMu.Unlock()
	return id
}

func getDir(fd int) (*os.Root, error) {
	dirMu.Lock()
	r := dirRoots[fd]
	dirMu.Unlock()
	if r == nil {
		return nil, errors.New("invalid transcript directory handle")
	}
	return r, nil
}

func winAttrs(path string) (uint32, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.GetFileAttributes(p)
}

func isWinNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

func openStoreDir(root string, create bool) (int, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return -1, fmt.Errorf("state directory must be clean and absolute")
	}
	vol := filepath.VolumeName(root)
	if vol == "" {
		return -1, fmt.Errorf("state directory must be clean and absolute")
	}
	current := vol + string(filepath.Separator)
	rest := strings.TrimPrefix(root, current)
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		if _, err := winAttrs(filepath.Join(current, ".git")); err == nil || strings.EqualFold(part, ".git") {
			return -1, ErrGitWorktreeForbidden
		} else if !isWinNotExist(err) {
			return -1, err
		}
		next := filepath.Join(current, part)
		attrs, err := winAttrs(next)
		if isWinNotExist(err) && create {
			if mkErr := os.Mkdir(next, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return -1, mkErr
			}
			attrs, err = winAttrs(next)
		}
		if err != nil {
			return -1, err
		}
		if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return -1, errors.New("reparse point forbidden")
		}
		current = next
	}
	if _, err := winAttrs(filepath.Join(current, ".git")); err == nil {
		return -1, ErrGitWorktreeForbidden
	} else if !isWinNotExist(err) {
		return -1, err
	}
	r, err := os.OpenRoot(current)
	if err != nil {
		return -1, err
	}
	return putDir(r), nil
}

func openChildDir(parentFD int, name string, create bool) (int, error) {
	parent, err := getDir(parentFD)
	if err != nil {
		return -1, err
	}
	if create {
		if err := parent.Mkdir(name, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return -1, err
		}
	}
	sub, err := parent.OpenRoot(name)
	if err != nil {
		return -1, err
	}
	return putDir(sub), nil
}

func readAt(fd int, name string) ([]byte, error) {
	r, err := getDir(fd)
	if err != nil {
		return nil, err
	}
	file, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	h := windows.Handle(file.Fd())
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_DISK {
		return nil, fmt.Errorf("unsafe transcript file")
	}
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &st); err != nil {
		return nil, err
	}
	const maxTranscriptRead = 32 << 20
	size := int64(st.FileSizeHigh)<<32 | int64(st.FileSizeLow)
	if st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		st.NumberOfLinks != 1 || size < 0 || size > maxTranscriptRead {
		return nil, fmt.Errorf("unsafe transcript file")
	}
	b, err := io.ReadAll(io.LimitReader(file, maxTranscriptRead+1))
	var after windows.ByHandleFileInformation
	if err != nil || windows.GetFileInformationByHandle(h, &after) != nil {
		return nil, fmt.Errorf("transcript file changed during read")
	}
	sizeAfter := int64(after.FileSizeHigh)<<32 | int64(after.FileSizeLow)
	if len(b) > maxTranscriptRead ||
		after.VolumeSerialNumber != st.VolumeSerialNumber ||
		after.FileIndexHigh != st.FileIndexHigh ||
		after.FileIndexLow != st.FileIndexLow ||
		sizeAfter != size || int64(len(b)) != size {
		return nil, fmt.Errorf("transcript file changed during read")
	}
	return b, nil
}

func writeAtomicAt(fd int, name string, data []byte) error {
	return writeAtomicWithMode(fd, name, data, false)
}

func writeAtomicWithMode(fd int, name string, data []byte, exclusive bool) error {
	r, err := getDir(fd)
	if err != nil {
		return err
	}
	random := make([]byte, 12)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	tmp := ".tmp-" + hex.EncodeToString(random)
	file, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = r.Remove(tmp) }()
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
		return r.Link(tmp, name)
	}
	if info, err := r.Lstat(name); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			return fmt.Errorf("unsafe destination")
		}
		if err := checkSingleLink(r, name); err != nil {
			return fmt.Errorf("unsafe destination")
		}
	} else if !isWinNotExist(err) {
		return err
	}
	return r.Rename(tmp, name)
}

func checkSingleLink(r *os.Root, name string) error {
	f, err := r.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &st); err != nil {
		return err
	}
	if st.NumberOfLinks != 1 || st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("hardlink or reparse point")
	}
	return nil
}

func withLock(dirFD int, fn func() error) error {
	r, err := getDir(dirFD)
	if err != nil {
		return err
	}
	f, err := r.OpenFile(".transcript.lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open transcript lock: %w", err)
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &st); err != nil {
		return fmt.Errorf("stat transcript lock: %w", err)
	}
	if st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		st.NumberOfLinks != 1 {
		return fmt.Errorf("unsafe transcript lock")
	}
	var ov windows.Overlapped
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, ^uint32(0), ^uint32(0), &ov); err != nil {
		return fmt.Errorf("lock transcript lock: %w", err)
	}
	defer func() {
		var uov windows.Overlapped
		_ = windows.UnlockFileEx(h, 0, ^uint32(0), ^uint32(0), &uov)
	}()
	return fn()
}

func unlinkAt(fd int, name string) error {
	r, err := getDir(fd)
	if err != nil {
		return err
	}
	info, err := r.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
		return fmt.Errorf("unsafe purge target")
	}
	if err := checkSingleLink(r, name); err != nil {
		return fmt.Errorf("unsafe purge target")
	}
	return r.Remove(name)
}

func closeDir(fd int) {
	dirMu.Lock()
	r := dirRoots[fd]
	delete(dirRoots, fd)
	dirMu.Unlock()
	if r != nil {
		_ = r.Close()
	}
}

func listNamesAt(fd int) ([]string, error) {
	r, err := getDir(fd)
	if err != nil {
		return nil, err
	}
	f, err := r.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

func fileBytesAt(fd int, name string) (int64, error) {
	r, err := getDir(fd)
	if err != nil {
		return 0, err
	}
	info, err := r.Lstat(name)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
		return 0, fmt.Errorf("unsafe transcript file")
	}
	if err := checkSingleLink(r, name); err != nil {
		return 0, fmt.Errorf("unsafe transcript file")
	}
	return info.Size(), nil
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
