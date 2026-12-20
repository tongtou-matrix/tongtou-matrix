//go:build !unix

package main

import (
	"os"
	"path/filepath"
)

// Keep path resolution inside the workspace. The caller compares the opened
// file's identity with the regular file checked before opening.
func openCharterFile(workspace string) (*os.File, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Open(filepath.Join(charterDirName, charterFileName))
}
