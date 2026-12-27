//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

var errState = errors.New("state requires a private 0700 directory outside Git with safe ancestors")

func stateDirFailure(error) error { return errState }

func probeExplicitDirSafetyForStartup(abs string) error {
	if _, err := os.Lstat(abs); errors.Is(err, os.ErrNotExist) {
		return brand.VerifyDirAncestorsNoFollow(filepath.Dir(abs))
	} else if err != nil {
		return err
	}
	return checkPrivateDirectory(abs, false)
}
