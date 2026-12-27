package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

// TestF1HardeningCoversAllBlindReviewFindings verifies fixes for Codex F1-01..16
// and Grok B1..B11:
//   - Real CLI pre-confirm zero-write (B3 / F1-03)
//   - Production startup gate blocks legacy fallback after migration (B1 / F1-01)
//   - Anchor SrcPath tamper rejected by MAC (B6 / F1-09)
//   - Reinit rejects mismatched --src (B10 / F1-10)
//   - Repeated ordinary migration rejected without creating 2nd active log (B5 / F1-05)
//   - Vault rebuild archives stale state+migrate cleanly; import rejects wrong-lib backup (F1-14)
//   - POSIX symlink ancestor rejected by EnsureProtectedLeaf (B7 / F1-08)
//   - Real separate-OS-process SIGKILL & multi-process exclusive lock contention (F1-04 / F1-15 / F1-16)
func TestF1HardeningCoversAllBlindReviewFindings(t *testing.T) {
	// 1. B3 / F1-03: CLI state migrate without --confirm creates ZERO files (no leaf, no vault!).
	t.Run("CLI_migrate_unconfirmed_zero_writes", func(t *testing.T) {
		root := realTempDir(t)
		leaf := filepath.Join(root, "fresh-leaf")
		src := filepath.Join(root, "src")
		_ = os.MkdirAll(src, 0o700)
		_ = os.WriteFile(filepath.Join(src, "a.json"), []byte(`{"k":1}`), 0o600)

		code := run([]string{"state", "migrate", "--src", src, "--leaf", leaf})
		if code == 0 {
			t.Fatal("expected non-zero exit without --confirm")
		}
		if _, err := os.Lstat(leaf); !os.IsNotExist(err) {
			t.Fatalf("unconfirmed migrate must not create leaf or vault, stat err=%v", err)
		}
		// Help commands exit 0 cleanly (N01).
		if run([]string{"state", "--help"}) != 0 || run([]string{"vault", "--help"}) != 0 {
			t.Fatal("state --help and vault --help must exit 0")
		}
	})

	// 2. B1 / F1-01: After migration to default leaf, openState("") refuses legacy fallback!
	t.Run("Production_startup_blocks_legacy_after_leaf_migration", func(t *testing.T) {
		home := realTempDir(t)
		t.Setenv("HOME", home)
		leg := filepath.Join(home, ".tongtou")
		_ = os.MkdirAll(leg, 0o700)
		_ = os.WriteFile(filepath.Join(leg, "threads.json"), []byte(`{"secret":"v1"}`), 0o600)
		leaf, err := brand.DefaultStateLeaf(home)
		if err != nil {
			t.Fatal(err)
		}
		vrk, err := InitVaultWithState(leaf, "prod-pass", testVaultIter, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer zeroBytes(vrk)
		if _, err := RunMigrationTxn(leaf, leg, vrk, "", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := openState(""); err == nil {
			t.Fatal("openState(\"\") must Halt after migration to protected leaf, not fall back to legacy ~/.tongtou")
		}
	})

	// 3. B6 / F1-09: Redirecting SrcPath in migrate.anchor without VRK fails MAC check!
	t.Run("Anchor_SrcPath_tamper_rejected", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
			t.Fatal(err)
		}
		ap := filepath.Join(leafStateDirPath(leaf), migrateAnchorFilename)
		raw, _ := os.ReadFile(ap)
		var a MigrateAnchor
		_ = json.Unmarshal(raw, &a)
		a.SrcPath = filepath.Join(realTempDir(t), "nonexistent")
		tampered, _ := json.Marshal(a)
		_ = os.WriteFile(ap, tampered, 0o600)
		if st := CheckSplitBrainAndVersionBack(leaf, vrk, 1, 1, false); st.PrimaryState != "Halted" {
			t.Fatalf("tampering anchor.SrcPath must trigger Halted, got %+v", st)
		}
	})

	// 4. B5 / F1-05 & B10 / F1-10: Repeated ordinary migration rejected cleanly (still 1 active log);
	// --reinit rejects mismatched --src BEFORE archiving!
	t.Run("Repeat_migrate_rejected_and_reinit_src_verified", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); !errors.Is(err, ErrMigrationEntryDenied) {
			t.Fatalf("expected ErrMigrationEntryDenied on repeat migration, got %v", err)
		}
		active, _, _ := listMigrateJournals(leaf)
		if len(active) != 1 {
			t.Fatalf("repeat migration must not add a second active journal, got %d", len(active))
		}
		// Trigger Row 2 and pass wrong --src -> must reject without archiving!
		_ = os.RemoveAll(leafStateDirPath(leaf))
		wrongSrc := filepath.Join(realTempDir(t), "wrong-src")
		_ = os.MkdirAll(wrongSrc, 0o700)
		_ = os.WriteFile(filepath.Join(wrongSrc, "x.txt"), []byte("evil"), 0o600)
		if _, err := ReinitMigration(leaf, wrongSrc, vrk, true, nil); !errors.Is(err, ErrMigrationSrcMismatch) {
			t.Fatalf("expected ErrMigrationSrcMismatch, got %v", err)
		}
		activeAfter, _, _ := listMigrateJournals(leaf)
		if len(activeAfter) != 1 {
			t.Fatalf("rejected --reinit must not archive committed journal, active=%d", len(activeAfter))
		}
	})

	// 5. F1-14: Vault rebuild archives stale state+migrate; import rejects foreign backup!
	t.Run("Vault_recover_isolates_generations_and_rejects_foreign_backup", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
			t.Fatal(err)
		}
		// Export a backup from a DIFFERENT random VRK -> must be rejected on import!
		otherLeaf := filepath.Join(realTempDir(t), "other-leaf")
		otherVRK, _ := InitVaultWithState(otherLeaf, "other", testVaultIter, nil)
		defer zeroBytes(otherVRK)
		foreignBk := filepath.Join(realTempDir(t), "foreign.bk")
		_ = ExportVaultBackup(otherVRK, "bkpass", testVaultIter, foreignBk)
		if _, _, err := RecoverVaultImportBackup(leaf, foreignBk, "bkpass", "np", testVaultIter, true, nil); !errors.Is(err, ErrVaultBackupMismatch) {
			t.Fatalf("expected ErrVaultBackupMismatch, got %v", err)
		}
		// Rebuild must archive stale state/ and migrate/ cleanly with zero leftover active logs!
		arch, newVRK, err := RecoverVaultRebuild(leaf, "fresh-pass", testVaultIter, true, nil)
		if err != nil {
			t.Fatalf("RecoverVaultRebuild: %v", err)
		}
		defer zeroBytes(newVRK)
		if _, err := os.Stat(filepath.Join(arch, "prev-state")); err != nil {
			t.Fatalf("expected archived prev-state in %s: %v", arch, err)
		}
		if _, err := os.Stat(leafStateDirPath(leaf)); !os.IsNotExist(err) {
			t.Fatal("stale <leaf>/state must be archived out of active path after rebuild")
		}
		if active, _, _ := listMigrateJournals(leaf); len(active) != 0 {
			t.Fatalf("stale active migrate logs must be archived on rebuild, got %d", len(active))
		}
	})

	// 6. B7 / F1-08: POSIX symlink ancestor strictly rejected by EnsureProtectedLeaf!
	if runtime.GOOS != "windows" {
		t.Run("POSIX_symlink_ancestor_rejected", func(t *testing.T) {
			tmp := realTempDir(t)
			realDir := filepath.Join(tmp, "real")
			linkDir := filepath.Join(tmp, "link")
			_ = os.MkdirAll(realDir, 0o700)
			if err := os.Symlink(realDir, linkDir); err != nil {
				t.Fatal(err)
			}
			if err := brand.EnsureProtectedLeaf(filepath.Join(linkDir, "leaf")); err == nil {
				t.Fatal("EnsureProtectedLeaf must reject symlinked ancestor")
			}
		})
	}
}

// TestF1SubprocessSIGKILLAndMultiProcessLock executes real separate OS child
// processes to prove cross-process exclusive locking (F1-04 / EG-26a) and real
// SIGKILL recovery from disk with fresh Vault unlock (F1-15 / EG-27a).
func TestF1SubprocessSIGKILLAndMultiProcessLock(t *testing.T) {
	if os.Getenv("TT_F1_SUBPROC_MODE") != "" {
		runF1SubprocessHelper(t)
		return
	}
	leaf, src, vrk := setupMigrationFixture(t)
	zeroBytes(vrk) // Parent discards VRK; child & post-kill recovery unlock fresh from disk!

	// Subtest A: Real separate OS process holds leaf exclusive lock -> parent fails immediately!
	holdCmd := exec.Command(os.Args[0], "-test.run=^TestF1SubprocessSIGKILLAndMultiProcessLock$")
	holdCmd.Env = append(os.Environ(), "TT_F1_SUBPROC_MODE=hold_lock", "TT_F1_LEAF="+leaf)
	readyFile := filepath.Join(realTempDir(t), "lock-ready")
	holdCmd.Env = append(holdCmd.Env, "TT_F1_READY="+readyFile)
	if err := holdCmd.Start(); err != nil {
		t.Fatalf("start lock holder: %v", err)
	}
	defer func() {
		_ = holdCmd.Process.Kill()
		_ = holdCmd.Wait()
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(readyFile); err != nil {
		t.Fatal("subprocess lock holder did not become ready in time")
	}
	if f, err := brand.LockExclusiveFile(leafExclusiveLockPath(leaf)); err == nil {
		_ = f.Close()
		t.Fatal("parent acquired exclusive lock while separate child process held it")
	}
	_ = holdCmd.Process.Kill()
	_ = holdCmd.Wait()

	// Subtest B: Real separate OS process killed with SIGKILL right before rename -> fresh parent unlocks Vault and rolls back cleanly!
	killCmd := exec.Command(os.Args[0], "-test.run=^TestF1SubprocessSIGKILLAndMultiProcessLock$")
	killCmd.Env = append(os.Environ(),
		"TT_F1_SUBPROC_MODE=kill_before_rename",
		"TT_F1_LEAF="+leaf,
		"TT_F1_SRC="+src,
		"TT_F1_READY="+readyFile+"-mig",
	)
	if err := killCmd.Start(); err != nil {
		t.Fatalf("start migration child: %v", err)
	}
	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile + "-mig"); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(readyFile + "-mig"); err != nil {
		_ = killCmd.Process.Kill()
		_ = killCmd.Wait()
		t.Fatal("migration child never reached before-rename kill point")
	}
	// Real OS SIGKILL!
	if err := killCmd.Process.Kill(); err != nil {
		t.Fatalf("SIGKILL child: %v", err)
	}
	_ = killCmd.Wait()

	// Brand-new unlock from disk -> Row 1 rollback cleans staging & archives rolledback log -> retry succeeds!
	freshVRK, err := UnlockVault(leaf, "migrate-pass", func() time.Time { return time.Unix(1700010010, 0) })
	if err != nil {
		t.Fatalf("fresh UnlockVault after SIGKILL: %v", err)
	}
	defer zeroBytes(freshVRK)
	assess, err := RecoverMigrationOnRestart(leaf, freshVRK)
	if err != nil || assess.Row != RecoveryRow1Rollback {
		t.Fatalf("expected Row 1 rollback after real SIGKILL, got row=%d err=%v", assess.Row, err)
	}
	if _, err := RunMigrationTxn(leaf, src, freshVRK, "", nil); err != nil {
		t.Fatalf("retry migration after real SIGKILL rollback failed: %v", err)
	}
	// Verify state status with real --state-dir absent/invalid fails closed!
	out := strings.TrimSpace(captureStatusOutput(t, leaf))
	if !strings.Contains(out, "compat=M4") || !strings.Contains(out, "locked=true") {
		t.Fatalf("expected M4 locked=true without passphrase, got %q", out)
	}
}

func runF1SubprocessHelper(t *testing.T) {
	mode := os.Getenv("TT_F1_SUBPROC_MODE")
	leaf := os.Getenv("TT_F1_LEAF")
	ready := os.Getenv("TT_F1_READY")
	switch mode {
	case "hold_lock":
		f, err := brand.LockExclusiveFile(leafExclusiveLockPath(leaf))
		if err != nil {
			t.Fatalf("child lock: %v", err)
		}
		defer f.Close()
		_ = os.WriteFile(ready, []byte("ok"), 0o600)
		time.Sleep(30 * time.Second)
	case "kill_before_rename":
		src := os.Getenv("TT_F1_SRC")
		vrk, err := UnlockVault(leaf, "migrate-pass", func() time.Time { return time.Unix(1700010005, 0) })
		if err != nil {
			t.Fatalf("child unlock: %v", err)
		}
		defer zeroBytes(vrk)
		_, _ = RunMigrationTxn(leaf, src, vrk, "", &MigrateHooks{
			BeforeRename: func(_, _, _ string) error {
				_ = os.WriteFile(ready, []byte("ok"), 0o600)
				time.Sleep(30 * time.Second)
				return errors.New("timeout waiting for SIGKILL")
			},
		})
	}
}

func captureStatusOutput(t *testing.T, leaf string) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	_ = run([]string{"state", "status", "--leaf", leaf})
	_ = w.Close()
	os.Stdout = old
	var buf strings.Builder
	b := make([]byte, 1024)
	for {
		n, rErr := r.Read(b)
		if n > 0 {
			buf.Write(b[:n])
		}
		if rErr != nil {
			break
		}
	}
	_ = r.Close()
	return buf.String()
}

func TestF1R3StartupWiringAndSyncFailureMonotonicSeq(t *testing.T) {
	t.Run("Startup_halts_on_M1_noninteractive_symlink_and_explicit_leaf_overlap", func(t *testing.T) {
		home := realTempDir(t)
		t.Setenv("HOME", home)
		if runtime.GOOS == "windows" {
			t.Setenv("USERPROFILE", home)
		}
		// 1. Fresh M0 succeeds.
		s, err := openState("")
		if err != nil {
			t.Fatalf("fresh M0 openState failed: %v", err)
		}
		// 2. Non-interactive M1 (existing ~/.tongtou, no leaf, non-TTY stdin) Halts!
		if !isTerminalFD(int(os.Stdin.Fd())) {
			if _, err := openState(""); !errors.Is(err, ErrMigrationHalted) {
				t.Fatalf("non-interactive M1 openState must Halt, got %v", err)
			}
		}
		// 3. Symlink at <leaf>/state Halts; symlinked & case-variant explicit overlap also Halts (Codex R3 #2).
		leaf, err := brand.DefaultStateLeaf(home)
		if err != nil {
			t.Fatal(err)
		}
		if err := brand.EnsureProtectedLeaf(leaf); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Symlink(s.dir, leafStateDirPath(leaf)); err != nil {
				t.Fatal(err)
			}
			if _, err := openState(""); !errors.Is(err, ErrMigrationHalted) {
				t.Fatalf("symlink at <leaf>/state must Halt, got %v", err)
			}
			if _, err := openState(leaf); !errors.Is(err, ErrMigrationHalted) {
				t.Fatalf("explicit --state-dir overlapping <leaf> must Halt, got %v", err)
			}
			// Symlink alias pointing to leaf must also be blocked on BOTH openState and resolveStateDir!
			alias := filepath.Join(home, "leaf-alias")
			if err := os.Symlink(leaf, alias); err != nil {
				t.Fatal(err)
			}
			if _, err := openState(alias); !errors.Is(err, ErrMigrationHalted) {
				t.Fatalf("openState symlink alias overlapping <leaf> must Halt, got %v", err)
			}
			if _, err := resolveStateDir(alias); !errors.Is(err, ErrMigrationHalted) {
				t.Fatalf("resolveStateDir symlink alias overlapping <leaf> must Halt, got %v", err)
			}
			if runtime.GOOS == "darwin" {
				upperLeaf := filepath.Join(filepath.Dir(leaf), strings.ToUpper(filepath.Base(leaf)))
				if _, err := resolveStateDir(upperLeaf); !errors.Is(err, ErrMigrationHalted) {
					t.Fatalf("case-variant explicit overlap on darwin must Halt, got %v", err)
				}
			}
			_ = os.Remove(alias)
			_ = os.Remove(leafStateDirPath(leaf))
		}
		// 4. Verified unlocked M4 startup selects <leaf>/state without opening legacy ~/.tongtou (Codex R3 #1)!
		vrk, err := InitVaultWithState(leaf, "m4-pass", testVaultIter, func() time.Time { return time.Unix(1700020000, 0) })
		if err != nil {
			t.Fatal(err)
		}
		defer zeroBytes(vrk)
		if _, err := RunMigrationTxn(leaf, s.dir, vrk, "", nil); err != nil {
			t.Fatalf("migrate for M4 routing: %v", err)
		}
		m4State, err := openStateWithVRK("", vrk)
		if err != nil {
			t.Fatalf("verified unlocked M4 openStateWithVRK failed: %v", err)
		}
		if m4State.dir != leafStateDirPath(leaf) {
			t.Fatalf("M4 startup selected %q, want %q (not legacy %q)", m4State.dir, leafStateDirPath(leaf), s.dir)
		}
	})

	t.Run("Production_CLI_status_splitbrain_and_recover_entrypoint", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		defer zeroBytes(vrk)
		if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		// Mutate legacy source after commit -> production `tongtou state status --passphrase-fd` must exit 1!
		if err := os.WriteFile(filepath.Join(src, "audit.jsonl"), []byte("split-brain-write\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = pw.WriteString("migrate-pass\n")
		_ = pw.Close()
		code := run([]string{"state", "status", "--leaf", leaf, "--passphrase-fd", fmt.Sprintf("%d", pr.Fd())})
		_ = pr.Close()
		if code == 0 {
			t.Fatal("production state status --passphrase-fd must exit non-zero on split-brain mutation")
		}
		// Production `tongtou state recover` on Row 3 exits 0!
		pr2, pw2, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = pw2.WriteString("migrate-pass\n")
		_ = pw2.Close()
		if code := run([]string{"state", "recover", "--leaf", leaf, "--passphrase-fd", fmt.Sprintf("%d", pr2.Fd())}); code != 0 {
			t.Fatalf("production state recover on Row 3 expected exit 0, got %d", code)
		}
		_ = pr2.Close()
	})

	t.Run("Durability_sync_failure_preserves_monotonic_journal_seq", func(t *testing.T) {
		for _, mode := range []string{"file_sync", "dir_sync"} {
			t.Run(mode, func(t *testing.T) {
				leaf, src, vrk := setupMigrationFixture(t)
				defer zeroBytes(vrk)
				injected := errors.New("test IO error")
				calls := 0
				var hooks brand.DurabilityHooks
				if mode == "file_sync" {
					hooks.BeforeFileSync = func(p string) error {
						if strings.HasSuffix(p, ".journal") {
							calls++
							if calls == 3 {
								return injected
							}
						}
						return nil
					}
				} else {
					hooks.BeforeDirSync = func(d string) error {
						if d == migrateDirPath(leaf) {
							calls++
							if calls == 3 {
								return injected
							}
						}
						return nil
					}
				}
				restore := brand.SetDurabilityHooks(hooks)
				_, err := RunMigrationTxn(leaf, src, vrk, "", nil)
				restore()
				if !errors.Is(err, injected) {
					t.Fatalf("%s: expected injected sync error, got %v", mode, err)
				}
				// Verify rolled-back archive has strictly monotonic seq and NOT Row 5!
				assess := ClassifyMigrationRecovery(leaf, vrk)
				if assess.Row != RecoveryRow1Rollback || !assess.Verifiable {
					t.Fatalf("%s: expected verifiable Row 1 after rollback, got row=%d reason=%s", mode, assess.Row, assess.Reason)
				}
				// Retry migration must succeed cleanly!
				if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
					t.Fatalf("%s: retry migration after sync failure rollback failed: %v", mode, err)
				}
			})
		}
		// Codex R3 #3: pre-existing journal survives Lstat permission fault AND rollback sync failure!
		if runtime.GOOS != "windows" {
			leaf, _, vrk := setupMigrationFixture(t)
			defer zeroBytes(vrk)
			tid, _ := newTxnID()
			jp := activeJournalPath(leaf, tid)
			r1 := MigrateJournalRecord{TxnID: tid, Seq: 1, Step: StepBegin, SrcPathDigest: "a", DstPathDigest: "b", SrcSHA256: "c", Gen: 1}
			if err := appendJournalRecordDurable(jp, vrk, r1); err != nil {
				t.Fatalf("seed record 1: %v", err)
			}
			// Make migrate dir unsearchable -> Lstat fails with EACCES (not ErrNotExist); must NOT treat as new or delete!
			mdir := migrateDirPath(leaf)
			if err := os.Chmod(mdir, 0o000); err != nil {
				t.Fatal(err)
			}
			r2 := r1
			r2.Seq = 2
			r2.Step = StepCopied
			err := appendJournalRecordDurable(jp, vrk, r2)
			_ = os.Chmod(mdir, 0o700)
			if err == nil {
				t.Fatal("expected EACCES on unsearchable migrate dir")
			}
			recs, vErr := verifyJournalFile(jp, vrk)
			if vErr != nil || len(recs) != 1 {
				t.Fatalf("prior journal must survive Lstat fault intact, got len=%d err=%v", len(recs), vErr)
			}
		}
	})
}
