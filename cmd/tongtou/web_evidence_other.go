//go:build !unix && !windows

package main

import "os"

// No descriptor-relative path confinement on this build.
func openEvidenceInput(string, string, bool) (*os.File, error) { return nil, errEvidenceInput }
func readEvidenceInput(string, string, int) ([]byte, error)    { return nil, errEvidenceInput }
func syncDir(*os.File) error                                   { return nil }
