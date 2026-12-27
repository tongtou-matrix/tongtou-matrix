//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Use shell builtins in an approved probe. The system env executable may be
// a symlink outside the approved PATH even on a stock Ubuntu installation.
func checkDesktopChildEnv(t *testing.T, srv *desktopCoreServer, approvedDir string) {
	t.Helper()
	probe := filepath.Join(approvedDir, "tt-probe-env")
	const script = `#!/bin/sh
printf '%s\n' "$NO_PROXY"
case "$(export -p)" in *ELECTRON_*) exit 1;; esac
`
	if err := os.WriteFile(probe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	spec := desktopProbeSpec{Name: probe, Timeout: 2 * time.Second}
	_, out, _, err := srv.runDesktopSubprocess(context.Background(), spec)
	if err != nil || out != desktopNoProxyValue+"\n" {
		t.Fatalf("F6G-05 child env violation: NO_PROXY=%q err=%v", out, err)
	}
}

func TestDesktopEnvMergedUsrSymlink(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	usrBin := filepath.Join(root, "usr/bin")
	coreutils := filepath.Join(root, "usr/lib/cargo/bin/coreutils")
	for _, dir := range []string{usrBin, coreutils} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("usr/bin", bin); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(coreutils, "env")
	if err := os.WriteFile(target, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../lib/cargo/bin/coreutils/env", filepath.Join(usrBin, "env")); err != nil {
		t.Fatal(err)
	}
	path := usrBin + ":" + bin
	want, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"env", filepath.Join(usrBin, "env"), filepath.Join(bin, "env")} {
		if _, err := ResolveDesktopSubprocessBinary(name, path); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("%q: want permission denied for unapproved target, got %v", name, err)
		}
		if got, err := ResolveDesktopSubprocessBinary(name, path+":"+coreutils); err != nil || got != want {
			t.Fatalf("%q: got (%q, %v), want approved target %q", name, got, err, want)
		}
	}
}
