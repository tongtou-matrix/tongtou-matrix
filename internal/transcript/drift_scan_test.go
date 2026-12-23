package transcript

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDriftScanBoundedCutoffUnscannedAndFullRescan(t *testing.T) {
	ws := t.TempDir()
	for i := 0; i < 6; i++ {
		sub := filepath.Join(ws, fmt.Sprintf("dir-%d", i%2))
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, fmt.Sprintf("f-%02d.txt", i)), []byte("hello-world-payload"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// .git directory must be ignored by drift scanner.
	if err := os.MkdirAll(filepath.Join(ws, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Full bounded scan succeeds.
	full, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 100, MaxBytes: 1024 * 1024})
	if err != nil || full.BudgetExceeded || full.FilesScanned != 6 || len(full.Fingerprint) != 64 {
		t.Fatalf("full bounded scan failed: %+v err=%v", full, err)
	}

	// 2. T-R-02 file-count budget cutoff -> BudgetExceeded=true.
	cutFiles, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 3, MaxBytes: 1024 * 1024})
	if err != nil || !cutFiles.BudgetExceeded || cutFiles.ExceededReason != "file_count_budget_exceeded" {
		t.Fatalf("expected file-count cutoff, got %+v err=%v", cutFiles, err)
	}

	// 3. T-R-02 byte budget cutoff -> BudgetExceeded=true + read-only InspectUnscannedRange.
	cutBytes, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 100, MaxBytes: 25})
	if err != nil || !cutBytes.BudgetExceeded || cutBytes.ExceededReason != "byte_budget_exceeded" {
		t.Fatalf("expected byte cutoff, got %+v err=%v", cutBytes, err)
	}
	unscanned, err := InspectUnscannedRange(ws, cutBytes.ScannedPaths)
	if err != nil || unscanned.UnscannedFiles == 0 || len(unscanned.UnscannedDirs) == 0 {
		t.Fatalf("expected non-empty read-only unscanned range, got %+v err=%v", unscanned, err)
	}

	// 4. Cancelable unbounded full rescan respects context cancellation and reports progress.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ScanWorkspaceFullCancelable(cancelCtx, ws, nil); err == nil {
		t.Fatal("expected canceled context to stop full rescan")
	}
	progCalls := 0
	rescanned, err := ScanWorkspaceFullCancelable(context.Background(), ws, func(int, int64) { progCalls++ })
	if err != nil || rescanned.Fingerprint != full.Fingerprint || progCalls != 6 {
		t.Fatalf("full rescan mismatch: got fp=%s want=%s prog=%d err=%v", rescanned.Fingerprint, full.Fingerprint, progCalls, err)
	}

	// 5. Symlink root rejected; interior symlink does not escape into external dir.
	if runtime.GOOS != "windows" {
		extDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(extDir, "secret.txt"), []byte("external"), 0o600)
		linkRoot := filepath.Join(t.TempDir(), "link-ws")
		if err := os.Symlink(ws, linkRoot); err != nil {
			t.Fatal(err)
		}
		if _, err := ScanWorkspaceBounded(linkRoot, DriftScanBudget{}); err == nil {
			t.Fatal("symlink workspace root must be rejected")
		}
		if err := os.Symlink(extDir, filepath.Join(ws, "ext-link")); err != nil {
			t.Fatal(err)
		}
		withLink, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 100, MaxBytes: 1024 * 1024})
		if err != nil || withLink.FilesScanned != 7 {
			t.Fatalf("interior symlink should be hashed as link only without descending, got %+v err=%v", withLink, err)
		}
	}
}
