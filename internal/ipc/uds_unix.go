//go:build !windows

package ipc

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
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
// never chmods caller-supplied existing directories, refuses active/in-use sockets,
// and binds a 0600 short-path Unix domain socket strictly <= 100 UTF-8 bytes (zero TCP fallback).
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

	// F6G-03: Check <= 100 UTF-8 bytes BEFORE any mkdir/chmod/stat mutation!
	if err := ValidateUnixSunPath(sockPath); err != nil {
		return nil, err
	}

	if ownedDir {
		if err := os.Mkdir(sockDir, 0o700); err != nil {
			return nil, err
		}
		if err := os.Chmod(sockDir, 0o700); err != nil {
			_ = os.RemoveAll(sockDir)
			return nil, err
		}
	} else {
		// Only create missing caller dir; NEVER mutate permissions of a pre-existing directory!
		if st, serr := os.Stat(sockDir); os.IsNotExist(serr) {
			if err := os.MkdirAll(sockDir, 0o700); err != nil {
				return nil, err
			}
			ownedDir = true
		} else if serr != nil || !st.IsDir() {
			return nil, fmt.Errorf("ipc: invalid socket parent directory %q: %v", sockDir, serr)
		}
	}

	// F6G-03: Refuse active/in-use socket or non-socket file without touching or unlinking it!
	if lst, err := os.Lstat(sockPath); err == nil {
		if lst.Mode()&os.ModeSocket == 0 {
			if ownedDir {
				_ = os.RemoveAll(sockDir)
			}
			return nil, fmt.Errorf("ipc: refuse to overwrite non-socket file %q", sockPath)
		}
		if probe, derr := net.DialTimeout("unix", sockPath, 150*time.Millisecond); derr == nil {
			_ = probe.Close()
			if ownedDir {
				_ = os.RemoveAll(sockDir)
			}
			return nil, fmt.Errorf("%w: %q", ErrSocketInUse, sockPath)
		}
		// Only remove a proven stale, non-listening socket file.
		if rerr := os.Remove(sockPath); rerr != nil {
			if ownedDir {
				_ = os.RemoveAll(sockDir)
			}
			return nil, rerr
		}
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		if ownedDir {
			_ = os.RemoveAll(sockDir)
		}
		return nil, err
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		if ownedDir {
			_ = os.RemoveAll(sockDir)
		}
		return nil, err
	}
	boundInfo, _ := os.Lstat(sockPath)
	return &DesktopTransportListener{
		Transport: "uds",
		Endpoint:  sockPath,
		Listener:  ln,
		Cleanup: func() {
			_ = ln.Close()
			// Unlink ONLY if the current inode still matches this instance's socket!
			if boundInfo != nil {
				if curInfo, serr := os.Lstat(sockPath); serr == nil && os.SameFile(boundInfo, curInfo) {
					_ = os.Remove(sockPath)
				}
			}
			if ownedDir {
				_ = os.RemoveAll(sockDir)
			}
		},
	}, nil
}
