//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package observe

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func privateUnixState(dir string) bool {
	return unixStateForUID(dir, uint32(os.Getuid()))
}

func unixStateForUID(dir string, uid uint32) bool {
	path, err := filepath.Abs(dir)
	if err != nil || filepath.Dir(path) == path {
		return false
	}
	// macOS exposes system temporary directories via root-owned aliases.
	// Only expand those exact system links, never an arbitrary state symlink.
	if runtime.GOOS == "darwin" {
		for _, alias := range []string{"/var", "/tmp"} {
			if strings.HasPrefix(path, alias+"/") {
				if target, err := os.Readlink(alias); err == nil && filepath.Join("/", target) == "/private"+alias {
					path = "/private" + path
				}
			}
		}
	}
	leaf, err := os.Lstat(path)
	if err != nil || !leaf.IsDir() || leaf.Mode().Perm() != 0700 {
		return false
	}
	st, ok := leaf.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uid {
		return false
	}
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if err != nil || !info.IsDir() || (info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0) {
			return false
		}
		if pst, ok := info.Sys().(*syscall.Stat_t); !ok || (pst.Uid != uid && pst.Uid != 0) {
			return false
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	current, err := os.Lstat(path)
	return err == nil && os.SameFile(leaf, current)
}
