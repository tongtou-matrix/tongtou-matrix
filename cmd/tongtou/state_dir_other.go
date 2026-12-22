//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package main

func privateDirectory(string) error   { return errState }
func stateKey(string) ([]byte, error) { return nil, errCipher }
