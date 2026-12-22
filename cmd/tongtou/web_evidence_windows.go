//go:build windows

package main

import (
	"io"
	"os"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

func openEvidenceInput(path, forbidden string, directory bool) (*os.File, error) {
	f, err := brand.OpenLocalInput(path, forbidden, directory)
	if err != nil {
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
	if windows.GetFileInformationByHandle(h, &before) != nil || before.NumberOfLinks != 1 ||
		before.FileSizeHigh != 0 || int64(before.FileSizeLow) > int64(maxBytes) {
		return nil, errEvidenceInput
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil || windows.GetFileInformationByHandle(h, &after) != nil || after.NumberOfLinks != 1 ||
		after.FileSizeHigh != 0 || after.FileSizeLow != before.FileSizeLow || int64(len(b)) != int64(before.FileSizeLow) ||
		after.LastWriteTime != before.LastWriteTime {
		return nil, errEvidenceInput
	}
	return b, nil
}
