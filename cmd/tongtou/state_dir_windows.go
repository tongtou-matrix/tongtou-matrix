//go:build windows

package main

import (
	"crypto/rand"
	"errors"
	"os"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

var errState = errors.New("state requires a private Windows directory accessible only to your account, " +
	"SYSTEM, and Administrators. Rerun with a fresh --state-dir")

type windowsStateDiagnostic string

func (d windowsStateDiagnostic) Error() string { return string(d) }
func (windowsStateDiagnostic) Unwrap() error   { return errState }

// Extract only the fixed diagnostic, even when a caller wrapped it with a path.
func stateDirFailure(err error) error {
	var diagnostic windowsStateDiagnostic
	if errors.As(err, &diagnostic) {
		return diagnostic
	}
	return errState
}

func windowsStateError(err error) error {
	switch {
	case errors.Is(err, brand.ErrStateUnsafeAncestor):
		return windowsStateDiagnostic("Unsafe Windows state ancestor directory. " +
			"Another account or sandbox group (for example CodexSandboxUsers) may have write or delete-child " +
			"permissions. Choose a state directory outside that tree, for example --state-dir C:\\TongtouState")
	case errors.Is(err, brand.ErrStateGit):
		return windowsStateDiagnostic("state directory cannot be inside a Git worktree. " +
			"Rerun with --state-dir outside Git")
	default:
		return errState
	}
}

// Walk existing components by handle without creating anything. A missing
// suffix is normal on first use. OpenStateDir(create=true) rechecks the
// entire chain and creates each missing directory with a private DACL.
func probeExplicitDirSafetyForStartup(abs string) error {
	h, err := brand.OpenStateDir(abs, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return windowsStateError(err)
	}
	return windows.CloseHandle(h)
}

func privateDirectory(root string) error {
	return checkPrivateDirectory(root, true)
}

func checkPrivateDirectory(root string, create bool) error {
	f, err := openPrivateDirectory(root, create)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return errState
	}
	return nil
}

func writePrivateFile(dir, name string, data []byte) error {
	h, err := brand.OpenStateDir(dir, true)
	if err != nil {
		return errState
	}
	defer windows.CloseHandle(h)
	return brand.WriteStateFile(h, name, data, false)
}

func readPrivateFile(dir, name string, limit int64) ([]byte, error) {
	h, err := brand.OpenStateDir(dir, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, errState
	}
	defer windows.CloseHandle(h)
	return brand.ReadStateFile(h, name, limit)
}

func stateKey(root string) ([]byte, error) {
	dir, err := brand.OpenStateDir(root, false)
	if err != nil {
		return nil, errCipher
	}
	defer windows.CloseHandle(dir)
	lock, err := brand.LockStateFile(dir, ".key.lock", true)
	if err != nil {
		return nil, errCipher
	}
	defer lock.Close()
	const name = "transcript.key"
	key, err := brand.ReadStateFile(dir, name, 32)
	if err == nil && len(key) == 32 {
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, errCipher
	}
	history, err := brand.StateChild(dir, "transcript", false, false)
	if err != nil {
		return nil, errCipher
	}
	defer windows.CloseHandle(history)
	sessions, err := brand.StateChild(history, "sessions", false, false)
	if err == nil {
		windows.CloseHandle(sessions)
		return nil, errCipher
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, errCipher
	}
	key = make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return nil, errCipher
	}
	if err = brand.WriteStateFile(dir, name, key, true); err != nil {
		clear(key)
		return nil, errCipher
	}
	return key, nil
}

func openPrivateDirectory(root string, create bool) (*os.File, error) {
	h, err := brand.OpenStateDir(root, create)
	if err != nil {
		return nil, windowsStateError(err)
	}
	return os.NewFile(uintptr(h), root), nil
}
