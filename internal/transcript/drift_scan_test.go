package transcript

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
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
	_ = os.MkdirAll(filepath.Join(ws, ".git"), 0o700)
	_ = os.WriteFile(filepath.Join(ws, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600)

	// F2-04: normalizeBudget clamps excessive overrides to frozen §6.2 caps.
	clamped := normalizeBudget(DriftScanBudget{MaxDuration: time.Hour, MaxFiles: 99999, MaxBytes: 1 << 40})
	if clamped.MaxDuration != DefaultDriftMaxDuration || clamped.MaxFiles != DefaultDriftMaxFiles || clamped.MaxBytes != DefaultDriftMaxBytes {
		t.Fatalf("budget clamp failed: %+v", clamped)
	}

	full, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 100, MaxBytes: 1024 * 1024})
	if err != nil || full.BudgetExceeded || full.FilesScanned != 6 || len(full.Fingerprint) != 64 {
		t.Fatalf("full bounded scan failed: %+v err=%v", full, err)
	}

	cutFiles, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 3, MaxBytes: 1024 * 1024})
	if err != nil || !cutFiles.BudgetExceeded || cutFiles.ExceededReason != "file_count_budget_exceeded" {
		t.Fatalf("expected file-count cutoff, got %+v err=%v", cutFiles, err)
	}

	cutBytes, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 100, MaxBytes: 25})
	if err != nil || !cutBytes.BudgetExceeded || cutBytes.ExceededReason != "byte_budget_exceeded" {
		t.Fatalf("expected byte cutoff, got %+v err=%v", cutBytes, err)
	}
	unscanned, err := InspectUnscannedRange(ws, cutBytes.ScannedPaths)
	if err != nil || unscanned.UnscannedFiles == 0 || len(unscanned.UnscannedDirs) == 0 {
		t.Fatalf("expected non-empty read-only unscanned range, got %+v err=%v", unscanned, err)
	}

	// F2-04: tiny duration budget (1ns) must NOT publish a complete fingerprint.
	cutDur, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxDuration: time.Nanosecond})
	if err != nil || !cutDur.BudgetExceeded || cutDur.Fingerprint != "" {
		t.Fatalf("tiny duration budget must fail cutoff without fingerprint, got %+v err=%v", cutDur, err)
	}

	// F2-04: canceling inside final onProgress callback MUST return context.Canceled!
	ctx, cancel := context.WithCancel(context.Background())
	progCalls := 0
	if _, err := ScanWorkspaceFullCancelable(ctx, ws, func(files int, _ int64) {
		progCalls = files
		if files == 6 {
			cancel()
		}
	}); err == nil {
		t.Fatalf("cancellation on final progress callback must be honored (progCalls=%d)", progCalls)
	}

	rescanned, err := ScanWorkspaceFullCancelable(context.Background(), ws, nil)
	if err != nil || rescanned.Fingerprint != full.Fingerprint {
		t.Fatalf("full rescan mismatch: got fp=%s want=%s err=%v", rescanned.Fingerprint, full.Fingerprint, err)
	}

	// F2-05: symlink root rejected; interior symlink hashed as metadata without descending.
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
		if _, err := InspectUnscannedRange(linkRoot, nil); err == nil {
			t.Fatal("InspectUnscannedRange must reject symlink workspace root")
		}
		if err := os.Symlink(extDir, filepath.Join(ws, "ext-link")); err != nil {
			t.Fatal(err)
		}
		withLink, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 100, MaxBytes: 1024 * 1024})
		if err != nil || withLink.FilesScanned != 7 {
			t.Fatalf("interior symlink should be hashed as link only without descending, got %+v err=%v", withLink, err)
		}
		// F2-05 / B3: retargeting an interior symlink MUST change the fingerprint!
		extDir2 := t.TempDir()
		_ = os.Remove(filepath.Join(ws, "ext-link"))
		if err := os.Symlink(extDir2, filepath.Join(ws, "ext-link")); err != nil {
			t.Fatal(err)
		}
		retargeted, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 100, MaxBytes: 1024 * 1024})
		if err != nil || retargeted.Fingerprint == withLink.Fingerprint {
			t.Fatalf("retargeting interior symlink must change fingerprint: before=%s after=%s err=%v", withLink.Fingerprint, retargeted.Fingerprint, err)
		}
		// F2-05: Unix filename containing literal backslash must be scanned without error.
		if err := os.WriteFile(filepath.Join(ws, `back\slash.txt`), []byte("unix-backslash"), 0o600); err != nil {
			t.Fatal(err)
		}
		withBS, err := ScanWorkspaceBounded(ws, DriftScanBudget{MaxFiles: 100, MaxBytes: 1024 * 1024})
		if err != nil || withBS.FilesScanned != 8 || withBS.Fingerprint == retargeted.Fingerprint {
			t.Fatalf("Unix backslash filename must be included in scan, got %+v err=%v", withBS, err)
		}
	}
}
