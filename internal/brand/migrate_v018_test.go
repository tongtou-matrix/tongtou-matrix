package brand

import (
	"os"
	"path/filepath"
	"testing"
)

func TestV018_AUDC07_MigrateWALAndSymlinkSafety(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "state.db")
	if err := os.WriteFile(src, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(dir, "state.db", "state.db"); err == nil {
		t.Fatal("same-path migration accepted")
	}
	wal := src + "-wal"
	if err := os.WriteFile(wal, []byte("uncheckpointed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(dir, "state.db", "moved.db"); err == nil {
		t.Fatal("active WAL migration accepted")
	}
	if got, err := os.ReadFile(src); err != nil || string(got) != "original" {
		t.Fatalf("source changed on rejected WAL migration: %q %v", got, err)
	}
	if err := os.Remove(wal); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "outside"), filepath.Join(dir, "moved.db")); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(dir, "state.db", "moved.db"); err == nil {
		t.Fatal("symlink destination accepted")
	}
	if got, err := os.ReadFile(src); err != nil || string(got) != "original" {
		t.Fatalf("source changed on rejected symlink migration: %q %v", got, err)
	}
}

func TestV019_MigrateRejectsDestinationSymlinkToSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	if err := os.WriteFile(src, []byte("state"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(src, filepath.Join(dir, "destination")); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(dir, "source", "destination"); err == nil {
		t.Fatal("destination symlink deleted source")
	}
	if got, err := os.ReadFile(src); err != nil || string(got) != "state" {
		t.Fatalf("source lost after rejected symlink: %q %v", got, err)
	}
}
