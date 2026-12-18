//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package main

import "os"

func privateDirectory(string) error   { return errState }
func stateKey(string) ([]byte, error) { return nil, errCipher }
func isSafeFilePerm(info os.FileInfo, mask os.FileMode) bool {
	return info.Mode().Perm()&mask == 0
}
