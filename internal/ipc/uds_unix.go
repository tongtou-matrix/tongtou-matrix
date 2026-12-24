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

// ListenDesktopTransport creates a private 0700 directory (if needed) and binds a 0600
// short-path Unix domain socket strictly <= 100 UTF-8 bytes (zero TCP fallback).
// If socketPathOrDir ends with ".sock", it is used directly as the exact socket path;
// otherwise a short random socket name is created inside that directory (or /tmp).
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
		if err := os.Mkdir(sockDir, 0o700); err != nil {
			return nil, err
		}
		ownedDir = true
		sockPath = filepath.Join(sockDir, "c.sock")
	case strings.HasSuffix(trimmed, ".sock"):
		sockPath = trimmed
		sockDir = filepath.Dir(sockPath)
		if err := os.MkdirAll(sockDir, 0o700); err != nil {
			return nil, err
		}
	default:
		sockDir = trimmed
		if err := os.MkdirAll(sockDir, 0o700); err != nil {
			return nil, err
		}
		var rnd [4]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, err
		}
		sockPath = filepath.Join(sockDir, "c-"+hex.EncodeToString(rnd[:])+".sock")
	}

	if err := os.Chmod(sockDir, 0o700); err != nil {
		if ownedDir {
			_ = os.RemoveAll(sockDir)
		}
		return nil, err
	}
	if err := ValidateUnixSunPath(sockPath); err != nil {
		if ownedDir {
			_ = os.RemoveAll(sockDir)
		}
		return nil, err
	}
	if lst, err := os.Lstat(sockPath); err == nil {
		if lst.Mode()&os.ModeSocket == 0 {
			if ownedDir {
				_ = os.RemoveAll(sockDir)
			}
			return nil, fmt.Errorf("ipc: refuse to overwrite non-socket file %q", sockPath)
		}
		_ = os.Remove(sockPath)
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
	return &DesktopTransportListener{
		Transport: "uds",
		Endpoint:  sockPath,
		Listener:  ln,
		Cleanup: func() {
			_ = ln.Close()
			_ = os.Remove(sockPath)
			if ownedDir {
				_ = os.RemoveAll(sockDir)
			}
		},
	}, nil
}
