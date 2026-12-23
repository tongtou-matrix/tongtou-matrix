package provenance

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func sha256Of(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestUpdateBindTUPD01PostVerifyTamperDebExclusionAndLocalRollback(t *testing.T) {
	payload := []byte("#!/bin/sh\necho tongtou 1.1.0\n")
	wantSHA := sha256Of(payload)
	stageParent := t.TempDir()

	// §4.7: .deb MUST exit self-install byte path immediately!
	if _, err := StageVerifiedPackage(stageParent, "tongtou-matrix_1.1.0_amd64.deb", "deb", "1.1.0", 2, payload, wantSHA, int64(len(payload))); !errors.Is(err, ErrDebSystemManagedOnly) {
		t.Fatalf(".deb must be rejected from self-install staging, got %v", err)
	}

	pkg, err := StageVerifiedPackage(stageParent, "tongtou-darwin-arm64", "cli", "1.1.0", 2, payload, wantSHA, int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(pkg.PrivateDir)

	// Re-verify untampered bound package succeeds.
	got, err := OpenAndReverifyBoundPackage(pkg)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("untampered bound package failed re-verify: %v", err)
	}

	// T-UPD-01: Tampering 1 byte after verification MUST be refused before install!
	_ = os.Chmod(pkg.ReadOnlyPath, 0o600)
	tampered := append([]byte(nil), payload...)
	tampered[len(tampered)-2] ^= 0x01
	if err := os.WriteFile(pkg.ReadOnlyPath, tampered, 0o400); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAndReverifyBoundPackage(pkg); !errors.Is(err, ErrBoundPackageTampered) {
		t.Fatalf("T-UPD-01 failed: post-verify tamper must return ErrBoundPackageTampered, got %v", err)
	}

	// Re-stage clean package and verify AtomicSwapWithPrevAndVerify + RollbackToLocalPrev.
	pkg2, err := StageVerifiedPackage(stageParent, "tongtou-darwin-arm64", "cli", "1.1.0", 2, payload, wantSHA, int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(pkg2.PrivateDir)

	targetDir := t.TempDir()
	targetBin := filepath.Join(targetDir, "tongtou")
	origBin := []byte("#!/bin/sh\necho tongtou 1.0.0\n")
	if err := os.WriteFile(targetBin, origBin, 0o755); err != nil {
		t.Fatal(err)
	}

	// Failed smoke check must preserve original binary untouched.
	if _, err := AtomicSwapWithPrevAndVerify(targetBin, pkg2, nil, func(string) error {
		return errors.New("smoke failed")
	}); err == nil {
		t.Fatal("failed smoke check must abort swap")
	}
	cur, _ := os.ReadFile(targetBin)
	if string(cur) != string(origBin) {
		t.Fatal("failed smoke check corrupted original binary")
	}

	// Passing smoke check swaps atomically, saves .prev, and returns exact backup provenance.
	rcpt, err := AtomicSwapWithPrevAndVerify(targetBin, pkg2, nil, func(string) error { return nil })
	if err != nil || rcpt.PrevPath != targetBin+".prev" || !rcpt.HadPriorTarget || rcpt.PrevSHA256 != sha256Of(origBin) || rcpt.InstalledSHA256 != wantSHA {
		t.Fatalf("atomic swap failed: rcpt=%+v err=%v", rcpt, err)
	}
	cur, _ = os.ReadFile(targetBin)
	if string(cur) != string(payload) {
		t.Fatalf("expected swapped binary bytes, got %q", cur)
	}

	// Local .prev rollback using pinned .prev.sha256 sidecar (empty expectedPrevSHA256) restores origBin.
	if err := RollbackToLocalPrev(targetBin, ""); err != nil {
		t.Fatalf("RollbackToLocalPrev failed: %v", err)
	}
	restored, _ := os.ReadFile(targetBin)
	if string(restored) != string(origBin) {
		t.Fatalf("rollback did not restore original binary")
	}

	// Tampered .prev against pinned .prev.sha256 MUST fail closed with ErrBoundPackageTampered!
	if err := os.WriteFile(targetBin+".prev", []byte("tampered-prev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RollbackToLocalPrev(targetBin, ""); !errors.Is(err, ErrBoundPackageTampered) {
		t.Fatalf("tampered .prev must fail with ErrBoundPackageTampered, got %v", err)
	}
}
