//go:build !unix

package main

import "os"

// Until equivalent no-reparse-point traversal, owner and lock checks are
// available, do not authorize managed checkout mutations on this platform.
func wtOpen(string, bool) (*os.File, error) { return nil, errWTChanged }
func wtOwned(*os.File, uint32) bool         { return false }
func wtLockCommon(*os.File) bool            { return false }
func wtMkdir(*os.File, string) bool         { return false }

func wtLeafAbsent(parent *os.File, name string) bool { return false }
