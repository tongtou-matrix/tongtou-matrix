package brand

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func realTempDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if eval, err := filepath.EvalSymlinks(d); err == nil {
		return eval
	}
	return d
}

func TestStateLeafProtectedAndDurable(t *testing.T) {
	tmp := realTempDir(t)
	leaf := filepath.Join(tmp, "leaf-root")
	if err := EnsureProtectedLeaf(leaf); err != nil {
		t.Fatalf("EnsureProtectedLeaf: %v", err)
	}
	info, err := os.Stat(leaf)
	if err != nil || !info.IsDir() {
		t.Fatalf("expected protected leaf dir, err=%v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("leaf perm = %04o, want 0700", info.Mode().Perm())
	}

	src := filepath.Join(leaf, "a.tmp")
	dst := filepath.Join(leaf, "a.final")
	f, err := os.OpenFile(src, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("hello"); err != nil {
		t.Fatal(err)
	}
	if err := SyncFile(f); err != nil {
		t.Fatalf("SyncFile: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := AtomicRenameDurable(src, dst); err != nil {
		t.Fatalf("AtomicRenameDurable: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "hello" {
		t.Fatalf("read renamed file: got %q, err=%v", string(got), err)
	}
}

func TestStateLeafExclusiveLockContention(t *testing.T) {
	tmp := realTempDir(t)
	leaf := filepath.Join(tmp, "leaf")
	if err := EnsureProtectedLeaf(leaf); err != nil {
		t.Fatalf("EnsureProtectedLeaf: %v", err)
	}
	lockPath := filepath.Join(leaf, "migrate.lock")
	first, err := LockExclusiveFile(lockPath)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	defer first.Close()
	second, err := LockExclusiveFile(lockPath)
	if err == nil {
		_ = second.Close()
		t.Fatal("expected second exclusive lock acquisition to fail")
	}
}

func TestDurabilityHooksFaultInjection(t *testing.T) {
	tmp := realTempDir(t)
	p := filepath.Join(tmp, "x.txt")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	injected := errors.New("injected fsync failure")
	restore := SetDurabilityHooks(DurabilityHooks{
		BeforeFileSync: func(string) error { return injected },
	})
	defer restore()
	if err := SyncFile(f); !errors.Is(err, injected) {
		t.Fatalf("expected injected fsync error, got %v", err)
	}
}
