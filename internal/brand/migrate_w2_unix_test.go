//go:build unix

package brand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV019_MigrateExistingDestinationSwapPreservesSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	dst := filepath.Join(dir, "destination")
	for _, path := range []string{src, dst} {
		if err := os.WriteFile(path, []byte("same state"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	called := false
	err := migrateWithHook(dir, "source", "destination", func(phase string) {
		if phase != "destination_exists" {
			t.Fatalf("unexpected phase %s", phase)
		}
		called = true
		if err := os.Rename(dst, dst+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(src, dst); err != nil {
			t.Fatal(err)
		}
	})
	if !called || err == nil || !strings.Contains(err.Error(), "destination exists") {
		t.Fatalf("destination swap not rejected: called=%t err=%v", called, err)
	}
	if got, err := os.ReadFile(src); err != nil || string(got) != "same state" {
		t.Fatalf("source deleted after destination swap: %q %v", got, err)
	}
	if info, err := os.Lstat(dst); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("test did not install destination symlink: %+v %v", info, err)
	}
	if got, err := os.ReadFile(dst + ".old"); err != nil || string(got) != "same state" {
		t.Fatalf("original destination changed: %q %v", got, err)
	}
}

func TestV019_MigrateExistingIdenticalFilesFailClosed(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"source", "destination"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("same state"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(dir, "source", "destination"); err == nil || !strings.Contains(err.Error(), "source retained") {
		t.Fatalf("ambiguous resume accepted: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "source")); err != nil || string(got) != "same state" {
		t.Fatalf("source changed on conflict: %q %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "destination")); err != nil || string(got) != "same state" {
		t.Fatalf("target changed on conflict: %q %v", got, err)
	}
}

func TestV019_MigrateAtomicNoReplaceRejectsConcurrentDestination(t *testing.T) {
	for _, targetKind := range []string{"regular", "symlink"} {
		t.Run(targetKind, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "source")
			dst := filepath.Join(dir, "destination")
			if err := os.WriteFile(src, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			called := false
			err := migrateWithHook(dir, "source", "destination", func(phase string) {
				if phase != "before_publish" {
					t.Fatalf("unexpected phase %s", phase)
				}
				called = true
				if targetKind == "regular" {
					if err := os.WriteFile(dst, []byte("challenger"), 0600); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Symlink(src, dst); err != nil {
					t.Fatal(err)
				}
			})
			if !called || err == nil {
				t.Fatalf("concurrent destination accepted: called=%t err=%v", called, err)
			}
			if got, err := os.ReadFile(src); err != nil || string(got) != "original" {
				t.Fatalf("source changed: %q %v", got, err)
			}
			if targetKind == "regular" {
				if got, err := os.ReadFile(dst); err != nil || string(got) != "challenger" {
					t.Fatalf("concurrent target overwritten: %q %v", got, err)
				}
			} else if info, err := os.Lstat(dst); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("concurrent symlink overwritten: %+v %v", info, err)
			}
		})
	}
}

func TestW2_MigrateDirectoryNoFollowIdentity(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "marker"), []byte("preserved"), 0600); err != nil {
		t.Fatal(err)
	}
	called := false
	err := migrateWithHook(dir, "source", "destination", func(phase string) {
		if phase != "before_publish" {
			t.Fatalf("unexpected phase %s", phase)
		}
		called = true
		if err := os.Rename(src, src+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(src+".old", src); err != nil {
			t.Fatal(err)
		}
	})
	if !called || err == nil || !strings.Contains(err.Error(), "directory path changed") {
		t.Fatalf("directory alias swap accepted: called=%t err=%v", called, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "destination")); !os.IsNotExist(err) {
		t.Fatalf("rejected directory was published: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(src+".old", "marker")); err != nil || string(got) != "preserved" {
		t.Fatalf("source directory lost: %q %v", got, err)
	}
}

func TestW2_MigrateDirectoryAtomicMove(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "marker"), []byte("preserved"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(dir, "source", "destination"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(src); !os.IsNotExist(err) {
		t.Fatalf("source directory remains: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "destination", "marker")); err != nil || string(got) != "preserved" {
		t.Fatalf("moved directory changed: %q %v", got, err)
	}
}
