//go:build linux

package main

import "golang.org/x/sys/unix"

func moveEvidenceDir(src int, name string, dst int, id string) error {
	return unix.Renameat2(src, name, dst, id, unix.RENAME_NOREPLACE)
}
