//go:build !windows

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeDesktopGitStub(t *testing.T, dir, script string) string {
	t.Helper()
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDesktopGitProbeUsesChildPath(t *testing.T) {
	parent := t.TempDir()
	child := t.TempDir()
	parentMark := filepath.Join(parent, "ran")
	childMark := filepath.Join(child, "ran")
	writeDesktopGitStub(t, parent, "#!/bin/sh\necho parent > \"$MARK\"\necho git version parent\n")
	writeDesktopGitStub(t, child, "#!/bin/sh\necho child > \"$MARK\"\necho git version child\n")
	t.Setenv("PATH", parent)
	env := []string{"PATH=" + child, "MARK=" + childMark}
	script := "#!/bin/sh\necho child > \"$MARK\"\necho git version child\n"
	if err := os.WriteFile(filepath.Join(child, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resolved, out, _, err := gitVersionOneShot(ctx, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "git version child") {
		t.Fatalf("output %q", out)
	}
	if _, err := os.Stat(parentMark); !os.IsNotExist(err) {
		t.Fatalf("parent git ran: %v", err)
	}
	if _, err := os.Stat(childMark); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(child, "git"))
	if err != nil || resolved != want {
		t.Fatalf("resolved %q want %q err %v", resolved, want, err)
	}
	srv := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, ioDiscard(), 80, 30)
	srv.childEnv = env
	cmd, err := srv.buildDesktopSubprocessCommand(context.Background(), "git")
	if err != nil || cmd.Path != resolved {
		t.Fatalf("which %v %v", cmd, err)
	}
}

func TestDesktopGitProbeRejectsSymlinkAndMissing(t *testing.T) {
	outside := t.TempDir()
	approved := t.TempDir()
	mark := filepath.Join(outside, "ran")
	writeDesktopGitStub(t, outside, "#!/bin/sh\necho ran > \""+mark+"\"\necho git version escaped\n")
	if err := os.Symlink(filepath.Join(outside, "git"), filepath.Join(approved, "git")); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := gitVersionOneShot(context.Background(), []string{"PATH=" + approved})
	if err == nil || !os.IsPermission(err) && !errorsIsPerm(err) {
		t.Fatalf("symlink err %v", err)
	}
	if _, statErr := os.Stat(mark); !os.IsNotExist(statErr) {
		t.Fatalf("symlink target started: %v", statErr)
	}
	empty := t.TempDir()
	_, _, _, err = gitVersionOneShot(context.Background(), []string{"PATH=" + empty})
	if err == nil || !os.IsNotExist(err) {
		t.Fatalf("missing err %v", err)
	}
	rec := httptest.NewRecorder()
	srv := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, ioDiscard(), 80, 30)
	srv.childEnv = []string{"PATH=" + empty}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subprocess/probe", nil)
	srv.serveGitVersionProbe(rec, req, time.Second)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing probe %d %s", rec.Code, rec.Body.String())
	}
}

func TestDesktopGitProbeTimeoutAndExit(t *testing.T) {
	dir := t.TempDir()
	writeDesktopGitStub(t, dir, "#!/bin/sh\n/bin/sleep 30\n")
	srv := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, ioDiscard(), 80, 30)
	srv.childEnv = []string{"PATH=" + dir}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subprocess/probe", nil)
	start := time.Now()
	rec := httptest.NewRecorder()
	srv.serveGitVersionProbe(rec, req, 250*time.Millisecond)
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("timeout %d %s", rec.Code, rec.Body.String())
	}
	if time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("probe waited %s", time.Since(start))
	}
	held := t.TempDir()
	pidFile := filepath.Join(held, "pid")
	writeDesktopGitStub(t, held, "#!/bin/sh\n/bin/sleep 30 >&1 &\necho $! > \"$MARK\"\nexit 0\n")
	srv.childEnv = []string{"PATH=" + held, "MARK=" + pidFile}
	t.Cleanup(func() {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil {
			return
		}
		proc, err := os.FindProcess(pid)
		if err == nil {
			_ = proc.Kill()
		}
	})
	start = time.Now()
	rec = httptest.NewRecorder()
	srv.serveGitVersionProbe(rec, req, time.Second)
	if time.Since(start) > time.Second {
		t.Fatalf("held pipe waited %s code %d", time.Since(start), rec.Code)
	}
	fail := t.TempDir()
	writeDesktopGitStub(t, fail, "#!/bin/sh\necho no\nexit 3\n")
	srv.childEnv = []string{"PATH=" + fail}
	rec = httptest.NewRecorder()
	srv.serveGitVersionProbe(rec, req, time.Second)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("exit %d %s", rec.Code, rec.Body.String())
	}
}

func ioDiscard() *strings.Builder { return &strings.Builder{} }

func errorsIsPerm(err error) bool {
	return err != nil && os.IsPermission(err)
}
