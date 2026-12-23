package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestSessionRecoveryCLIAndArgvKeyGuard(t *testing.T) {
	// Reject --key on argv fail-closed.
	if code := runSessionCmd([]string{"recover", "--key", "deadbeef"}); code == 0 {
		t.Fatal("--key on argv must be rejected")
	}
	if code := runSessionCmd([]string{"--help"}); code != 0 {
		t.Fatalf("session --help expected exit 0, got %d", code)
	}

	dir := t.TempDir()
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\n"), 0o600)
	scan, err := transcript.ScanWorkspaceBounded(ws, transcript.DriftScanBudget{})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	walPath := filepath.Join(dir, "cli.wal.jsonl")
	w, err := transcript.OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.ExecuteGuardedDispatch("cli-s1", "t1", scan.Fingerprint, "ok", 2, 0, func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	// Clean WAL -> exit 0.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw.WriteString(hex.EncodeToString(key) + "\n")
	_ = pw.Close()
	code := runSessionCmd([]string{
		"recover", "--wal", walPath, "--key-fd", fmt.Sprintf("%d", pr.Fd()),
		"--session", "cli-s1", "--worktree", ws, "--expected-gen", "2", "--json",
	})
	_ = pr.Close()
	if code != 0 {
		t.Fatalf("expected exit 0 on clean session recovery, got %d", code)
	}

	// Anti-rollback gen mismatch -> Halted exit 1.
	pr2, pw2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw2.WriteString(hex.EncodeToString(key) + "\n")
	_ = pw2.Close()
	code = runSessionCmd([]string{
		"recover", "--wal", walPath, "--key-fd", fmt.Sprintf("%d", pr2.Fd()),
		"--session", "cli-s1", "--expected-gen", "5",
	})
	_ = pr2.Close()
	if code == 0 {
		t.Fatal("expected non-zero exit on Halted anti-rollback mismatch")
	}

	// Unknown (dispatch_started without receipt) -> exit 0 with ResumePacket JSON, not Halted.
	_, _ = w.AppendDurable(transcript.RecoveryWALRecord{Gen: 2, SessionID: "cli-s1", TaskID: "t2", Phase: protocol.PhaseIntentRecorded})
	_, _ = w.AppendDurable(transcript.RecoveryWALRecord{Gen: 2, SessionID: "cli-s1", TaskID: "t2", Phase: protocol.PhaseDispatchStarted})
	pr3, pw3, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw3.WriteString(hex.EncodeToString(key) + "\n")
	_ = pw3.Close()
	code = runSessionCmd([]string{
		"recover", "--wal", walPath, "--key-fd", fmt.Sprintf("%d", pr3.Fd()),
		"--session", "cli-s1", "--expected-gen", "2", "--json",
	})
	_ = pr3.Close()
	if code != 0 {
		t.Fatalf("expected exit 0 for non-Halted unknown recovery report, got %d", code)
	}

	// F2-07: --unscanned against nonexistent --worktree MUST return non-zero (never fake exit 0).
	pr4, pw4, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw4.WriteString(hex.EncodeToString(key) + "\n")
	_ = pw4.Close()
	code = runSessionCmd([]string{
		"recover", "--wal", walPath, "--key-fd", fmt.Sprintf("%d", pr4.Fd()),
		"--session", "cli-s1", "--worktree", filepath.Join(dir, "no-such-ws"), "--expected-gen", "2", "--unscanned",
	})
	_ = pr4.Close()
	if code == 0 {
		t.Fatal("F2-07 failed: --unscanned on nonexistent worktree must return non-zero exit")
	}

	// B2: --state-meta high schema triggers version_back + readonly self-guard without crashing.
	metaPath := filepath.Join(dir, "state.meta.json")
	_ = os.WriteFile(metaPath, []byte(`{"schema_version":99,"writer_version":"v2.0.0"}`), 0o600)
	pr5, pw5, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw5.WriteString(hex.EncodeToString(key) + "\n")
	_ = pw5.Close()
	code = runSessionCmd([]string{
		"recover", "--wal", walPath, "--key-fd", fmt.Sprintf("%d", pr5.Fd()),
		"--session", "cli-s1", "--state-meta", metaPath, "--expected-gen", "2", "--json",
	})
	_ = pr5.Close()
	if code != 0 {
		t.Fatalf("expected exit 0 for version_back JSON report, got %d", code)
	}
}
