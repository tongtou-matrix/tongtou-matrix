//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package observe

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUnixStateOwnerAndAncestors(t *testing.T) {
	parent := t.TempDir()
	leaf := filepath.Join(parent, "intermediate", "state")
	if err := os.MkdirAll(leaf, 0700); err != nil {
		t.Fatal(err)
	}
	if unixStateForUID(leaf, uint32(os.Getuid())+1) {
		t.Fatal("foreign UID accepted")
	}
	for _, tc := range []struct {
		mode os.FileMode
		want bool
	}{{0755, true}, {0775, false}, {0702, false}, {0777 | os.ModeSticky, true}} {
		if err := os.Chmod(parent, tc.mode); err != nil {
			t.Fatal(err)
		}
		if got := privateUnixState(leaf); got != tc.want {
			t.Fatal(tc.mode, got)
		}
	}
}
