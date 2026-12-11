//go:build !windows

package evidence

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestUnixBoundRead_RejectsFIFONonBlockAndSizeGrowth(t *testing.T) {
	root := trustedTempDir(t)
	pack := packFixture(t, root, "bound-read", nil)
	dir, err := openPackDirectory(pack)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.close()
	fifo := filepath.Join(pack, "pipe")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := dir.read("pipe"); err == nil || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("FIFO blocked or accepted: %v, elapsed=%v", err, time.Since(start))
	}
	path := filepath.Join(pack, "summary.md")
	afterPackPreStatHook = func(name string) {
		if name == "summary.md" {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err == nil {
				_, _ = f.Write([]byte("growth"))
				_ = f.Close()
			}
		}
	}
	defer func() { afterPackPreStatHook = nil }()
	if _, err := dir.read("summary.md"); err == nil {
		t.Fatal("file growth between Fstat and read accepted")
	}
}
