//go:build windows

package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func syncDir(*os.File) error { return nil }

// Walk every component from the volume root, rejecting reparse points, and open
// the final entry via os.Root so no intermediate symlink/junction can be
// followed.
func openEvidenceInput(path, forbidden string, directory bool) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errEvidenceInput
	}
	var blocked os.FileInfo
	if forbidden != "" {
		var err error
		blocked, err = os.Stat(forbidden)
		if err != nil {
			return nil, err
		}
	}
	vol := filepath.VolumeName(path)
	if vol == "" {
		return nil, errEvidenceInput
	}
	current := vol + string(filepath.Separator)
	rest := strings.TrimPrefix(path, current)
	parts := strings.Split(rest, string(filepath.Separator))
	nonEmpty := parts[:0]
	for _, p := range parts {
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	if len(nonEmpty) == 0 {
		if !directory {
			return nil, errEvidenceInput
		}
		f, err := os.Open(current)
		if err != nil {
			return nil, err
		}
		if info, err := f.Stat(); err != nil || blocked != nil && os.SameFile(info, blocked) {
			_ = f.Close()
			return nil, errEvidenceInput
		}
		return f, nil
	}
	for i := 0; i < len(nonEmpty)-1; i++ {
		current = filepath.Join(current, nonEmpty[i])
		attrs, err := winPathAttrs(current)
		if err != nil {
			return nil, err
		}
		if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return nil, errEvidenceInput
		}
		if blocked != nil {
			if info, err := os.Lstat(current); err != nil || os.SameFile(info, blocked) {
				return nil, errEvidenceInput
			}
		}
	}
	parent, err := os.OpenRoot(current)
	if err != nil {
		return nil, err
	}
	defer parent.Close()

	leaf := nonEmpty[len(nonEmpty)-1]
	if !directory {
		info, err := parent.Lstat(leaf)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			return nil, errEvidenceInput
		}
	}
	f, err := parent.Open(leaf)
	if err != nil {
		return nil, err
	}
	if !directory {
		h := windows.Handle(f.Fd())
		ft, err := windows.GetFileType(h)
		if err != nil || ft != windows.FILE_TYPE_DISK {
			_ = f.Close()
			return nil, errEvidenceInput
		}
		var st windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &st); err != nil ||
			st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
			st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			st.NumberOfLinks != 1 {
			_ = f.Close()
			return nil, errEvidenceInput
		}
	} else {
		var st windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &st); err != nil ||
			st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 ||
			st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			_ = f.Close()
			return nil, errEvidenceInput
		}
	}
	info, err := f.Stat()
	if err != nil || blocked != nil && os.SameFile(info, blocked) {
		_ = f.Close()
		return nil, errEvidenceInput
	}
	return f, nil
}

func readEvidenceInput(path, forbidden string, maxBytes int) ([]byte, error) {
	f, err := openEvidenceInput(path, forbidden, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	var before, after windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &before) != nil {
		return nil, errEvidenceInput
	}
	sizeBefore := int64(before.FileSizeHigh)<<32 | int64(before.FileSizeLow)
	if before.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		before.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		before.NumberOfLinks != 1 || sizeBefore < 0 || sizeBefore > int64(maxBytes) {
		return nil, errEvidenceInput
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil || windows.GetFileInformationByHandle(h, &after) != nil {
		return nil, errEvidenceInput
	}
	sizeAfter := int64(after.FileSizeHigh)<<32 | int64(after.FileSizeLow)
	if sizeAfter != sizeBefore || int64(len(data)) != sizeBefore ||
		after.NumberOfLinks != 1 || after.LastWriteTime != before.LastWriteTime {
		return nil, errEvidenceInput
	}
	return data, nil
}
