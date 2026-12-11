//go:build darwin || linux || freebsd || openbsd || netbsd

package adapter

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// openRelayFileNoFollow traverses every path component through bound dir fds.
func openRelayFileNoFollow(rootDir, classDir, relPath string) ([]byte, error) {
	if !filepath.IsAbs(rootDir) || (classDir != "p0" && classDir != "p1") || relPath == "" || filepath.IsAbs(relPath) {
		return nil, ErrRelayUnboundPayloadDenied
	}
	rootParts := strings.Split(strings.TrimPrefix(rootDir, "/"), "/")
	parts := append(append(rootParts, classDir), strings.Split(relPath, "/")...)
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.Contains(p, "\\") {
			return nil, ErrRelayUnboundPayloadDenied
		}
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
	}()
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		} else {
			flags |= unix.O_NONBLOCK
		}
		next, openErr := unix.Openat(fd, part, flags, 0)
		if openErr != nil {
			return nil, errors.Join(ErrRelayUnboundPayloadDenied, openErr)
		}
		_ = unix.Close(fd)
		fd = next
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size < 0 || st.Size > 1<<20 {
		return nil, ErrRelayUnboundPayloadDenied
	}
	f := os.NewFile(uintptr(fd), "relay-bound")
	if f == nil {
		return nil, ErrRelayUnboundPayloadDenied
	}
	// File owns the fd from here; keep the deferred close harmless by clearing fd.
	fd = -1
	defer f.Close()
	if afterRelayPreStatHook != nil {
		afterRelayPreStatHook(relPath)
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	var after unix.Stat_t
	if err != nil || unix.Fstat(int(f.Fd()), &after) != nil || len(b) > 1<<20 || after.Dev != st.Dev || after.Ino != st.Ino || after.Size != st.Size || int64(len(b)) != st.Size {
		return nil, ErrRelayUnboundPayloadDenied
	}
	return b, nil
}

var afterRelayPreStatHook func(string)
