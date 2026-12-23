package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestI23MainCommandWiringSessionAndPreflight(t *testing.T) {
	if code := run([]string{"session", "--help"}); code != 0 {
		t.Fatalf("tongtou session --help exited %d", code)
	}
	if code := run([]string{"help", "session"}); code != 0 {
		t.Fatalf("tongtou help session exited %d", code)
	}
	if code := run([]string{"session", "recover", "--wal", "/nonexistent", "--session", "s1", "--key", "deadbeef"}); code == 0 {
		t.Fatal("tongtou session recover --key on argv must be rejected")
	}

	var buf bytes.Buffer
	origOut := preflightOut
	preflightOut = &buf
	defer func() { preflightOut = origOut }()

	if code := run([]string{"preflight", "--help"}); code != 0 {
		t.Fatalf("tongtou preflight --help exited %d", code)
	}
	if code := run([]string{"help", "preflight"}); code != 0 {
		t.Fatalf("tongtou help preflight exited %d", code)
	}

	buf.Reset()
	if code := run([]string{"preflight", "--json"}); code != 0 {
		t.Fatalf("tongtou preflight --json exited %d", code)
	}
	var payload map[string]any
	if err := json.Unmarshal(buf.Bytes(), &payload); err != nil {
		t.Fatalf("preflight --json returned invalid JSON: %v", err)
	}
	if _, ok := payload["headline_zh"]; !ok {
		t.Fatalf("preflight --json missing headline_zh: %v", payload)
	}

	// Must fail closed without --user-confirm.
	if code := run([]string{"preflight", "--check-route=cli:codex"}); code == 0 {
		t.Fatal("preflight --check-route without --user-confirm must exit non-zero")
	}
}

func TestI23DefaultWorktreeCheckFromSymlinkCWD(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake git test")
	}
	realDir := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "cwd-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	fakeGit := filepath.Join(binDir, "git")
	if err := os.WriteFile(fakeGit, []byte("#!/bin/sh\necho 'git version 2.54.0'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(linkDir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	gate, gerr := checkDefaultGitGate()
	if gerr != nil || !gate.VersionEligible || !gate.Enabled || gate.Version != "git version 2.54.0" {
		t.Fatalf("default git gate from symlinked cwd failed: gate=%+v err=%v", gate, gerr)
	}

	// When git cannot execute at all, gate stays disabled with frozen NativeGitDisabledDiagnostic and non-nil error.
	t.Setenv("PATH", t.TempDir())
	failGate, ferr := checkDefaultGitGate()
	if ferr == nil || failGate.Enabled || !strings.Contains(failGate.Diagnostic, NativeGitDisabledDiagnostic) {
		t.Fatalf("expected disabled gate when git missing, got gate=%+v err=%v", failGate, ferr)
	}
}
