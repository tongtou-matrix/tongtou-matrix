//go:build windows

package seal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// ErrWindowsUnsupportedV01 is retained for compatibility; Windows stepwise
// no-reparse verification is implemented via os.Root.
var ErrWindowsUnsupportedV01 = errors.New("seal stepwise no-reparse verification is not enabled on Windows in v0.1")

// readFileStepwiseNoFollow opens root (rejecting reparse points on root itself)
// and opens relPath via os.Root (which enforces no-reparse-point traversal),
// reading with size cap and pre/post handle-identity verification.
func readFileStepwiseNoFollow(root, relPath string) ([]byte, error) {
	if filepath.IsAbs(relPath) {
		return nil, fmt.Errorf("relative path required, got %q", relPath)
	}
	cleanRel := filepath.Clean(relPath)
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("path escapes trusted root: %q", relPath)
	}

	rootClean := filepath.Clean(root)
	p, err := windows.UTF16PtrFromString(rootClean)
	if err != nil {
		return nil, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return nil, fmt.Errorf("stat root %s: %w", rootClean, err)
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, fmt.Errorf("trusted root must be a real directory (reparse point forbidden): %s", rootClean)
	}

	dir, err := os.OpenRoot(rootClean)
	if err != nil {
		return nil, fmt.Errorf("open trusted root: %w", err)
	}
	defer dir.Close()

	f, err := dir.Open(cleanRel)
	if err != nil {
		return nil, fmt.Errorf("open leaf %q: %w", cleanRel, err)
	}
	defer f.Close()

	h := windows.Handle(f.Fd())
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_DISK {
		return nil, fmt.Errorf("non-regular file rejected: %s", cleanRel)
	}
	var before windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &before); err != nil {
		return nil, err
	}
	if before.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		before.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, fmt.Errorf("non-regular file rejected: %s", cleanRel)
	}
	sizeBefore := int64(before.FileSizeHigh)<<32 | int64(before.FileSizeLow)
	if sizeBefore <= 0 || sizeBefore > MaxArtifactBytes {
		return nil, fmt.Errorf("invalid artifact size %d (cap %d)", sizeBefore, MaxArtifactBytes)
	}

	buf, err := io.ReadAll(io.LimitReader(f, MaxArtifactBytes+1))
	if err != nil {
		return nil, err
	}
	if len(buf) == 0 || len(buf) > MaxArtifactBytes {
		return nil, fmt.Errorf("artifact size %d exceeds cap %d", len(buf), MaxArtifactBytes)
	}

	var after windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &after); err != nil {
		return nil, err
	}
	sizeAfter := int64(after.FileSizeHigh)<<32 | int64(after.FileSizeLow)
	if before.VolumeSerialNumber != after.VolumeSerialNumber ||
		before.FileIndexHigh != after.FileIndexHigh ||
		before.FileIndexLow != after.FileIndexLow ||
		sizeBefore != sizeAfter || int64(len(buf)) != sizeAfter {
		return nil, errors.New("file metadata changed during read")
	}
	return buf, nil
}
