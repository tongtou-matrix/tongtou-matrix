//go:build !unix && !windows

package main

import "os"

// No descriptor-relative path confinement on this build.
func openEvidenceInput(string, string, bool) (*os.File, error) { return nil, errEvidenceInput }
func readEvidenceInput(string, string, int) ([]byte, error)    { return nil, errEvidenceInput }

func commitEvidence(*localState, packResult, string) error {
	return evidenceStep("open_evidence_root", errState)
}

func recoverEvidence(*localState) error { return nil }
