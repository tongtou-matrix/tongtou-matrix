//go:build unix

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func plantManagedGitdir(t *testing.T, repo, target, name string) {
	t.Helper()
	admin := filepath.Join(repo, ".git", "worktrees", name)
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	gitFile := filepath.Join(target, ".git")
	body := "gitdir: " + admin + "\n"
	if err := os.WriteFile(gitFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(admin, "gitdir"), []byte(gitFile+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeFakeGit(t *testing.T, versionLine string) (string, string) {
	t.Helper()
	return writeFakeGitExit(t, versionLine, 0)
}

func writeFakeGitExit(t *testing.T, versionLine string, code int) (string, string) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "args.log")
	bin := filepath.Join(dir, "git")
	script := "#!/bin/sh\nlog=" + strconv.Quote(logPath) + "\nfor a in \"$@\"; do\n  if [ \"$a\" = version ]; then\n    echo " + strconv.Quote(versionLine) + "\n    exit " + strconv.Itoa(code) + "\n  fi\ndone\nprintf '%s\\n' \"$@\" >> \"$log\"\nexit 0\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, logPath
}

func TestWorktreeGateFakeGit(t *testing.T) {
	openBin, _ := writeFakeGit(t, "git version 2.54.0")
	gate, err := CheckNativeWorktreeGate(openBin)
	if err != nil || !gate.Enabled || gate.Diagnostic != "" {
		t.Fatalf("open gate %+v %v", gate, err)
	}
	if gate.Longpaths {
		t.Fatal("longpaths on non-windows")
	}
	closed, _ := writeFakeGit(t, "git version 2.50.1 (Apple Git-155)")
	gate, err = CheckNativeWorktreeGate(closed)
	if err != nil {
		t.Fatal(err)
	}
	if gate.Enabled || gate.Diagnostic != NativeGitDisabledDiagnostic {
		t.Fatalf("closed %+v", gate)
	}
	bad, _ := writeFakeGit(t, "not a version")
	gate, err = CheckNativeWorktreeGate(bad)
	if err != nil || gate.Enabled {
		t.Fatalf("unparsed %+v %v", gate, err)
	}
}

func TestWorktreeOldGitLeavesTree(t *testing.T) {
	bin, logPath := writeFakeGit(t, "git version 2.53.9")
	repo := t.TempDir()
	wt := filepath.Join(t.TempDir(), "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(wt, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := NativeWorktreeCleanup(bin, repo, wt)
	if err == nil || err.Error() != NativeGitDisabledDiagnostic {
		t.Fatal(err)
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "keep" {
		t.Fatalf("tree changed %q %v", got, err)
	}
	if _, err := os.Stat(logPath); err == nil {
		b, _ := os.ReadFile(logPath)
		if len(b) != 0 {
			t.Fatalf("git ran: %s", b)
		}
	}
}

func TestWorktreeNativeAddAndCleanup(t *testing.T) {
	bin, logPath := writeFakeGit(t, "git version 2.54.1 (Apple Git-155)")
	repo := t.TempDir()
	target := filepath.Join(t.TempDir(), "co")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "f.txt"), []byte("z"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NativeWorktreeAdd(bin, repo, target); err != nil {
		t.Fatal(err)
	}
	plantManagedGitdir(t, repo, target, "co")
	if err := NativeWorktreeCleanup(bin, repo, target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("target remains", err)
	}
	logb, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(logb)
	if strings.Contains(log, "remove") {
		t.Fatalf("log %s", log)
	}
	if !strings.Contains(log, "add") || !strings.Contains(log, "prune") {
		t.Fatalf("log %s", log)
	}
}

func TestWorktreeUnlinkLeavesExternalSentinel(t *testing.T) {
	ext := t.TempDir()
	sentinel := filepath.Join(ext, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("ext"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ext, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(ext, "nested", "deep.txt")
	if err := os.WriteFile(deep, []byte("deep"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wt, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "sub", "real.txt"), []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ext, filepath.Join(wt, "sub", "jump")); err != nil {
		t.Fatal(err)
	}
	bin, _ := writeFakeGit(t, "git version 2.54.0.windows.1")
	repo := t.TempDir()
	plantManagedGitdir(t, repo, wt, "wt")
	if err := NativeWorktreeCleanup(bin, repo, wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatal("worktree remains", err)
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "ext" {
		t.Fatalf("sentinel %q %v", got, err)
	}
	got, err = os.ReadFile(deep)
	if err != nil || string(got) != "deep" {
		t.Fatalf("deep %q %v", got, err)
	}
}

func TestWorktreeCheckCLI(t *testing.T) {
	code, stdout, stderr := captureRun(t, "worktree", "--help")
	if code != 0 || !strings.Contains(stdout, "worktree check") || stderr != "" {
		t.Fatalf("help %d %q %q", code, stdout, stderr)
	}
	code, stdout, stderr = captureRun(t, "help", "worktree")
	if code != 0 || !strings.Contains(stdout, "worktree check") || stderr != "" {
		t.Fatalf("help command %d %q %q", code, stdout, stderr)
	}
	low, _ := writeFakeGit(t, "git version 2.50.1 (Apple Git-155)")
	code, stdout, stderr = captureRun(t, "worktree", "check", "--git-bin", low, "--json")
	if code != 1 {
		t.Fatalf("low code %d %s", code, stderr)
	}
	wantErr := "tongtou: " + NativeGitDisabledDiagnostic + "\n"
	if stderr != wantErr {
		t.Fatalf("stderr %q", stderr)
	}
	var payload struct {
		Enabled    bool   `json:"enabled"`
		Diagnostic string `json:"diagnostic"`
		Version    string `json:"version"`
		Longpaths  bool   `json:"longpaths"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatal(err, stdout)
	}
	if payload.Enabled || payload.Diagnostic != NativeGitDisabledDiagnostic || payload.Longpaths {
		t.Fatalf("payload %+v", payload)
	}
	if !strings.Contains(payload.Version, "2.50.1") {
		t.Fatal(payload.Version)
	}
	high, _ := writeFakeGit(t, "git version 2.54.0")
	code, stdout, stderr = captureRun(t, "worktree", "check", "--git-bin", high, "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("high %d %q %q", code, stdout, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Enabled || payload.Diagnostic != "" || !strings.Contains(payload.Version, "2.54.0") {
		t.Fatalf("payload %+v", payload)
	}
	var flags struct {
		VersionEligible bool   `json:"versionEligible"`
		FeatureEnabled  bool   `json:"featureEnabled"`
		EvidenceGap     string `json:"evidenceGap"`
	}
	if err := json.Unmarshal([]byte(stdout), &flags); err != nil {
		t.Fatal(err)
	}
	if !flags.VersionEligible || !flags.FeatureEnabled || flags.EvidenceGap != "" {
		t.Fatalf("flags %+v", flags)
	}
	code, stdout, _ = captureRun(t, "worktree", "check", "--git-bin", low, "--json")
	if err := json.Unmarshal([]byte(stdout), &flags); err != nil {
		t.Fatal(err)
	}
	if flags.VersionEligible || flags.FeatureEnabled || flags.EvidenceGap != "" {
		t.Fatalf("low flags %+v", flags)
	}
	missing := filepath.Join(t.TempDir(), "missing-git")
	code, _, stderr = captureRun(t, "worktree", "check", "--git-bin", missing)
	if code != 1 || stderr != wantErr {
		t.Fatalf("missing %d %q", code, stderr)
	}
}

func TestWorktreeNonZeroVersionDisablesGate(t *testing.T) {
	bin, _ := writeFakeGitExit(t, "git version 2.54.0", 1)
	gate, err := CheckNativeWorktreeGate(bin)
	if err == nil {
		t.Fatal("nonzero git version was accepted")
	}
	if gate.Enabled || gate.FeatureEnabled {
		t.Fatalf("%+v", gate)
	}
	if !strings.Contains(gate.Version, "2.54.0") {
		t.Fatalf("version output dropped: %+v", gate)
	}
}

func TestWorktreeMissingBacklinkIsRejected(t *testing.T) {
	bin, _ := writeFakeGit(t, "git version 2.54.0")
	repo := t.TempDir()
	wt := t.TempDir()
	admin := filepath.Join(repo, ".git", "worktrees", "wt")
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+admin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(wt, "keep.txt")
	if err := os.WriteFile(kept, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NativeWorktreeCleanup(bin, repo, wt); err == nil {
		t.Fatal("missing backlink accepted")
	}
	got, err := os.ReadFile(kept)
	if err != nil || string(got) != "keep" {
		t.Fatalf("file %q %v", got, err)
	}
}

func TestWorktreeSymlinkRootIsRejected(t *testing.T) {
	ext := t.TempDir()
	sentinel := filepath.Join(ext, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(ext, link); err != nil {
		t.Fatal(err)
	}
	bin, _ := writeFakeGit(t, "git version 2.54.0")
	err := NativeWorktreeCleanup(bin, t.TempDir(), link)
	if err == nil {
		t.Fatal("symlink root accepted")
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "x" {
		t.Fatalf("external %q %v", got, err)
	}
}

func TestWorktreeArbitraryDirIsRejected(t *testing.T) {
	bin, _ := writeFakeGit(t, "git version 2.54.0")
	repo := t.TempDir()
	dir := t.TempDir()
	kept := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(kept, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := NativeWorktreeCleanup(bin, repo, dir)
	if err == nil {
		t.Fatal("arbitrary directory accepted")
	}
	got, err := os.ReadFile(kept)
	if err != nil || string(got) != "keep" {
		t.Fatalf("file %q %v", got, err)
	}
}
