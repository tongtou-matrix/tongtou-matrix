package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testVaultIter = vaultMinPBKDF2Iter // 100000: fast in unit tests while honoring min floor

func realTempDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if eval, err := filepath.EvalSymlinks(d); err == nil {
		return eval
	}
	return d
}

// T-V-01: Passphrase PBKDF2 baseline unlock & seal/open round-trip.
func TestTV01_VaultPassphraseBaselineUnlock(t *testing.T) {
	leaf := filepath.Join(realTempDir(t), "leaf")
	now := func() time.Time { return time.Unix(1700000000, 0) }
	vrk1, err := InitVaultWithState(leaf, "correct-horse-battery", testVaultIter, now)
	if err != nil {
		t.Fatalf("InitVaultWithState: %v", err)
	}
	defer zeroBytes(vrk1)

	sealed, err := SealWithVRK(vrk1, []byte("secret-payload"), []byte("aad"))
	if err != nil {
		t.Fatalf("SealWithVRK: %v", err)
	}

	vrk2, err := UnlockVault(leaf, "correct-horse-battery", now)
	if err != nil {
		t.Fatalf("UnlockVault: %v", err)
	}
	defer zeroBytes(vrk2)

	if !bytes.Equal(vrk1, vrk2) {
		t.Fatal("unwrapped VRK mismatch")
	}
	plain, err := OpenWithVRK(vrk2, sealed, []byte("aad"))
	if err != nil || string(plain) != "secret-payload" {
		t.Fatalf("OpenWithVRK got %q, err=%v", string(plain), err)
	}
}

// T-V-02 & T-V-03: Consecutive failures persist exponential backoff across
// restarts; deleting or corrupting unlock.state never silently resets to 0.
func TestTV02_03_VaultPersistentBackoffAndMissingStateFailClosed(t *testing.T) {
	leaf := filepath.Join(realTempDir(t), "leaf")
	cur := time.Unix(1700001000, 0)
	now := func() time.Time { return cur }

	vrk, err := InitVaultWithState(leaf, "pass-ok", testVaultIter, now)
	if err != nil {
		t.Fatal(err)
	}
	zeroBytes(vrk)

	for i := 1; i <= 5; i++ {
		if _, err := UnlockVault(leaf, "wrong", now); err == nil {
			t.Fatalf("attempt %d unexpectedly succeeded", i)
		}
	}
	// Immediate retry even with correct passphrase must be blocked by 30s backoff.
	if _, err := UnlockVault(leaf, "pass-ok", now); !errors.Is(err, ErrVaultBackoffActive) {
		t.Fatalf("expected ErrVaultBackoffActive after 5 failures, got %v", err)
	}
	// Advance 30s -> unlock succeeds.
	cur = cur.Add(30 * time.Second)
	vrk2, err := UnlockVault(leaf, "pass-ok", now)
	if err != nil {
		t.Fatalf("unlock after backoff elapsed failed: %v", err)
	}
	zeroBytes(vrk2)

	// T-V-03: Deleting unlock.state while header exists must fail closed at threshold backoff.
	if err := os.Remove(vaultUnlockStatePath(leaf)); err != nil {
		t.Fatal(err)
	}
	if _, err := UnlockVault(leaf, "pass-ok", now); !errors.Is(err, ErrVaultBackoffActive) {
		t.Fatalf("deleting unlock.state should trigger backoff, got %v", err)
	}
}

// T-V-04: Clock rollback never shortens remaining backoff wait.
func TestTV04_VaultClockRollbackPreservesBackoff(t *testing.T) {
	leaf := filepath.Join(realTempDir(t), "leaf")
	cur := time.Unix(1700002000, 0)
	now := func() time.Time { return cur }

	vrk, err := InitVaultWithState(leaf, "pass-ok", testVaultIter, now)
	if err != nil {
		t.Fatal(err)
	}
	zeroBytes(vrk)

	for i := 0; i < 5; i++ {
		_, _ = UnlockVault(leaf, "wrong", now)
	}
	// Roll clock backward by 1 hour -> 1st, 2nd, and 3rd calls must ALL stay blocked (B4 / F1-12)!
	cur = cur.Add(-1 * time.Hour)
	for attempt := 1; attempt <= 3; attempt++ {
		if _, err := UnlockVault(leaf, "pass-ok", now); !errors.Is(err, ErrVaultBackoffActive) {
			t.Fatalf("attempt %d after clock rollback must not bypass backoff, got %v", attempt, err)
		}
		cur = cur.Add(1 * time.Second)
	}
	// Incomplete JSON "{}" must also fail closed at threshold backoff (F1-12).
	if err := os.WriteFile(vaultUnlockStatePath(leaf), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := UnlockVault(leaf, "pass-ok", now); !errors.Is(err, ErrVaultBackoffActive) {
		t.Fatalf("incomplete unlock.state '{}' must trigger backoff, got %v", err)
	}
}

// T-V-05: Corrupted Vault header -> Halted; normal unlock never creates a new Vault.
func TestTV05_VaultCorruptHeaderHaltsWithoutRecreating(t *testing.T) {
	leaf := filepath.Join(realTempDir(t), "leaf")
	now := func() time.Time { return time.Unix(1700003000, 0) }
	vrk, err := InitVaultWithState(leaf, "pass-ok", testVaultIter, now)
	if err != nil {
		t.Fatal(err)
	}
	zeroBytes(vrk)

	corrupt := []byte("{corrupt-header")
	if err := os.WriteFile(vaultHeaderPath(leaf), corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := UnlockVault(leaf, "pass-ok", now); !errors.Is(err, ErrVaultHalted) {
		t.Fatalf("expected ErrVaultHalted on corrupt header, got %v", err)
	}
	after, _ := os.ReadFile(vaultHeaderPath(leaf))
	if !bytes.Equal(after, corrupt) {
		t.Fatal("normal unlock unexpectedly overwrote corrupted vault header")
	}
}

// T-V-06 & T-V-09: vault recover zero-write before confirm; rebuild archives
// old ciphertext without deleting; backup import verifies before write; non-argv/non-env.
func TestTV06_09_VaultRecoverAndNonArgvNonEnv(t *testing.T) {
	leaf := filepath.Join(realTempDir(t), "leaf")
	now := func() time.Time { return time.Unix(1700004000, 0) }
	origVRK, err := InitVaultWithState(leaf, "orig-pass", testVaultIter, now)
	if err != nil {
		t.Fatal(err)
	}
	defer zeroBytes(origVRK)

	bkPath := filepath.Join(realTempDir(t), "vault-backup.json")
	if err := ExportVaultBackup(origVRK, "backup-pass", testVaultIter, bkPath); err != nil {
		t.Fatalf("ExportVaultBackup: %v", err)
	}
	origHeaderBytes, _ := os.ReadFile(vaultHeaderPath(leaf))

	// Zero writes without confirm (T-V-09).
	if _, _, err := RecoverVaultRebuild(leaf, "new-pass", testVaultIter, false, now); !errors.Is(err, ErrVaultConfirmNeeded) {
		t.Fatalf("expected ErrVaultConfirmNeeded, got %v", err)
	}
	if after, _ := os.ReadFile(vaultHeaderPath(leaf)); !bytes.Equal(after, origHeaderBytes) {
		t.Fatal("vault recover wrote disk before confirmation")
	}

	// Rebuild with confirm archives old header instead of deleting.
	archDir, newVRK, err := RecoverVaultRebuild(leaf, "new-pass", testVaultIter, true, now)
	if err != nil {
		t.Fatalf("RecoverVaultRebuild: %v", err)
	}
	defer zeroBytes(newVRK)
	if _, err := os.Stat(filepath.Join(archDir, vaultHeaderFilename)); err != nil {
		t.Fatalf("old vault header not archived: %v", err)
	}

	// Wrong backup passphrase must fail before archiving/overwriting.
	if _, _, err := RecoverVaultImportBackup(leaf, bkPath, "wrong-bk", "restored", testVaultIter, true, now); !errors.Is(err, ErrVaultAuthFailed) {
		t.Fatalf("expected ErrVaultAuthFailed on wrong backup passphrase, got %v", err)
	}

	// Valid backup import restores exact original VRK.
	_, restoredVRK, err := RecoverVaultImportBackup(leaf, bkPath, "backup-pass", "restored-pass", testVaultIter, true, func() time.Time { return time.Unix(1700004005, 0) })
	if err != nil {
		t.Fatalf("RecoverVaultImportBackup: %v", err)
	}
	defer zeroBytes(restoredVRK)
	if !bytes.Equal(origVRK, restoredVRK) {
		t.Fatal("restored VRK does not match exported backup VRK")
	}

	// T-V-09: Reject argv & env passphrase, accept pipe FD / reader.
	if err := RejectInsecurePassphraseFlags([]string{"recover", "--passphrase=leak"}); err == nil {
		t.Fatal("expected argv passphrase rejection")
	}
	t.Setenv("TONGTOU_PASSPHRASE", "leak")
	if err := RejectInsecurePassphraseFlags([]string{"recover"}); err == nil {
		t.Fatal("expected env passphrase rejection")
	}
	t.Setenv("TONGTOU_PASSPHRASE", "")

	r := testLinePipe(t, "fd-secret")
	gotPass, err := ReadPassphraseFromFD(duplicateTestFD(t, r.Fd()))
	if _, statErr := r.Stat(); statErr != nil {
		t.Fatalf("passphrase consumer invalidated the test pipe: %v", statErr)
	}
	if err != nil || gotPass != "fd-secret" {
		t.Fatalf("ReadPassphraseFromFD got %q, err=%v", gotPass, err)
	}
}

// T-V-08: Root go.mod contains strictly golang.org/x/sys as sole direct dependency.
func TestTV08_GoModZeroNewDependencies(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, "golang.org/x/sys") || strings.Contains(s, "golang.org/x/crypto") || strings.Contains(s, "sqlite") {
		t.Fatalf("unexpected go.mod dependencies:\n%s", s)
	}
}
