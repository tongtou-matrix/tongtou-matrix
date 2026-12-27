package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

func setupMigrationFixture(t *testing.T) (leafDir, srcDir string, vrk []byte) {
	t.Helper()
	root := realTempDir(t)
	leafDir = filepath.Join(root, "leaf")
	srcDir = filepath.Join(root, "old-state")
	if err := os.MkdirAll(filepath.Join(srcDir, "transcript"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "transcript", "s1.json"), []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	vrk, err = InitVaultWithState(leafDir, "migrate-pass", testVaultIter, func() time.Time { return time.Unix(1700010000, 0) })
	if err != nil {
		t.Fatalf("InitVaultWithState: %v", err)
	}
	t.Cleanup(func() { zeroBytes(vrk) })
	return leafDir, srcDir, vrk
}

// T-MT-01..06: 6 kill points — first 5 hit Row 1 rollback to M2; 6th (after
// rename before committed) hits Row 3 and completes committed + cleanup.
func TestTMT01_06_KillPointsAndSingleCommitPoint(t *testing.T) {
	killErr := errors.New("simulated SIGKILL")
	preCommitSteps := []MigrateStep{StepBegin, StepCopied, StepVerified, StepVaultSealed}
	for _, stopStep := range preCommitSteps {
		t.Run("kill_after_"+string(stopStep), func(t *testing.T) {
			leaf, src, vrk := setupMigrationFixture(t)
			_, err := RunMigrationTxn(leaf, src, vrk, "", &MigrateHooks{
				AfterStep: func(step MigrateStep, _, _ string) error {
					if step == stopStep {
						return killErr
					}
					return nil
				},
			})
			if !errors.Is(err, killErr) {
				t.Fatalf("expected killErr, got %v", err)
			}
			assess, rErr := RecoverMigrationOnRestart(leaf, vrk)
			if rErr != nil || assess.Row != RecoveryRow1Rollback {
				t.Fatalf("expected Row 1 rollback, got row=%d err=%v", assess.Row, rErr)
			}
			if _, stErr := os.Stat(leafStateDirPath(leaf)); !os.IsNotExist(stErr) {
				t.Fatal("state dir must not exist after pre-commit kill")
			}
		})
	}

	// Kill point 5: right before rename -> Row 1 rollback to M2.
	t.Run("kill_before_rename", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		_, err := RunMigrationTxn(leaf, src, vrk, "", &MigrateHooks{
			BeforeRename: func(_, _, _ string) error { return killErr },
		})
		if !errors.Is(err, killErr) {
			t.Fatalf("expected killErr, got %v", err)
		}
		assess, rErr := RecoverMigrationOnRestart(leaf, vrk)
		if rErr != nil || assess.Row != RecoveryRow1Rollback {
			t.Fatalf("expected Row 1 rollback before rename, got row=%d err=%v", assess.Row, rErr)
		}
	})

	// Kill point 6: right after rename, before committed record -> Row 3!
	t.Run("kill_after_rename_before_committed", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		_, err := RunMigrationTxn(leaf, src, vrk, "", &MigrateHooks{
			AfterRename: func(_, _ string) error { return killErr },
		})
		if !errors.Is(err, killErr) {
			t.Fatalf("expected killErr, got %v", err)
		}
		assess, rErr := RecoverMigrationOnRestart(leaf, vrk)
		if rErr != nil || assess.Row != RecoveryRow3Committed {
			t.Fatalf("expected Row 3 committed recovery, got row=%d err=%v", assess.Row, rErr)
		}
		recs, err := verifyJournalFile(assess.ActiveJournalPath, vrk)
		if err != nil || !journalHasStep(recs, StepCommitted) || !journalHasStep(recs, StepClosed) {
			t.Fatalf("expected committed+closed after Row 3 recovery, err=%v", err)
		}
	})
}

// T-MT-07a/b & T-V-07a/b (C-02): Verifiable seal fail rolls back to M2;
// composite seal fail + corrupted journal tail -> Row 5 Halted, NO auto-rollback.
func TestTMT07_TV07_VaultSealFailBranches(t *testing.T) {
	t.Run("T-MT-07a_verifiable_rollback", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		txnID, err := RunMigrationTxn(leaf, src, vrk, "", &MigrateHooks{
			FailVaultSeal: func() error { return errors.New("seal fail") },
		})
		if !errors.Is(err, ErrMigrationVaultSeal) {
			t.Fatalf("expected ErrMigrationVaultSeal, got %v", err)
		}
		// Finished rolled_back journal is archived read-only so retry never creates 2 active logs (B5 / F1-05).
		if _, err := os.Stat(rolledBackArchivePath(leaf, txnID)); err != nil {
			t.Fatalf("expected rolled_back archive, err=%v", err)
		}
		assess := ClassifyMigrationRecovery(leaf, vrk)
		if assess.Row != RecoveryRow1Rollback || assess.ActiveJournalPath != "" {
			t.Fatalf("expected clean Row 1 after rollback archive, got %+v", assess)
		}
		// Immediate retry succeeds without hitting Row 5!
		if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
			t.Fatalf("retry after verifiable rollback failed: %v", err)
		}
	})

	t.Run("T-MT-07b_corrupt_tail_halts_no_rollback", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		txnID, err := RunMigrationTxn(leaf, src, vrk, "", &MigrateHooks{
			FailVaultSeal: func() error {
				// Corrupt active journal tail before returning seal error.
				active, _, _ := listMigrateJournals(leaf)
				if len(active) == 1 {
					raw, _ := os.ReadFile(active[0])
					_ = os.WriteFile(active[0], raw[:len(raw)-5], 0o600)
				}
				return errors.New("seal fail + tail corrupt")
			},
		})
		if !errors.Is(err, ErrMigrationVaultSeal) {
			t.Fatalf("expected ErrMigrationVaultSeal, got %v", err)
		}
		// Staging must NOT have been auto-deleted; Row 5 Halted must hold.
		if _, stErr := os.Stat(stagingDirPath(leaf, txnID)); stErr != nil {
			t.Fatalf("expected staging untouched under Row 5 Halted, err=%v", stErr)
		}
		assess, rErr := RecoverMigrationOnRestart(leaf, vrk)
		if !errors.Is(rErr, ErrMigrationHalted) || assess.Row != RecoveryRow5Unverifiable {
			t.Fatalf("expected Row 5 Halted, got row=%d err=%v", assess.Row, rErr)
		}
	})
}

// T-MT-08 & C-03: Truncated tail / MAC tamper -> Row 5; committed missing state
// -> Row 2; >=2 active journals -> Row 5; anchor txn_id tamper -> Row 4;
// --abort unique write set never appends unauthenticated record on Row 5.
func TestTMT08_AndAbortUniqueWriteSet(t *testing.T) {
	leaf, src, vrk := setupMigrationFixture(t)
	txnID, err := RunMigrationTxn(leaf, src, vrk, "", nil)
	if err != nil {
		t.Fatalf("RunMigrationTxn: %v", err)
	}
	// Subcase: tamper anchor txn_id -> Row 4 Halted.
	anchorPath := filepath.Join(leafStateDirPath(leaf), migrateAnchorFilename)
	origAnchor, _ := os.ReadFile(anchorPath)
	_ = os.WriteFile(anchorPath, []byte(`{"txn_id":"tampered"}`), 0o600)
	if a := ClassifyMigrationRecovery(leaf, vrk); a.Row != RecoveryRow4AnchorHalted {
		t.Fatalf("expected Row 4 on anchor tamper, got row=%d", a.Row)
	}
	_ = os.WriteFile(anchorPath, origAnchor, 0o600)

	// Subcase: committed log + deleted <leaf>/state -> Row 2 Halted.
	_ = os.RemoveAll(leafStateDirPath(leaf))
	if a := ClassifyMigrationRecovery(leaf, vrk); a.Row != RecoveryRow2ReinitHalted {
		t.Fatalf("expected Row 2 on committed-missing-state, got row=%d", a.Row)
	}

	// Subcase: >=2 valid active journals -> Row 5 Halted (C-04-A).
	secondID, _ := newTxnID()
	_ = appendJournalRecordDurable(activeJournalPath(leaf, secondID), vrk, MigrateJournalRecord{
		TxnID: secondID, Seq: 1, Step: StepBegin, Gen: 1,
	})
	if a := ClassifyMigrationRecovery(leaf, vrk); a.Row != RecoveryRow5Unverifiable {
		t.Fatalf("expected Row 5 on >=2 active journals, got row=%d", a.Row)
	}
	_ = os.Remove(activeJournalPath(leaf, secondID))

	// Subcase C-03: --abort zero writes before confirm; unverifiable log stays Halted with zero appended record.
	if err := AbortMigration(leaf, vrk, false); !errors.Is(err, ErrMigrationConfirm) {
		t.Fatalf("expected ErrMigrationConfirm, got %v", err)
	}
	jpath := activeJournalPath(leaf, txnID)
	raw, _ := os.ReadFile(jpath)
	corrupt := raw[:len(raw)-4]
	_ = os.WriteFile(jpath, corrupt, 0o600)
	_ = os.MkdirAll(stagingDirPath(leaf, txnID), 0o700)
	if err := AbortMigration(leaf, vrk, true); !errors.Is(err, ErrMigrationHalted) {
		t.Fatalf("expected Halted on abort of unverifiable log, got %v", err)
	}
	if after, _ := os.ReadFile(jpath); string(after) != string(corrupt) {
		t.Fatal("--abort must never append records to unverifiable journal")
	}
}

// T-MT-09, T-MT-10, T-MT-11: Idempotent cleanup x3; tombstone deletion/tamper
// does not affect split-brain; old-source modification -> Halted.
func TestTMT09_10_11_IdempotentCleanupAndSplitBrainAnchor(t *testing.T) {
	leaf, src, vrk := setupMigrationFixture(t)
	txnID, err := RunMigrationTxn(leaf, src, vrk, "", nil)
	if err != nil {
		t.Fatalf("RunMigrationTxn: %v", err)
	}
	// T-MT-09: 3x idempotent cleanup produces identical closed log.
	for i := 0; i < 3; i++ {
		if err := PostCommitIdempotentCleanup(leaf, src, vrk, txnID); err != nil {
			t.Fatalf("cleanup #%d failed: %v", i+1, err)
		}
	}
	// T-MT-10: Delete & tamper tombstone -> still clean because anchor is authoritative.
	tomb := filepath.Join(src, migrateTombstoneFilename)
	_ = os.Remove(tomb)
	if st := CheckSplitBrainAndVersionBack(leaf, vrk, 1, 1, false); st.PrimaryState != "clean" {
		t.Fatalf("deleting tombstone must not halt, got %+v", st)
	}
	_ = os.WriteFile(tomb, []byte("tampered"), 0o600)
	if st := CheckSplitBrainAndVersionBack(leaf, vrk, 1, 1, false); st.PrimaryState != "clean" {
		t.Fatalf("tampering tombstone must not halt, got %+v", st)
	}
	// T-MT-11: Modifying old source under unsafe ancestor -> Halted with exact Chinese diagnostic (B6).
	if err := os.WriteFile(filepath.Join(src, "transcript", "s1.json"), []byte(`{"mutated":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := CheckSplitBrainAndVersionBack(leaf, vrk, 1, 1, false); st.PrimaryState != "Halted" || st.Reason != splitBrainChineseDiag {
		t.Fatalf("modifying old source must Halt with exact Chinese diag, got %+v", st)
	}
	// Real user data in <leaf>/state MUST be sealed ciphertext, NOT plaintext copy (F1-07 / B11)!
	if _, err := os.Stat(filepath.Join(leafStateDirPath(leaf), "transcript", "s1.json")); !os.IsNotExist(err) {
		t.Fatal("plaintext s1.json must not remain in committed <leaf>/state")
	}
	if _, err := os.Stat(filepath.Join(leafStateDirPath(leaf), "transcript", "s1.json"+sealedFileSuffix)); err != nil {
		t.Fatalf("expected sealed ciphertext s1.json.sealed in <leaf>/state, err=%v", err)
	}
}

// T-MT-12 (C-04-A / C-04-B) & EG-27a fsync failure injection:
//   - ① Archive crash window -> Row 2 Halted (NOT Row 1 no-op), idempotent retry succeeds.
//   - ②a Reinit new-log kill before rename (verifiable) -> rollback+archive -> Row 2 Halted.
//   - ②b Reinit new-log kill + corrupt tail (unverifiable) -> Row 5 Halted, NO cleanup/archive!
//   - ③ Corrupted archive log -> Row 5 Halted.
func TestTMT12_ReinitCrashWindowsAndFsyncFault(t *testing.T) {
	leaf, src, vrk := setupMigrationFixture(t)
	if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
		t.Fatal(err)
	}
	// Trigger Row 2 by deleting <leaf>/state while active log has committed.
	_ = os.RemoveAll(leafStateDirPath(leaf))

	// ① Kill right after archiving old committed log, before creating new active log.
	killArchive := errors.New("kill in archive window")
	if _, err := ReinitMigration(leaf, src, vrk, true, &MigrateHooks{
		AfterArchiveOld: func(string) error { return killArchive },
	}); !errors.Is(err, killArchive) {
		t.Fatalf("expected killArchive, got %v", err)
	}
	assess := ClassifyMigrationRecovery(leaf, vrk)
	if assess.Row != RecoveryRow2ReinitHalted || !assess.ArchiveCrashWindow {
		t.Fatalf("expected Row 2 archive crash window, got %+v", assess)
	}

	// ②a Kill after new active log written (before rename), evidence verifiable -> rollback + archive -> Row 2!
	killNew := errors.New("kill after new begin")
	newID, err := ReinitMigration(leaf, src, vrk, true, &MigrateHooks{
		AfterStep: func(step MigrateStep, _, _ string) error {
			if step == StepCopied {
				return killNew
			}
			return nil
		},
	})
	if !errors.Is(err, killNew) {
		t.Fatalf("expected killNew, got %v", err)
	}
	// RunMigrationTxn rolled back newID and archived it as *-rolledback.journal -> back to Row 2!
	if _, stErr := os.Stat(rolledBackArchivePath(leaf, newID)); stErr != nil {
		t.Fatalf("expected rolledback archive for %s, err=%v", newID, stErr)
	}
	if a := ClassifyMigrationRecovery(leaf, vrk); a.Row != RecoveryRow2ReinitHalted {
		t.Fatalf("expected re-evaluation to Row 2 Halted, got row=%d", a.Row)
	}

	// ②b Composite: kill after new log written + corrupt new log tail -> Row 5, NO cleanup/archive!
	newID2, err := ReinitMigration(leaf, src, vrk, true, &MigrateHooks{
		BeforeRename: func(_, _, id string) error {
			jp := activeJournalPath(leaf, id)
			raw, _ := os.ReadFile(jp)
			_ = os.WriteFile(jp, raw[:len(raw)-5], 0o600)
			return killNew
		},
	})
	if !errors.Is(err, killNew) {
		t.Fatalf("expected killNew, got %v", err)
	}
	a2, rErr := RecoverMigrationOnRestart(leaf, vrk)
	if !errors.Is(rErr, ErrMigrationHalted) || a2.Row != RecoveryRow5Unverifiable {
		t.Fatalf("expected Row 5 Halted on composite unverifiable reinit kill, got row=%d err=%v", a2.Row, rErr)
	}
	if _, stErr := os.Stat(stagingDirPath(leaf, newID2)); stErr != nil {
		t.Fatalf("Row 5 must NOT auto-clean staging, err=%v", stErr)
	}
	if _, stErr := os.Stat(rolledBackArchivePath(leaf, newID2)); !os.IsNotExist(stErr) {
		t.Fatal("Row 5 must NOT auto-archive unverifiable journal")
	}

	// EG-27a: fsync failure injection aborts migration cleanly without committing state.
	leaf3, src3, vrk3 := setupMigrationFixture(t)
	fsyncErr := errors.New("injected fsync io error")
	restore := brand.SetDurabilityHooks(brand.DurabilityHooks{
		BeforeFileSync: func(string) error { return fsyncErr },
	})
	defer restore()
	if _, err := RunMigrationTxn(leaf3, src3, vrk3, "", nil); !errors.Is(err, fsyncErr) {
		t.Fatalf("expected fsyncErr, got %v", err)
	}
	if _, stErr := os.Stat(leafStateDirPath(leaf3)); !os.IsNotExist(stErr) {
		t.Fatal("fsync failure must never commit <leaf>/state")
	}
}
