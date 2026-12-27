//go:build !windows

package main

import "os"

func createCLIEntry(parent *os.Root, name string, directory bool) (*os.File, error) {
	if !directory {
		return parent.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	}
	if err := parent.Mkdir(name, 0700); err != nil {
		return nil, err
	}
	f, err := parent.Open(name)
	if err != nil {
		_ = parent.Remove(name)
	}
	return f, err
}

func ownerOnlyCLIEntry(f *os.File, directory bool) bool {
	if directory {
		return wtOwned(f, 0700)
	}
	return wtOwned(f, 0600)
}
