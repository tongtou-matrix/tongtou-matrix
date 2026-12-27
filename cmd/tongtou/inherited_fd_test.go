package main

import (
	"os"
	"testing"
)

// The CLI consumes and closes inherited descriptors. Giving it r.Fd() directly
// leaves r's finalizer free to close an unrelated file after descriptor reuse.
func inheritedLineFD(t *testing.T, line string) int {
	t.Helper()
	r := testLinePipe(t, line)
	return duplicateTestFD(t, r.Fd())
}

func testLinePipe(t *testing.T, line string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("closing test-owned pipe: %v", err)
		}
	})
	_, writeErr := w.WriteString(line + "\n")
	closeErr := w.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	return r
}
