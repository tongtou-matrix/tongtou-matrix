//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package main

func privateDirectory(string) error                         { return errState }
func checkPrivateDirectory(string, bool) error              { return errState }
func writePrivateFile(string, string, []byte) error         { return errState }
func readPrivateFile(string, string, int64) ([]byte, error) { return nil, errState }
func stateKey(string) ([]byte, error)                       { return nil, errCipher }
