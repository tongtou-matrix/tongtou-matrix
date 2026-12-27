package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

func pipeKeyFD(t *testing.T, key []byte) (int, func()) {
	t.Helper()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw.WriteString(hex.EncodeToString(key) + "\n")
	_ = pw.Close()
	return int(pr.Fd()), func() { _ = pr.Close() }
}

func TestSessionF4ResumePlanAndContextRollbackCLI(t *testing.T) {
	dir := t.TempDir()
	ws := t.TempDir()
	wsFile := filepath.Join(ws, "app.go")
	orig := []byte("package app\n")
	if err := os.WriteFile(wsFile, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	scan, err := transcript.ScanWorkspaceBounded(ws, transcript.DriftScanBudget{})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(0x30 + i)
	}
	walPath := filepath.Join(dir, "f4-cli.wal.jsonl")
	w, err := transcript.OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.ExecuteGuardedDispatch("f4-cli-s1", "t1", scan.Fingerprint, "ok", 2, 0, func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	// resume-plan on clean WAL + unverified route -> exit 0 with EG-05 downgrade.
	fd1, close1 := pipeKeyFD(t, key)
	code := runSessionCmd([]string{
		"resume-plan", "--wal", walPath, "--key-fd", fmt.Sprintf("%d", fd1),
		"--session", "f4-cli-s1", "--route", "cli:codex", "--worktree", ws, "--expected-gen", "2", "--json",
	})
	close1()
	if code != 0 {
		t.Fatalf("resume-plan expected exit 0, got %d", code)
	}

	// resume-plan on Halted WAL -> exit 1.
	fd2, close2 := pipeKeyFD(t, key)
	code = runSessionCmd([]string{
		"resume-plan", "--wal", walPath, "--key-fd", fmt.Sprintf("%d", fd2),
		"--session", "f4-cli-s1", "--route", "cli:codex", "--expected-gen", "9",
	})
	close2()
	if code == 0 {
		t.Fatal("resume-plan on Halted WAL must exit non-zero")
	}

	// rollback without --confirm -> exit 1, zero disk write.
	fd3, close3 := pipeKeyFD(t, key)
	code = runSessionCmd([]string{
		"rollback", "--wal", walPath, "--key-fd", fmt.Sprintf("%d", fd3),
		"--session", "f4-cli-s1", "--worktree", ws, "--expected-gen", "2",
	})
	close3()
	if code == 0 {
		t.Fatal("rollback without --confirm must exit non-zero")
	}

	// rollback with --confirm -> exit 0 and workspace file stays byte-identical.
	fd4, close4 := pipeKeyFD(t, key)
	code = runSessionCmd([]string{
		"rollback", "--wal", walPath, "--key-fd", fmt.Sprintf("%d", fd4),
		"--session", "f4-cli-s1", "--worktree", ws, "--expected-gen", "2", "--confirm", "--json",
	})
	close4()
	if code != 0 {
		t.Fatalf("confirmed rollback expected exit 0, got %d", code)
	}
	after, err := os.ReadFile(wsFile)
	if err != nil || string(after) != string(orig) {
		t.Fatal("confirmed context rollback modified workspace file")
	}
}
