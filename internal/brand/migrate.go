package brand

import (
	"fmt"
	"os"
	"path/filepath"
)

// Migrate fsyncs a regular state file before an atomic no-replace rename.
// Directories use the same no-replace rename; symlinks are never migrated.
func Migrate(stateDir, from, to string) error {
	return migrateWithHook(stateDir, from, to, nil)
}

func migrateWithHook(stateDir, from, to string, hook func(string)) error {
	if from == to {
		return fmt.Errorf("brand source and destination must differ")
	}
	for _, p := range []string{from, to} {
		if p == "" || p == "." || p == ".." || filepath.Base(p) != p {
			return fmt.Errorf("unsafe brand entry")
		}
	}
	src, dst := filepath.Join(stateDir, from), filepath.Join(stateDir, to)
	st, err := os.Lstat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("brand source symlink forbidden")
	}
	dir, err := os.Open(stateDir)
	if err != nil {
		return err
	}
	defer dir.Close()
	if _, err := os.Lstat(dst); err == nil {
		if hook != nil {
			hook("destination_exists")
		}
		return fmt.Errorf("brand destination exists; source retained")
	} else if !os.IsNotExist(err) {
		return err
	}
	if st.IsDir() {
		in, pinned, err := openPinnedDirectory(dir, from)
		if err != nil {
			return err
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil || !os.SameFile(st, info) {
			return fmt.Errorf("brand source directory changed before publish")
		}
		if hook != nil {
			hook("before_publish")
		}
		now, err := pinnedIdentity(in)
		if err != nil || now != pinned {
			return fmt.Errorf("brand source directory changed during publish")
		}
		now, err = pathDirectoryIdentityAt(dir, from)
		if err != nil || now != pinned {
			return fmt.Errorf("brand source directory path changed before publish")
		}
		if err := renameNoReplace(dir, from, to); err != nil {
			return err
		}
		return dir.Sync()
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("brand source must be regular file or directory")
	}
	for _, sidecar := range []string{src + "-wal", src + "-shm", src + "-journal"} {
		if _, err := os.Lstat(sidecar); err == nil {
			return fmt.Errorf("active database sidecar forbids file migration: %s", filepath.Base(sidecar))
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	in, pinned, err := openPinnedRegular(dir, from)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(st, info) {
		return fmt.Errorf("brand source changed before publish")
	}
	if err := in.Sync(); err != nil {
		return err
	}
	now, err := pinnedIdentity(in)
	if err != nil || now != pinned {
		return fmt.Errorf("brand source changed during fsync")
	}
	now, err = pathIdentityAt(dir, from)
	if err != nil || now != pinned {
		return fmt.Errorf("brand source path changed before publish")
	}
	if hook != nil {
		hook("before_publish")
	}
	if err := renameNoReplace(dir, from, to); err != nil {
		return err
	}
	return dir.Sync()
}
