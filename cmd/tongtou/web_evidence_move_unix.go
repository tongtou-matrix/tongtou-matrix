//go:build unix && !linux && !darwin

package main

import "golang.org/x/sys/unix"

func moveEvidenceDir(src int, name string, dst int, id string) error {
	return unix.Renameat(src, name, dst, id)
}
