//go:build windows

package transcript

import (
	"errors"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

func openStoreDir(root string, create bool) (int, error) {
	h, err := brand.OpenStateDir(root, create)
	if errors.Is(err, brand.ErrStateGit) {
		return -1, ErrGitWorktreeForbidden
	}
	return int(h), err
}

func openChildDir(parent int, name string, create bool) (int, error) {
	h, err := brand.StateChild(windows.Handle(parent), name, create, false)
	return int(h), err
}

func closeDir(fd int) { windows.CloseHandle(windows.Handle(fd)) }
func readAt(fd int, name string) ([]byte, error) {
	return brand.ReadStateFile(windows.Handle(fd), name, 32<<20)
}
func writeAtomicAt(fd int, name string, b []byte) error {
	return writeAtomicWithMode(fd, name, b, false)
}
func writeAtomicWithMode(fd int, name string, b []byte, exclusive bool) error {
	return brand.WriteStateFile(windows.Handle(fd), name, b, exclusive)
}
func withLock(fd int, fn func() error) error {
	f, err := brand.LockStateFile(windows.Handle(fd), ".transcript.lock", true)
	if err != nil {
		return err
	}
	defer f.Close()
	return fn()
}
func unlinkAt(fd int, name string) error {
	f, err := brand.StateFile(windows.Handle(fd), name, windows.DELETE, windows.FILE_OPEN)
	if err != nil {
		return err
	}
	defer f.Close()
	return brand.DeleteState(windows.Handle(f.Fd()))
}
func listNamesAt(fd int) ([]string, error) { return brand.StateNames(windows.Handle(fd)) }
func fileBytesAt(fd int, name string) (int64, error) {
	f, err := brand.StateFile(windows.Handle(fd), name, windows.GENERIC_READ, windows.FILE_OPEN)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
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
