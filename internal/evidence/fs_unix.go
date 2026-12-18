//go:build !windows

package evidence

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type packDir struct {
	parent int
	fd     int
	name   string
	target string
}

var beforePackReadHook func(string) // deterministic fd versus pathname replacement seam
var gitProbe = unix.Fstatat

func openTrustedAnchor(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_NOFOLLOW|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size < 0 || st.Size > 64*1024 {
		unix.Close(fd)
		return nil, errors.New("invalid trust anchor file")
	}
	return os.NewFile(uintptr(fd), path), nil
}

func isSafeDirPerm(info os.FileInfo) bool { return info.Mode().Perm()&0022 == 0 }

func checkGitAt(fd int) error {
	var st unix.Stat_t
	err := gitProbe(fd, ".git", &st, unix.AT_SYMLINK_NOFOLLOW)
	if err == nil {
		return ErrGitWorktreeForbidden
	}
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	return err
}
func openTrustedDir(path string, create bool) (int, error) {
	return openStepwiseDir(path, create, true)
}

func openStepwiseDir(path string, create, forbidGit bool) (int, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return -1, fmt.Errorf("absolute clean path required")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if part == "" {
			continue
		}
		if strings.EqualFold(part, ".git") {
			unix.Close(fd)
			return -1, ErrGitWorktreeForbidden
		}
		if forbidGit {
			if err := checkGitAt(fd); err != nil {
				unix.Close(fd)
				return -1, err
			}
		}
		if create {
			if err := unix.Mkdirat(fd, part, 0700); err != nil && err != unix.EEXIST {
				unix.Close(fd)
				return -1, err
			}
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		var st unix.Stat_t
		if err := unix.Fstat(next, &st); err != nil || st.Mode&0022 != 0 {
			unix.Close(next)
			return -1, fmt.Errorf("insecure directory ancestor: %s", part)
		}
		fd = next
	}
	if forbidGit {
		if err := checkGitAt(fd); err != nil {
			unix.Close(fd)
			return -1, err
		}
	}
	return fd, nil
}
func createPackDirectory(stateDir, id string) (packDir, error) {
	if err := ValidPackID(id); err != nil {
		return packDir{}, err
	}
	stateFD, err := openTrustedDir(stateDir, false)
	if err != nil {
		return packDir{}, err
	}
	defer unix.Close(stateFD)
	if err := unix.Mkdirat(stateFD, "evidence", 0700); err != nil && err != unix.EEXIST {
		return packDir{}, err
	}
	parent, err := unix.Openat(stateFD, "evidence", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return packDir{}, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(parent, &st); err != nil || st.Mode&0022 != 0 {
		unix.Close(parent)
		return packDir{}, fmt.Errorf("insecure evidence directory")
	}
	if err := unix.Fstatat(parent, id, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		unix.Close(parent)
		return packDir{}, ErrPackExists
	} else if !errors.Is(err, unix.ENOENT) {
		unix.Close(parent)
		return packDir{}, err
	}
	rnd := make([]byte, 12)
	if _, err := rand.Read(rnd); err != nil {
		unix.Close(parent)
		return packDir{}, err
	}
	staging := "." + id + "-" + hex.EncodeToString(rnd)
	if err := unix.Mkdirat(parent, staging, 0700); err != nil {
		unix.Close(parent)
		return packDir{}, err
	}
	fd, err := unix.Openat(parent, staging, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Unlinkat(parent, staging, unix.AT_REMOVEDIR)
		unix.Close(parent)
		return packDir{}, err
	}
	return packDir{parent: parent, fd: fd, name: staging, target: id}, nil
}
func openPackDirectory(path string) (packDir, error) {
	if err := ValidPackID(filepath.Base(path)); err != nil {
		return packDir{}, err
	}
	parent, err := openTrustedDir(filepath.Dir(path), false)
	if err != nil {
		return packDir{}, err
	}
	fd, err := unix.Openat(parent, filepath.Base(path), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Close(parent)
		return packDir{}, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&0022 != 0 {
		unix.Close(fd)
		unix.Close(parent)
		return packDir{}, fmt.Errorf("insecure pack directory")
	}
	return packDir{parent: parent, fd: fd, name: filepath.Base(path)}, nil
}
func (p packDir) close() { unix.Close(p.fd); unix.Close(p.parent) }
func (p packDir) write(name string, body []byte) error {
	fd, err := unix.Openat(p.fd, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), name)
	_, err = file.Write(body)
	if err == nil {
		err = file.Sync()
	}
	var st unix.Stat_t
	if err == nil {
		if statErr := unix.Fstat(fd, &st); statErr != nil || st.Nlink != 1 {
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
	fd, err := unix.Openat(p.fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if beforePackReadHook != nil {
		beforePackReadHook(name)
	}
	var before unix.Stat_t
	if err := unix.Fstat(fd, &before); err != nil || before.Mode&unix.S_IFMT != unix.S_IFREG || before.Size < 0 || before.Size > 16<<20 {
		return nil, fmt.Errorf("invalid pack file")
	}
	if before.Nlink != 1 || before.Mode&0o077 != 0 {
		return nil, fmt.Errorf("hardlink forbidden")
	}
	if afterPackPreStatHook != nil {
		afterPackPreStatHook(name)
	}
	b, err := io.ReadAll(io.LimitReader(file, 16<<20+1))
	var after unix.Stat_t
	if err != nil || unix.Fstat(fd, &after) != nil || len(b) > 16<<20 || after.Dev != before.Dev || after.Ino != before.Ino || after.Size != before.Size || int64(len(b)) != before.Size {
		return nil, fmt.Errorf("pack file changed during read")
	}
	return b, nil
}

var afterPackPreStatHook func(string)

func (p packDir) names() ([]string, error) {
	dup, err := unix.Dup(p.fd)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(dup), p.name)
	defer file.Close()
	return file.Readdirnames(-1)
}

// listPacksBound holds the evidence directory fd throughout enumeration and verification.
func listPacksBound(root string) ([]PackSummary, error) {
	parent, err := openTrustedDir(root, false)
	if err != nil {
		return nil, err
	}
	defer unix.Close(parent)
	dup, err := unix.Dup(parent)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), root)
	names, err := f.Readdirnames(-1)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	var out []PackSummary
	pub, err := trustedEvidencePublicKey()
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if ValidPackID(name) != nil {
			continue
		}
		fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var st unix.Stat_t
		err = unix.Fstat(fd, &st)
		if err == nil && st.Mode&0o022 != 0 {
			err = fmt.Errorf("insecure pack directory")
		}
		if err == nil {
			err = checkGitAt(fd)
		}
		if err != nil {
			unix.Close(fd)
			return nil, err
		}
		file := os.NewFile(uintptr(fd), name)
		info, err := file.Stat()
		if err != nil {
			file.Close()
			return nil, err
		}
		dir := packDir{parent: -1, fd: fd, name: name}
		path := filepath.Join(root, name)
		v, verifyErr := verifyPackOpenedWithTrustAnchor(path, dir, pub)
		file.Close()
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
func openRollbackRoot(path string) (int, error) { return openStepwiseDir(path, false, false) }
func closeRollbackRoot(fd int)                  { _ = unix.Close(fd) }
func openRollbackAt(rootFD int, rel string) (*os.File, string, error) {
	fd, err := unix.Dup(rootFD)
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		if strings.EqualFold(part, ".git") {
			unix.Close(fd)
			return nil, "UNSAFE_PATH", nil
		}
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		} else {
			flags |= unix.O_NONBLOCK
		}
		next, e := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if e != nil {
			if errors.Is(e, unix.ENOENT) {
				return nil, "MISSING", nil
			}
			if errors.Is(e, unix.ELOOP) || errors.Is(e, unix.ENOTDIR) {
				return nil, "UNSAFE_PATH", nil
			}
			return nil, "", e
		}
		fd = next
		var st unix.Stat_t
		if e = unix.Fstat(fd, &st); e != nil {
			unix.Close(fd)
			return nil, "", e
		}
		if i < len(parts)-1 && st.Mode&unix.S_IFMT != unix.S_IFDIR || i == len(parts)-1 && st.Mode&unix.S_IFMT != unix.S_IFREG {
			unix.Close(fd)
			return nil, "UNSAFE_PATH", nil
		}
	}
	return os.NewFile(uintptr(fd), rel), "", nil
}
func (p packDir) rollback(names []string) {
	for _, name := range names {
		_ = unix.Unlinkat(p.fd, name, 0)
	}
	unix.Close(p.fd)
	_ = unix.Unlinkat(p.parent, p.name, unix.AT_REMOVEDIR)
	unix.Close(p.parent)
}

func (p packDir) publish() error {
	if err := unix.Fsync(p.fd); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Fstatat(p.parent, p.target, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		return ErrPackExists
	} else if !errors.Is(err, unix.ENOENT) {
		return err
	}
	if err := unix.Renameat(p.parent, p.name, p.parent, p.target); err != nil {
		return err
	}
	if err := unix.Fsync(p.parent); err != nil {
		if reverseErr := unix.Renameat(p.parent, p.target, p.parent, p.name); reverseErr != nil {
			return errors.Join(err, reverseErr)
		}
		return err
	}
	return nil
}
