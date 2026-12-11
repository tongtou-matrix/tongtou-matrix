//go:build windows

package transcript

import (
	"errors"
	"os"
	"path/filepath"
)

func openTranscriptDir(root string, create bool) (int, error) {
	if !filepath.IsAbs(root) {
		return -1, errors.New("state directory must be absolute")
	}
	for p := filepath.Clean(root); ; p = filepath.Dir(p) {
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
			return -1, ErrGitWorktreeForbidden
		} else if !os.IsNotExist(err) {
			return -1, err
		}
		if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return -1, errors.New("reparse point forbidden")
		} else if err != nil && !os.IsNotExist(err) {
			return -1, err
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return -1, ErrUnsupportedPlatformIsolation
}

func openChildDir(int, string, bool) (int, error)         { return -1, ErrUnsupportedPlatformIsolation }
func readAt(int, string) ([]byte, error)                  { return nil, ErrUnsupportedPlatformIsolation }
func writeAtomicAt(int, string, []byte) error             { return ErrUnsupportedPlatformIsolation }
func writeAtomicWithMode(int, string, []byte, bool) error { return ErrUnsupportedPlatformIsolation }
func withLock(int, func() error) error                    { return ErrUnsupportedPlatformIsolation }
func unlinkAt(int, string) error                          { return ErrUnsupportedPlatformIsolation }
func closeDir(int)                                        {}
func listNamesAt(int) ([]string, error)                   { return nil, ErrUnsupportedPlatformIsolation }
func fileBytesAt(int, string) (int64, error)              { return 0, ErrUnsupportedPlatformIsolation }
func (*Store) workspaceBytes(int) (int64, error)          { return 0, ErrUnsupportedPlatformIsolation }
