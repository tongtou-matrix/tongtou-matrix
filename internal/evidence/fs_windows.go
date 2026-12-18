//go:build windows

package evidence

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

type winPackState struct {
	parent *os.Root
	dir    *os.Root
	name   string
	target string
}

type packDir struct {
	s *winPackState
}

var (
	rollbackMu     sync.Mutex
	rollbackNextID = 1
	rollbackRoots  = map[int]*os.Root{}
)

func isSafeDirPerm(os.FileInfo) bool { return true }

func winAttrs(path string) (uint32, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.GetFileAttributes(p)
}

func isReparseOrNotDir(path string) (bool, error) {
	attrs, err := winAttrs(path)
	if err != nil {
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func isWinNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

func hasGitEntry(dir string) error {
	_, err := winAttrs(filepath.Join(dir, ".git"))
	if err == nil {
		return ErrGitWorktreeForbidden
	}
	if isWinNotExist(err) {
		return nil
	}
	return err
}

func openStepwiseRoot(path string, create, forbidGit bool) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("absolute clean path required")
	}
	vol := filepath.VolumeName(path)
	if vol == "" {
		return nil, fmt.Errorf("absolute clean path required")
	}
	current := vol + string(filepath.Separator)
	rest := strings.TrimPrefix(path, current)
	parts := strings.Split(rest, string(filepath.Separator))
	for _, part := range parts {
		if part == "" {
			continue
		}
		if strings.EqualFold(part, ".git") {
			return nil, ErrGitWorktreeForbidden
		}
		if forbidGit {
			if err := hasGitEntry(current); err != nil {
				return nil, err
			}
		}
		next := filepath.Join(current, part)
		if create {
			if err := os.Mkdir(next, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				return nil, err
			}
		}
		bad, err := isReparseOrNotDir(next)
		if err != nil {
			return nil, err
		}
		if bad {
			return nil, fmt.Errorf("insecure directory ancestor: %s", part)
		}
		current = next
	}
	if forbidGit {
		if err := hasGitEntry(current); err != nil {
			return nil, err
		}
	}
	return os.OpenRoot(current)
}

func openTrustedAnchor(path string) (*os.File, error) {
	clean := filepath.Clean(path)
	attrs, err := winAttrs(clean)
	if err != nil {
		return nil, err
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, errors.New("invalid trust anchor file")
	}
	r, err := os.OpenRoot(filepath.Dir(clean))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	f, err := r.Open(filepath.Base(clean))
	if err != nil {
		return nil, err
	}
	h := windows.Handle(f.Fd())
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_DISK {
		_ = f.Close()
		return nil, errors.New("invalid trust anchor file")
	}
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &st); err != nil {
		_ = f.Close()
		return nil, err
	}
	size := int64(st.FileSizeHigh)<<32 | int64(st.FileSizeLow)
	if st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		size < 0 || size > 64*1024 {
		_ = f.Close()
		return nil, errors.New("invalid trust anchor file")
	}
	return f, nil
}

func createPackDirectory(stateDir, id string) (packDir, error) {
	if err := ValidPackID(id); err != nil {
		return packDir{}, err
	}
	stateRoot, err := openStepwiseRoot(stateDir, false, true)
	if err != nil {
		return packDir{}, err
	}
	defer stateRoot.Close()
	if err := stateRoot.Mkdir("evidence", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return packDir{}, err
	}
	parent, err := stateRoot.OpenRoot("evidence")
	if err != nil {
		return packDir{}, err
	}
	if _, err := parent.Lstat(id); err == nil {
		_ = parent.Close()
		return packDir{}, ErrPackExists
	} else if !isWinNotExist(err) {
		_ = parent.Close()
		return packDir{}, err
	}
	rnd := make([]byte, 12)
	if _, err := rand.Read(rnd); err != nil {
		_ = parent.Close()
		return packDir{}, err
	}
	staging := "." + id + "-" + hex.EncodeToString(rnd)
	if err := parent.Mkdir(staging, 0o700); err != nil {
		_ = parent.Close()
		return packDir{}, err
	}
	dir, err := parent.OpenRoot(staging)
	if err != nil {
		_ = parent.Remove(staging)
		_ = parent.Close()
		return packDir{}, err
	}
	return packDir{s: &winPackState{parent: parent, dir: dir, name: staging, target: id}}, nil
}

func openPackDirectory(path string) (packDir, error) {
	base := filepath.Base(path)
	if err := ValidPackID(base); err != nil {
		return packDir{}, err
	}
	parent, err := openStepwiseRoot(filepath.Dir(path), false, true)
	if err != nil {
		return packDir{}, err
	}
	dir, err := parent.OpenRoot(base)
	if err != nil {
		_ = parent.Close()
		return packDir{}, err
	}
	return packDir{s: &winPackState{parent: parent, dir: dir, name: base}}, nil
}

func (p packDir) close() {
	if p.s == nil {
		return
	}
	if p.s.dir != nil {
		_ = p.s.dir.Close()
		p.s.dir = nil
	}
	if p.s.parent != nil {
		_ = p.s.parent.Close()
		p.s.parent = nil
	}
}

func (p packDir) write(name string, body []byte) error {
	if p.s == nil || p.s.dir == nil {
		return errors.New("pack directory closed")
	}
	file, err := p.s.dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(body)
	if err == nil {
		err = file.Sync()
	}
	if err == nil {
		var st windows.ByHandleFileInformation
		if statErr := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &st); statErr != nil || st.NumberOfLinks != 1 {
			err = fmt.Errorf("hardlink forbidden")
		}
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (p packDir) read(name string) ([]byte, error) {
	if p.s == nil || p.s.dir == nil {
		return nil, errors.New("pack directory closed")
	}
	file, err := p.s.dir.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	h := windows.Handle(file.Fd())
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_DISK {
		return nil, fmt.Errorf("invalid pack file")
	}
	var before windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &before); err != nil {
		return nil, fmt.Errorf("invalid pack file")
	}
	sizeBefore := int64(before.FileSizeHigh)<<32 | int64(before.FileSizeLow)
	if before.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		before.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		sizeBefore < 0 || sizeBefore > 16<<20 {
		return nil, fmt.Errorf("invalid pack file")
	}
	if before.NumberOfLinks != 1 {
		return nil, fmt.Errorf("hardlink forbidden")
	}
	b, err := io.ReadAll(io.LimitReader(file, 16<<20+1))
	var after windows.ByHandleFileInformation
	if err != nil || windows.GetFileInformationByHandle(h, &after) != nil {
		return nil, fmt.Errorf("pack file changed during read")
	}
	sizeAfter := int64(after.FileSizeHigh)<<32 | int64(after.FileSizeLow)
	if len(b) > 16<<20 ||
		after.VolumeSerialNumber != before.VolumeSerialNumber ||
		after.FileIndexHigh != before.FileIndexHigh ||
		after.FileIndexLow != before.FileIndexLow ||
		sizeAfter != sizeBefore || int64(len(b)) != sizeBefore {
		return nil, fmt.Errorf("pack file changed during read")
	}
	return b, nil
}

func (p packDir) names() ([]string, error) {
	if p.s == nil || p.s.dir == nil {
		return nil, errors.New("pack directory closed")
	}
	f, err := p.s.dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

func (p packDir) rollback(names []string) {
	if p.s == nil {
		return
	}
	if p.s.dir != nil {
		for _, name := range names {
			_ = p.s.dir.Remove(name)
		}
		_ = p.s.dir.Close()
		p.s.dir = nil
	}
	if p.s.parent != nil {
		_ = p.s.parent.RemoveAll(p.s.name)
		_ = p.s.parent.Close()
		p.s.parent = nil
	}
}

func (p packDir) publish() error {
	if p.s == nil || p.s.parent == nil || p.s.dir == nil {
		return errors.New("pack directory closed")
	}
	if _, err := p.s.parent.Lstat(p.s.target); err == nil {
		return ErrPackExists
	} else if !isWinNotExist(err) {
		return err
	}
	// Windows does not allow renaming a directory while a handle to it is open.
	if err := p.s.dir.Close(); err != nil {
		return err
	}
	p.s.dir = nil
	return p.s.parent.Rename(p.s.name, p.s.target)
}

func listPacksBound(root string) ([]PackSummary, error) {
	parent, err := openStepwiseRoot(root, false, true)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	f, err := parent.Open(".")
	if err != nil {
		return nil, err
	}
	names, err := f.Readdirnames(-1)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	pub, err := trustedEvidencePublicKey()
	if err != nil {
		return nil, err
	}
	var out []PackSummary
	for _, name := range names {
		if ValidPackID(name) != nil {
			continue
		}
		info, err := parent.Lstat(name)
		if err != nil {
			if isWinNotExist(err) {
				continue
			}
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			continue
		}
		sub, err := parent.OpenRoot(name)
		if err != nil {
			continue
		}
		if _, gitErr := sub.Lstat(".git"); gitErr == nil {
			_ = sub.Close()
			return nil, ErrGitWorktreeForbidden
		}
		dir := packDir{s: &winPackState{dir: sub, name: name}}
		path := filepath.Join(root, name)
		v, verifyErr := verifyPackOpenedWithTrustAnchor(path, dir, pub)
		_ = sub.Close()
		s := PackSummary{
			SchemaVer:         v.SchemaVer,
			PackID:            name,
			PackPath:          path,
			ModTimeUTC:        info.ModTime().UTC(),
			IntegrityOK:       v.IntegrityOK,
			ReviewSatisfied:   v.ReviewSatisfied,
			DrillOK:           v.DrillOK,
			OfficialPass:      v.OfficialPass && verifyErr == nil,
			SeatHeterogeneity: v.SeatHeterogeneity,
			ExitCode:          ExitCode(v, verifyErr, false),
		}
		if verifyErr == nil {
			s.RouteMode, s.ReviewOutcome = v.Manifest.RouteMode, v.Manifest.ReviewOutcome
		} else {
			s.VerifyError = verifyErr.Error()
		}
		out = append(out, s)
	}
	return out, nil
}

func openRollbackRoot(path string) (int, error) {
	r, err := openStepwiseRoot(path, false, false)
	if err != nil {
		return -1, err
	}
	rollbackMu.Lock()
	id := rollbackNextID
	rollbackNextID++
	rollbackRoots[id] = r
	rollbackMu.Unlock()
	return id, nil
}

func closeRollbackRoot(fd int) {
	rollbackMu.Lock()
	r := rollbackRoots[fd]
	delete(rollbackRoots, fd)
	rollbackMu.Unlock()
	if r != nil {
		_ = r.Close()
	}
}

func openRollbackAt(rootFD int, rel string) (*os.File, string, error) {
	rollbackMu.Lock()
	r := rollbackRoots[rootFD]
	rollbackMu.Unlock()
	if r == nil {
		return nil, "", errors.New("invalid rollback root")
	}
	slash := filepath.ToSlash(rel)
	parts := strings.Split(slash, "/")
	for i, part := range parts {
		if strings.EqualFold(part, ".git") || part == "" || part == "." || part == ".." {
			return nil, "UNSAFE_PATH", nil
		}
		prefix := filepath.FromSlash(strings.Join(parts[:i+1], "/"))
		info, err := r.Lstat(prefix)
		if err != nil {
			if isWinNotExist(err) {
				return nil, "MISSING", nil
			}
			return nil, "UNSAFE_PATH", nil
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			return nil, "UNSAFE_PATH", nil
		}
		if i < len(parts)-1 && !info.IsDir() {
			return nil, "UNSAFE_PATH", nil
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return nil, "UNSAFE_PATH", nil
		}
	}
	f, err := r.Open(filepath.FromSlash(slash))
	if err != nil {
		if isWinNotExist(err) {
			return nil, "MISSING", nil
		}
		return nil, "UNSAFE_PATH", nil
	}
	ft, err := windows.GetFileType(windows.Handle(f.Fd()))
	if err != nil || ft != windows.FILE_TYPE_DISK {
		_ = f.Close()
		return nil, "UNSAFE_PATH", nil
	}
	return f, "", nil
}
