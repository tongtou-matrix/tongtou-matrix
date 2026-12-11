//go:build unix

package seal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// readFileStepwiseNoFollow opens root (rejecting symlinked root itself) and traverses each path
// segment with openat + O_NOFOLLOW, reading with size cap and pre/post fstat verification.
func readFileStepwiseNoFollow(root, relPath string) ([]byte, error) {
	if filepath.IsAbs(relPath) {
		return nil, fmt.Errorf("relative path required, got %q", relPath)
	}
	cleanRel := filepath.Clean(relPath)
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("path escapes trusted root: %q", relPath)
	}

	rootClean := filepath.Clean(root)
	if fi, err := os.Lstat(rootClean); err != nil {
		return nil, fmt.Errorf("lstat root %s: %w", rootClean, err)
	} else if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, fmt.Errorf("trusted root must be a real directory (symlink forbidden): %s", rootClean)
	}

	dirFD, err := unix.Open(rootClean, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open trusted root O_NOFOLLOW: %w", err)
	}
	defer func() {
		if dirFD >= 0 {
			_ = unix.Close(dirFD)
		}
	}()

	parts := strings.Split(cleanRel, string(filepath.Separator))
	for i := 0; i < len(parts)-1; i++ {
		nextFD, err := unix.Openat(dirFD, parts[i], unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, fmt.Errorf("symlink or invalid directory component %q: %w", parts[i], err)
		}
		_ = unix.Close(dirFD)
		dirFD = nextFD
	}

	leaf := parts[len(parts)-1]
	fileFD, err := unix.Openat(dirFD, leaf, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("openat leaf O_NOFOLLOW %q: %w", leaf, err)
	}
	f := os.NewFile(uintptr(fileFD), filepath.Join(rootClean, cleanRel))
	defer f.Close()

	var stBefore unix.Stat_t
	if err := unix.Fstat(fileFD, &stBefore); err != nil {
		return nil, err
	}
	if stBefore.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, fmt.Errorf("non-regular file rejected: %s", cleanRel)
	}
	if stBefore.Size <= 0 || stBefore.Size > MaxArtifactBytes {
		return nil, fmt.Errorf("invalid artifact size %d (cap %d)", stBefore.Size, MaxArtifactBytes)
	}

	limited := io.LimitReader(f, MaxArtifactBytes+1)
	buf, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(buf) == 0 || len(buf) > MaxArtifactBytes {
		return nil, fmt.Errorf("artifact size %d exceeds cap %d", len(buf), MaxArtifactBytes)
	}

	var stAfter unix.Stat_t
	if err := unix.Fstat(fileFD, &stAfter); err != nil {
		return nil, err
	}
	if stBefore.Dev != stAfter.Dev || stBefore.Ino != stAfter.Ino || stBefore.Size != stAfter.Size || int64(len(buf)) != stAfter.Size {
		return nil, errors.New("file metadata changed during read")
	}
	return buf, nil
}
