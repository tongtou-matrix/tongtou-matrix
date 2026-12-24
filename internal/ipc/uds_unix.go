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
// never chmods pre-existing caller directories, only unlinks proven ECONNREFUSED stale sockets,
// disables UnixListener auto-unlink, and only removes owned sockets/empty dirs on Cleanup.
func ListenDesktopTransport(socketPathOrDir string) (*DesktopTransportListener, error) {
	var sockDir, sockPath string
	ownedDir := false
	trimmed := strings.TrimSpace(socketPathOrDir)
	switch {
	case trimmed == "":
		var rnd [6]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, err
		}
		sockDir = filepath.Join("/tmp", "tt-"+hex.EncodeToString(rnd[:]))
		sockPath = filepath.Join(sockDir, "c.sock")
		ownedDir = true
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

	cleanupOwnedDir := func() {
		if ownedDir {
			// Non-recursive: removes ownedDir ONLY if empty (never deletes foreign files added later!).
			_ = os.Remove(sockDir)
		}
	}

	if ownedDir {
		if err := os.Mkdir(sockDir, 0o700); err != nil {
			return nil, err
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
			ownedDir = true
		} else if serr != nil || !st.IsDir() {
			return nil, fmt.Errorf("ipc: invalid socket parent directory %q: %v", sockDir, serr)
		}
	}

	// F6G-03: Only unlink an existing socket when Dial proves ECONNREFUSED (dead/stale).
	// Active listeners, timeouts, permission errors, or uncertain probe errors fail closed without touching it!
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
		if rerr := os.Remove(sockPath); rerr != nil {
			cleanupOwnedDir()
			return nil, rerr
		}
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		cleanupOwnedDir()
		return nil, err
	}
	// Disable Go UnixListener auto-unlink on Close so Cleanup strictly honors os.SameFile inode check!
	if uln, ok := ln.(*net.UnixListener); ok {
		uln.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		cleanupOwnedDir()
		return nil, err
	}
	boundInfo, _ := os.Lstat(sockPath)
	return &DesktopTransportListener{
		Transport: "uds",
		Endpoint:  sockPath,
		Listener:  ln,
		Cleanup: func() {
			_ = ln.Close()
			if boundInfo != nil {
				if curInfo, serr := os.Lstat(sockPath); serr == nil && os.SameFile(boundInfo, curInfo) {
					_ = os.Remove(sockPath)
				}
			}
			cleanupOwnedDir()
		},
	}, nil
}
