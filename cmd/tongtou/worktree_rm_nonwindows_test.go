//go:build !windows

package main

import "testing"

func TestWorktreeRestartManagerStub(t *testing.T) {
	_, err := DiagnoseFileLocks([]string{"x"})
	if err != ErrRestartManagerUnsupported {
		t.Fatal(err)
	}
}
