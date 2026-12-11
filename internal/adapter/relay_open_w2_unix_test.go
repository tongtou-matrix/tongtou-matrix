//go:build darwin || linux || freebsd || openbsd || netbsd

package adapter

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestUnixBoundRead_RejectsFIFONonBlockAndSizeGrowth(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	class := filepath.Join(root, "p0")
	if err := os.Mkdir(class, 0700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(class, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := openRelayFileNoFollow(root, "p0", "pipe"); err == nil || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("FIFO blocked or accepted: %v, elapsed=%v", err, time.Since(start))
	}
	path := filepath.Join(class, "grow")
	if err := os.WriteFile(path, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	afterRelayPreStatHook = func(name string) {
		if name == "grow" {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err == nil {
				_, _ = f.Write([]byte("two"))
				_ = f.Close()
			}
		}
	}
	defer func() { afterRelayPreStatHook = nil }()
	if _, err := openRelayFileNoFollow(root, "p0", "grow"); err == nil {
		t.Fatal("file growth between Fstat and read accepted")
	}
}
