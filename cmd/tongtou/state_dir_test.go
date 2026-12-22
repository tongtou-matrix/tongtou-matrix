package main

import (
	"bytes"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func testStateDir(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(home, ".tongtou-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	return root
}

func TestLocalStateIsolation(t *testing.T) {
	root := testStateDir(t)
	t.Setenv("HOME", root)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", root)
	}
	s, err := openState("")
	if err != nil || s.dir != filepath.Join(root, ".tongtou") {
		t.Fatal("default state", err)
	}
	for name, mode := range map[string]os.FileMode{"": 0700, "transcript": 0700, "evidence": 0700, "audit.jsonl": 0600, "transcript.key": 0600} {
		info, err := os.Stat(filepath.Join(s.dir, name))
		if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != mode {
			t.Fatalf("bad mode %s", name)
		}
	}
	path := filepath.Join(s.dir, "transcript.key")
	key, err := os.ReadFile(path)
	if err != nil || len(key) != 32 || bytes.Equal(key, make([]byte, 32)) {
		t.Fatal("key generation")
	}
	if runtime.GOOS != "windows" {
		if err = os.Chmod(path, 0640); err != nil {
			t.Fatal(err)
		}
		if _, err = openState(s.dir); err == nil || strings.Contains(err.Error(), path) {
			t.Fatal("unsafe permissions or path disclosure")
		}
		if err = os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	turn, err := s.transcripts.BeginTurn(transcript.ModeFull)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := s.transcripts.Append(turn, transcript.AppendInput{SessionID: "example", RawInput: "local example"}); err != nil || !saved.Persisted {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, make([]byte, 32), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = openState(s.dir); err == nil {
		t.Fatal("wrong key accepted")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err = openState(s.dir); err == nil {
		t.Fatal("lost key silently regenerated")
	}
	if err = os.Symlink(filepath.Join(s.dir, "audit.jsonl"), path); err != nil {
		t.Fatal(err)
	}
	if _, err = openState(s.dir); err == nil {
		t.Fatal("symlink key")
	}
}

func TestLocalStateUnsafePaths(t *testing.T) {
	for _, kind := range []string{"git", "writable", "link"} {
		root := testStateDir(t)
		var err error
		switch kind {
		case "git":
			err = os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: elsewhere"), 0600)
		case "writable":
			if runtime.GOOS == "windows" {
				continue
			} // TestWinStateACL checks DACLs.
			err = os.Chmod(root, 0770)
		case "link":
			link := filepath.Join(root, "alias")
			err = os.Symlink(root, link)
			root = link
		}
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, "state")
		if _, err = openState(path); err == nil {
			t.Fatalf("accepted %s", kind)
		}
		if _, err = os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("wrote to unsafe parent")
		}
	}
}

func TestPrivateDirectoryRequiresCleanAbsolutePath(t *testing.T) {
	root := testStateDir(t)
	for _, path := range []string{filepath.Base(root), root + string(filepath.Separator) + "."} {
		if err := privateDirectory(path); err != errState {
			t.Fatalf("expected invalid state path to be rejected, got %v", err)
		}
	}
}

func TestWebControlReadPrivateFileMissingDirectory(t *testing.T) {
	dir := filepath.Join(testStateDir(t), "test-evidence")
	if data, err := readPrivateFile(dir, "missing.json", 1024); err != os.ErrNotExist || data != nil {
		t.Fatalf("missing evidence directory: got %q, %v", data, err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("read created the evidence directory or stat failed: %v", err)
	}
}

func TestWebControlPrivateEvidenceLimits(t *testing.T) {
	dir := filepath.Join(testStateDir(t), "test-evidence")
	const name = "fixture.json"
	if err := writePrivateFile(dir, name, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if b, err := readPrivateFile(dir, name, 2); err != nil || string(b) != "{}" {
		t.Fatalf("exact limit: %q %v", b, err)
	}
	if _, err := readPrivateFile(dir, name, 1); err == nil {
		t.Fatal("oversize file accepted")
	}
	if err := os.Link(filepath.Join(dir, name), filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := readPrivateFile(dir, name, 2); err == nil {
		t.Fatal("hard-linked evidence accepted")
	}
}

func TestConcurrentInitialization(t *testing.T) {
	root := filepath.Join(testStateDir(t), "state")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := openState(root); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestObserveAndDemo(t *testing.T) {
	dir := testStateDir(t)
	for _, tc := range []struct {
		demo bool
		want string
	}{{false, `"audit_chain_count":0`}, {true, `"audit_chain_count":2`}, {false, `"audit_chain_count":0`}} {
		args := []string{"observe", "--state-dir", dir, "--json"}
		if tc.demo {
			args = append(args, "--demo")
		}
		code, out, diag := captureRun(t, args...)
		if code != 0 || !strings.Contains(out, tc.want) || !strings.Contains(out, `"audit_chain_valid":true`) {
			t.Fatal(code, out, diag)
		}
	}
	if code, out, diag := captureRun(t, "transcript", "--demo", "--json"); code != 0 || !strings.Contains(out, `"temporary_only":true`) {
		t.Fatal(code, out, diag)
	}
}
