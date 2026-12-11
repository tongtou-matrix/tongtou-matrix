//go:build !windows

package transcript

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestUnixBoundRead_RejectsFIFONonBlockAndSizeGrowth(t *testing.T) {
	root := t.TempDir()
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := unix.Mkfifo(filepath.Join(root, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := readAt(fd, "pipe"); err == nil || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("FIFO blocked or accepted: %v, elapsed=%v", err, time.Since(start))
	}
	path := filepath.Join(root, "grow")
	if err := os.WriteFile(path, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	afterTranscriptPreStatHook = func(name string) {
		if name == "grow" {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err == nil {
				_, _ = f.Write([]byte("two"))
				_ = f.Close()
			}
		}
	}
	defer func() { afterTranscriptPreStatHook = nil }()
	if _, err := readAt(fd, "grow"); err == nil {
		t.Fatal("file growth between Fstat and read accepted")
	}
}
