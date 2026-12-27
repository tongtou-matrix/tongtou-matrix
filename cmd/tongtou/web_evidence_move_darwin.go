//go:build darwin

package main

import "golang.org/x/sys/unix"

func moveEvidenceDir(src int, name string, dst int, id string) error {
	return unix.RenameatxNp(src, name, dst, id, unix.RENAME_EXCL)
}
