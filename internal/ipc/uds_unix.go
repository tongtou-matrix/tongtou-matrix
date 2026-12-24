//go:build !windows

package ipc

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// DesktopTransportListener holds an opened local UDS listener and its cleanup closure.
type DesktopTransportListener struct {
	Transport string
	Endpoint  string
	Listener  net.Listener
	Cleanup   func()
}

// ValidateUnixSunPath enforces the SP-04 / EG-17 hard <= 100 UTF-8 byte rule without truncation.
func ValidateUnixSunPath(sockPath string) error {
	if strings.TrimSpace(sockPath) == "" {
		return fmt.Errorf("%w: empty socket path", ErrSunPathTooLong)
	}
	if len([]byte(sockPath)) > MaxUnixSunPathBytes {
		return fmt.Errorf("%w: got %d bytes (%q)", ErrSunPathTooLong, len([]byte(sockPath)), sockPath)
	}
	return nil
}

// ListenDesktopTransport validates path length BEFORE touching the filesystem (F6G-03),
// never chmods pre-existing caller directories, never claims cleanup ownership of caller-supplied
// directories, only unlinks proven ECONNREFUSED stale sockets, disables UnixListener auto-unlink,
// and verifies os.SameFile identity on every removal path.
func ListenDesktopTransport(socketPathOrDir string) (*DesktopTransportListener, error) {
	return listenDesktopTransportWithHooks(socketPathOrDir, nil, nil)
}

func listenDesktopTransportWithHooks(socketPathOrDir string, beforeStaleRemove, beforeChmod func(sockPath string)) (*DesktopTransportListener, error) {
	var sockDir, sockPath string
	autoOwnedDir := false
	trimmed := strings.TrimSpace(socketPathOrDir)
	switch {
	case trimmed == "":
		var rnd [6]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, err
		}
		sockDir = filepath.Join("/tmp", "tt-"+hex.EncodeToString(rnd[:]))
		sockPath = filepath.Join(sockDir, "c.sock")
		autoOwnedDir = true
	case strings.HasSuffix(trimmed, ".sock"):
		sockPath = trimmed
		sockDir = filepath.Dir(sockPath)
	default:
		sockDir = trimmed
		var rnd [4]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, err
		}
		sockPath = filepath.Join(sockDir, "c-"+hex.EncodeToString(rnd[:])+".sock")
	}

	if err := ValidateUnixSunPath(sockPath); err != nil {
		return nil, err
	}

	// F6G-03: Only record cleanup ownership for the unique directory atomically created
	// by THIS instance via os.Mkdir (never for caller-supplied dirs where MkdirAll can race).
	var ownedDirInfo os.FileInfo
	cleanupOwnedDir := func() {
		removeIfSameDir(sockDir, ownedDirInfo)
	}

	if autoOwnedDir {
		if err := os.Mkdir(sockDir, 0o700); err != nil {
			return nil, err
		}
		if st, serr := os.Lstat(sockDir); serr == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
			ownedDirInfo = st
		}
		if err := os.Chmod(sockDir, 0o700); err != nil {
			cleanupOwnedDir()
			return nil, err
		}
	} else {
		if st, serr := os.Stat(sockDir); os.IsNotExist(serr) {
			if err := os.MkdirAll(sockDir, 0o700); err != nil {
				return nil, err
			}
		} else if serr != nil || !st.IsDir() {
			return nil, fmt.Errorf("ipc: invalid socket parent directory %q: %v", sockDir, serr)
		}
	}

	// F6G-03: Only unlink an existing socket when Dial proves ECONNREFUSED (dead/stale)
	// AND re-Lstat proves the exact same socket inode is still at sockPath.
	if lst, err := os.Lstat(sockPath); err == nil {
		if lst.Mode()&os.ModeSocket == 0 {
			cleanupOwnedDir()
			return nil, fmt.Errorf("ipc: refuse to overwrite non-socket file %q", sockPath)
		}
		probe, derr := net.DialTimeout("unix", sockPath, 150*time.Millisecond)
		if derr == nil {
			_ = probe.Close()
			cleanupOwnedDir()
			return nil, fmt.Errorf("%w: %q", ErrSocketInUse, sockPath)
		}
		if !errors.Is(derr, syscall.ECONNREFUSED) {
			cleanupOwnedDir()
			return nil, fmt.Errorf("%w: probe uncertain (%v)", ErrSocketInUse, derr)
		}
		if beforeStaleRemove != nil {
			beforeStaleRemove(sockPath)
		}
		removed, rerr := removeIfSameSocket(sockPath, lst)
		if rerr != nil {
			cleanupOwnedDir()
			return nil, rerr
		}
		if !removed {
			cleanupOwnedDir()
			return nil, fmt.Errorf("%w: socket identity changed before unlink (%q)", ErrSocketInUse, sockPath)
		}
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		cleanupOwnedDir()
		return nil, err
	}
	// Disable Go UnixListener auto-unlink on Close so every removal path strictly honors os.SameFile!
	if uln, ok := ln.(*net.UnixListener); ok {
		uln.SetUnlinkOnClose(false)
	}
	boundInfo, _ := os.Lstat(sockPath)
	if beforeChmod != nil {
		beforeChmod(sockPath)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_, _ = removeIfSameSocket(sockPath, boundInfo)
		cleanupOwnedDir()
		return nil, err
	}
	return &DesktopTransportListener{
		Transport: "uds",
		Endpoint:  sockPath,
		Listener:  ln,
		Cleanup: func() {
			_ = ln.Close()
			_, _ = removeIfSameSocket(sockPath, boundInfo)
			cleanupOwnedDir()
		},
	}, nil
}

// removeIfSameSocket unlinks path ONLY when current Lstat proves it is still a socket
// matching expected's device+inode identity; otherwise preserves it untouched (F6G-03).
func removeIfSameSocket(path string, expected os.FileInfo) (bool, error) {
	if expected == nil {
		return false, nil
	}
	cur, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	if cur.Mode()&os.ModeSocket == 0 || !os.SameFile(expected, cur) {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	return true, nil
}

// removeIfSameDir removes path (non-recursively) ONLY when current Lstat proves it is still
// a real directory (not symlink/file) matching expected's device+inode identity (F6G-03).
func removeIfSameDir(path string, expected os.FileInfo) bool {
	if expected == nil {
		return false
	}
	cur, err := os.Lstat(path)
	if err != nil || !cur.IsDir() || cur.Mode()&os.ModeSymlink != 0 || !os.SameFile(expected, cur) {
		return false
	}
	return os.Remove(path) == nil
}
