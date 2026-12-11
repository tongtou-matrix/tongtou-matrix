//go:build unix

package seal

import (
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestVerifyFileTwiceRejectsFIFOWithoutBlocking(t *testing.T) {
	root := t.TempDir()
	pipe := filepath.Join(root, "artifact.md")
	if err := unix.Mkfifo(pipe, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := VerifyFileTwice(pipe, root)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO must be rejected")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FIFO open blocked for more than 2 seconds")
	}
}
