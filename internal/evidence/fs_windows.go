//go:build windows

package evidence

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

type packDir struct {
	parent, fd windows.Handle
	target     string
}

func packRoot(path string) (windows.Handle, error) {
	h, err := brand.OpenStateDir(path, false)
	if errors.Is(err, brand.ErrStateGit) {
		return 0, ErrGitWorktreeForbidden
	}
	return h, err
}

func openTrustedAnchor(path string) (*os.File, error) {
	dir, err := packRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(dir)
	f, err := brand.StateFile(dir, filepath.Base(path), windows.GENERIC_READ, windows.FILE_OPEN)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || st.Size() > 64<<10 {
		f.Close()
		return nil, ErrInvalidManifest
	}
	return f, nil
}

func createPackDirectory(stateDir, id string) (packDir, error) {
	if err := ValidPackID(id); err != nil {
		return packDir{}, err
	}
	state, err := packRoot(stateDir)
	if err != nil {
		return packDir{}, err
	}
	defer windows.CloseHandle(state)
	parent, err := brand.StateChild(state, "evidence", true, false)
	if err != nil {
		return packDir{}, err
	}
	fd, err := brand.StateChild(parent, ".pack-"+rand.Text(), true, true)
	if err != nil {
		windows.CloseHandle(parent)
		return packDir{}, err
	}
	return packDir{parent, fd, id}, nil
}

func openPackDirectory(path string) (packDir, error) {
	if err := ValidPackID(filepath.Base(path)); err != nil {
		return packDir{}, err
	}
	fd, err := packRoot(path)
	return packDir{fd: fd}, err
}

func (p packDir) close() {
	windows.CloseHandle(p.fd)
	if p.parent != 0 {
		windows.CloseHandle(p.parent)
	}
}

func (p packDir) write(name string, b []byte) error { return brand.WriteStateFile(p.fd, name, b, true) }
func (p packDir) read(name string) ([]byte, error)  { return brand.ReadStateFile(p.fd, name, 16<<20) }
func (p packDir) names() ([]string, error)          { return brand.StateNames(p.fd) }

func (p packDir) rollback(names []string) {
	defer p.close()
	for _, name := range names {
		f, err := brand.StateFile(p.fd, name, windows.DELETE, windows.FILE_OPEN)
		if err == nil {
			brand.DeleteState(windows.Handle(f.Fd()))
			f.Close()
		}
	}
	brand.DeleteState(p.fd)
}
func (p packDir) publish() error {
	err := brand.RenameState(p.fd, p.parent, p.target, false)
	if errors.Is(err, os.ErrExist) {
		return ErrPackExists
	}
	return err
}

func listPacksBound(root string) ([]PackSummary, error) {
	parent, err := packRoot(root)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(parent)
	names, err := brand.StateNames(parent)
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
		fd, err := brand.StateChild(parent, name, false, false)
		if err != nil {
			return nil, err
		}
		file := os.NewFile(uintptr(fd), name)
		info, err := file.Stat()
		if err != nil {
			file.Close()
			return nil, err
		}
		path := filepath.Join(root, name)
		v, verifyErr := verifyPackOpenedWithTrustAnchor(path, packDir{fd: fd}, pub)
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

func openRollbackRoot(_ string) (int, error) { return -1, ErrUnsupportedPlatformIsolation }
func closeRollbackRoot(_ int)                {}
func openRollbackAt(_ int, _ string) (*os.File, string, error) {
	return nil, "", ErrUnsupportedPlatformIsolation
}
