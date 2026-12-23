package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

const splitBrainChineseDiag = "检测到迁移后旧数据被改写，已暂停，请勿同时运行新旧版本"

// PostCommitIdempotentCleanup executes ONLY the 3 allowed idempotent actions
// after committed (Plan V3.6 §2.4, T-MT-09).
func PostCommitIdempotentCleanup(leafDir, srcDir string, vrk []byte, txnID string) error {
	if srcDir != "" {
		tomb := filepath.Join(srcDir, migrateTombstoneFilename)
		// Best-effort read-only hint: never overwrite a symlink or directory (F1-09).
		if info, err := os.Lstat(tomb); errors.Is(err, os.ErrNotExist) || (err == nil && info.Mode().IsRegular()) {
			content := fmt.Sprintf("migrated_txn=%s\nreadonly_hint=true\n", txnID)
			_ = os.WriteFile(tomb, []byte(content), 0o444)
		}
	}
	if err := os.RemoveAll(stagingDirPath(leafDir, txnID)); err != nil {
		return err
	}
	jpath := activeJournalPath(leafDir, txnID)
	recs, err := verifyJournalFile(jpath, vrk)
	if err != nil {
		return err
	}
	if !journalHasStep(recs, StepClosed) {
		last := recs[len(recs)-1]
		last.Seq++
		last.Step = StepClosed
		last.MAC = ""
		if err := appendJournalRecordDurable(jpath, vrk, last); err != nil {
			return err
		}
	}
	return nil
}

// ClassifyMigrationRecovery implements the exact 5-row mutually exclusive and
// exhaustive restart recovery table (Plan V3.6 §2.4a, F1-06 / C-04-A / C-04-B).
func ClassifyMigrationRecovery(leafDir string, vrk []byte) RecoveryAssessment {
	var out RecoveryAssessment
	stInfo, stErr := os.Lstat(leafStateDirPath(leafDir))
	if stErr == nil {
		if !stInfo.IsDir() || stInfo.Mode()&os.ModeSymlink != 0 {
			out.Row = RecoveryRow5Unverifiable
			out.Reason = "leaf state entry is not a real directory"
			return out
		}
		out.StateExists = true
	} else if !errors.Is(stErr, os.ErrNotExist) {
		// Unknown S (I/O or permission error) MUST fail closed to Row 5 (F1-06).
		out.Row = RecoveryRow5Unverifiable
		out.Reason = fmt.Sprintf("cannot inspect leaf state dir: %v", stErr)
		return out
	}

	if len(vrk) != vaultKeyBytes {
		out.Row = RecoveryRow5Unverifiable
		out.Reason = "vault not unlocked (VRK unavailable)"
		return out
	}
	active, archives, err := listMigrateJournals(leafDir)
	if err != nil {
		out.Row = RecoveryRow5Unverifiable
		out.Reason = fmt.Sprintf("read migrate dir failed: %v", err)
		return out
	}
	if len(active) >= 2 {
		out.Row = RecoveryRow5Unverifiable
		out.Reason = fmt.Sprintf("multiple active txn journals detected (%d)", len(active))
		return out
	}

	var activeRecs []MigrateJournalRecord
	if len(active) == 1 {
		recs, vErr := verifyJournalFile(active[0], vrk)
		if vErr != nil {
			out.Row = RecoveryRow5Unverifiable
			out.Reason = fmt.Sprintf("active journal unverifiable: %v", vErr)
			return out
		}
		activeRecs = recs
		out.ActiveJournalPath = active[0]
		out.ActiveTxnID = recs[0].TxnID
		out.ActiveRecords = recs
		if recs[0].ReinitSeq >= out.NextReinitSeq {
			out.NextReinitSeq = recs[0].ReinitSeq + 1
		}
	}

	// Verify all archive journals; select committed predecessor deterministically
	// by highest ReinitSeq rather than lexicographic random ID (F1-10).
	var latestCommitted *MigrateJournalRecord
	for _, ap := range archives {
		recs, vErr := verifyJournalFile(ap, vrk)
		if vErr != nil {
			out.Row = RecoveryRow5Unverifiable
			out.Reason = fmt.Sprintf("archive journal unverifiable: %v", vErr)
			return out
		}
		if recs[0].ReinitSeq >= out.NextReinitSeq {
			out.NextReinitSeq = recs[0].ReinitSeq + 1
		}
		if journalHasStep(recs, StepCommitted) {
			head := recs[0]
			if latestCommitted == nil || head.ReinitSeq > latestCommitted.ReinitSeq {
				cp := head
				latestCommitted = &cp
			}
		}
	}

	out.Verifiable = true
	activeUnfinalized := len(activeRecs) > 0 &&
		!journalHasStep(activeRecs, StepRolledBack) &&
		!journalHasStep(activeRecs, StepAborted) &&
		!journalHasStep(activeRecs, StepClosed)

	if !out.StateExists {
		activeCommitted := journalHasStep(activeRecs, StepCommitted)
		archiveWindow := !activeUnfinalized && latestCommitted != nil
		if latestCommitted != nil {
			out.ArchiveCommittedID = latestCommitted.TxnID
			out.ArchiveCommitted = latestCommitted
		}
		out.ArchiveCrashWindow = archiveWindow
		out.HasCommitted = activeCommitted || archiveWindow
		if out.HasCommitted {
			out.Row = RecoveryRow2ReinitHalted
			if archiveWindow {
				out.Reason = "reinit archive crash window: committed archive exists without state"
			} else {
				out.Reason = "active journal committed but state directory missing"
			}
			return out
		}
		out.Row = RecoveryRow1Rollback
		out.Reason = "verifiable uncommitted migration"
		return out
	}

	anchor, aErr := readAndVerifyAnchor(leafDir, vrk)
	if aErr == nil && len(activeRecs) > 0 && anchor.TxnID == out.ActiveTxnID {
		out.AnchorConsistent = true
		out.Row = RecoveryRow3Committed
		out.Reason = "state and authoritative anchor match active journal"
		return out
	}
	out.Row = RecoveryRow4AnchorHalted
	if aErr != nil {
		out.Reason = fmt.Sprintf("anchor missing or invalid: %v", aErr)
	} else {
		out.Reason = "anchor txn_id does not match active journal"
	}
	return out
}

// RecoverMigrationOnRestart acquires the leaf exclusive lock and executes the
// exact §2.4a recovery table (Rows 1 & 3 automatic; Rows 2, 4, 5 Halted).
func RecoverMigrationOnRestart(leafDir string, vrk []byte) (RecoveryAssessment, error) {
	if err := brand.VerifyProtectedLeafReadOnly(leafDir); err != nil {
		return RecoveryAssessment{Row: RecoveryRow5Unverifiable, Reason: err.Error()}, fmt.Errorf("%w: %v", ErrMigrationHalted, err)
	}
	lockFile, err := brand.LockExclusiveFile(leafExclusiveLockPath(leafDir))
	if err != nil {
		return RecoveryAssessment{Row: RecoveryRow5Unverifiable, Reason: err.Error()}, err
	}
	defer lockFile.Close()
	return recoverMigrationLocked(leafDir, vrk)
}

func recoverMigrationLocked(leafDir string, vrk []byte) (RecoveryAssessment, error) {
	assess := ClassifyMigrationRecovery(leafDir, vrk)
	switch assess.Row {
	case RecoveryRow1Rollback:
		if assess.ActiveJournalPath == "" {
			return assess, nil
		}
		if err := os.RemoveAll(stagingDirPath(leafDir, assess.ActiveTxnID)); err != nil {
			return assess, err
		}
		last := assess.ActiveRecords[len(assess.ActiveRecords)-1]
		if !journalHasStep(assess.ActiveRecords, StepRolledBack) {
			last.Seq++
			last.Step = StepRolledBack
			last.MAC = ""
			if err := appendJournalRecordDurable(assess.ActiveJournalPath, vrk, last); err != nil {
				return assess, err
			}
		}
		// Archive rolled-back journal as read-only so subsequent retries never
		// collide with a second active txn-*.journal (F1-05 / B5 / C-04-B).
		if err := archiveReadOnlyJournal(assess.ActiveJournalPath, rolledBackArchivePath(leafDir, assess.ActiveTxnID)); err != nil {
			return assess, err
		}
		if assess.ActiveRecords[0].ReinitFrom != "" {
			re := ClassifyMigrationRecovery(leafDir, vrk)
			return re, fmt.Errorf("%w: %s", ErrMigrationHalted, re.Reason)
		}
		return assess, nil

	case RecoveryRow3Committed:
		last := assess.ActiveRecords[len(assess.ActiveRecords)-1]
		if !journalHasStep(assess.ActiveRecords, StepCommitted) {
			last.Seq++
			last.Step = StepCommitted
			last.MAC = ""
			if err := appendJournalRecordDurable(assess.ActiveJournalPath, vrk, last); err != nil {
				return assess, err
			}
		}
		anchor, err := readAndVerifyAnchor(leafDir, vrk)
		if err != nil {
			return assess, err
		}
		return assess, PostCommitIdempotentCleanup(leafDir, anchor.SrcPath, vrk, assess.ActiveTxnID)

	default:
		return assess, fmt.Errorf("%w: row=%d %s", ErrMigrationHalted, assess.Row, assess.Reason)
	}
}

// AbortMigration implements the sole §2.4 & §6.4 item-1 --abort write set (C-03 / F1-11).
func AbortMigration(leafDir string, vrk []byte, confirm bool) error {
	if !confirm {
		return ErrMigrationConfirm
	}
	if err := brand.VerifyProtectedLeafReadOnly(leafDir); err != nil {
		return fmt.Errorf("%w: %v", ErrMigrationHalted, err)
	}
	lockFile, err := brand.LockExclusiveFile(leafExclusiveLockPath(leafDir))
	if err != nil {
		return err
	}
	defer lockFile.Close()

	assess := ClassifyMigrationRecovery(leafDir, vrk)
	// Reject --abort on committed Row 2 (strictly --reinit) or Row 3 (post-commit only) (F1-11).
	if assess.Row == RecoveryRow2ReinitHalted || assess.Row == RecoveryRow3Committed {
		return fmt.Errorf("%w: --abort not permitted on committed row=%d", ErrMigrationHalted, assess.Row)
	}
	mdir := migrateDirPath(leafDir)
	entries, rErr := os.ReadDir(mdir)
	if rErr != nil && !errors.Is(rErr, os.ErrNotExist) {
		return rErr
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "staging-") {
			if err := os.RemoveAll(filepath.Join(mdir, e.Name())); err != nil {
				return err
			}
		}
	}
	if assess.Verifiable && assess.ActiveJournalPath != "" && len(assess.ActiveRecords) > 0 {
		last := assess.ActiveRecords[len(assess.ActiveRecords)-1]
		if !journalHasStep(assess.ActiveRecords, StepAborted) {
			last.Seq++
			last.Step = StepAborted
			last.MAC = ""
			if err := appendJournalRecordDurable(assess.ActiveJournalPath, vrk, last); err != nil {
				return err
			}
		}
		return archiveReadOnlyJournal(assess.ActiveJournalPath, abortedArchivePath(leafDir, assess.ActiveTxnID))
	}
	return fmt.Errorf("%w: staging cleaned if present; unverifiable log/locked vault remains Halted", ErrMigrationHalted)
}

// ReinitMigration implements §2.4a Row 2 & §6.4 item 4 (C-04-A/B, B10 / F1-04 / F1-10).
func ReinitMigration(leafDir, srcDir string, vrk []byte, confirm bool, hooks *MigrateHooks) (string, error) {
	if !confirm {
		return "", ErrMigrationConfirm
	}
	if err := brand.VerifyProtectedLeafReadOnly(leafDir); err != nil {
		return "", fmt.Errorf("%w: %v", ErrMigrationHalted, err)
	}
	lockFile, err := brand.LockExclusiveFile(leafExclusiveLockPath(leafDir))
	if err != nil {
		return "", err
	}
	defer lockFile.Close()

	// Re-classify Row 2 strictly inside the exclusive lock (F1-04).
	assess := ClassifyMigrationRecovery(leafDir, vrk)
	if assess.Row != RecoveryRow2ReinitHalted {
		return "", fmt.Errorf("%w: current row=%d (%s)", ErrMigrationReinitOnly, assess.Row, assess.Reason)
	}

	// Verify --src matches committed predecessor identity AND snapshot digest BEFORE archiving (B10 / F1-10).
	absSrc, err := canonicalNonOverlappingSrc(srcDir, leafDir)
	if err != nil {
		return "", err
	}
	srcDigest := digestStringSHA256(absSrc)
	srcSHA, _, _, err := snapshotTreeStats(absSrc, true)
	if err != nil {
		return "", err
	}
	var pred MigrateJournalRecord
	if assess.ActiveJournalPath != "" && len(assess.ActiveRecords) > 0 {
		pred = assess.ActiveRecords[0]
	} else if assess.ArchiveCommitted != nil {
		pred = *assess.ArchiveCommitted
	} else {
		return "", fmt.Errorf("%w: missing committed predecessor record", ErrMigrationHalted)
	}
	if srcDigest != pred.SrcPathDigest || srcSHA != pred.SrcSHA256 {
		return "", ErrMigrationSrcMismatch
	}

	oldTxnID := pred.TxnID
	if assess.ActiveJournalPath != "" {
		archPath := archiveJournalPath(leafDir, oldTxnID)
		if err := archiveReadOnlyJournal(assess.ActiveJournalPath, archPath); err != nil {
			return "", err
		}
		if hooks != nil && hooks.AfterArchiveOld != nil {
			if err := hooks.AfterArchiveOld(archPath); err != nil {
				return "", err
			}
		}
	}
	newID, err := newTxnID()
	if err != nil {
		return "", err
	}
	nextSeq := assess.NextReinitSeq
	if nextSeq == 0 {
		nextSeq = 1
	}
	return runMigrationTxnLocked(leafDir, absSrc, vrk, newID, oldTxnID, nextSeq, hooks)
}

func computeLeafWALMAC(vrk []byte, walGen uint64) string {
	key, err := DeriveVaultDEK(vrk)
	if err != nil {
		return ""
	}
	defer zeroBytes(key)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(fmt.Sprintf("wal-gen=%d", walGen)))
	return hex.EncodeToString(m.Sum(nil))
}

func buildInitialStateLeafMeta(vrk []byte, stateVer, walGen uint64) StateLeafMeta {
	return StateLeafMeta{
		SchemaVersion: currentStateSchemaVer,
		WriterVersion: "v1.1.0",
		StateVersion:  stateVer,
		WALGen:        walGen,
		WALMAC:        computeLeafWALMAC(vrk, walGen),
	}
}

// LeafIntegrityStatus captures §2.3a / §6.2 / §6.3 C-01 classification.
type LeafIntegrityStatus struct {
	PrimaryState string   // "clean", "version_back", or "Halted"
	Prohibitions []string // merged union on composite hit
	ReadOnly     bool
	Reason       string
}

// CheckSplitBrainAndVersionBack evaluates old-source split-brain anchor (Halted)
// vs new-side leaf external write / schema rollback (version_back) vs WAL MAC /
// gen rollback (Halted), preserving union prohibitions on composite hit (C-01 / B6 / F1-09 / F1-16).
func CheckSplitBrainAndVersionBack(leafDir string, vrk []byte, expectedStateVer, expectedWALGen uint64, dualRootConflict bool) LeafIntegrityStatus {
	var halted, versionBack bool
	var reasons []string
	prohibs := map[string]bool{}
	addProhib := func(ps ...string) {
		for _, p := range ps {
			prohibs[p] = true
		}
	}
	if dualRootConflict {
		halted = true
		addProhib("NO_WRITE", "NO_DISPATCH")
		reasons = append(reasons, "unauthorized dual state roots")
	}

	anchor, aErr := readAndVerifyAnchor(leafDir, vrk)
	if aErr != nil {
		halted = true
		addProhib("NO_WRITE", "NO_DISPATCH")
		reasons = append(reasons, "authoritative migrate.anchor unverifiable")
	} else if anchor.SrcPath != "" {
		_, stErr := os.Lstat(anchor.SrcPath)
		if stErr == nil {
			sha, size, mtime, err := snapshotTreeStats(anchor.SrcPath, false)
			if err != nil {
				halted = true
				addProhib("NO_WRITE", "NO_DISPATCH")
				reasons = append(reasons, splitBrainChineseDiag)
			} else if (size != anchor.SrcSize || mtime != anchor.SrcMtimeUnix) && sha != anchor.SrcSHA256 {
				halted = true
				addProhib("NO_WRITE", "NO_DISPATCH")
				reasons = append(reasons, splitBrainChineseDiag)
			} else if sha != anchor.SrcSHA256 {
				halted = true
				addProhib("NO_WRITE", "NO_DISPATCH")
				reasons = append(reasons, splitBrainChineseDiag)
			}
		} else if !errors.Is(stErr, os.ErrNotExist) {
			halted = true
			addProhib("NO_WRITE", "NO_DISPATCH")
			reasons = append(reasons, splitBrainChineseDiag)
		}
	}

	rawMeta, mErr := os.ReadFile(filepath.Join(leafStateDirPath(leafDir), stateMetaFilename))
	if mErr != nil {
		halted = true
		addProhib("NO_WRITE", "NO_DISPATCH")
		reasons = append(reasons, "state.meta.json missing or unreadable")
	} else {
		var meta StateLeafMeta
		if uErr := json.Unmarshal(rawMeta, &meta); uErr != nil {
			halted = true
			addProhib("NO_WRITE", "NO_DISPATCH")
			reasons = append(reasons, "state.meta.json malformed")
		} else {
			wantWALMAC := computeLeafWALMAC(vrk, meta.WALGen)
			if meta.WALGen < expectedWALGen || !hmac.Equal([]byte(wantWALMAC), []byte(meta.WALMAC)) {
				halted = true
				addProhib("NO_WRITE", "NO_DISPATCH")
				reasons = append(reasons, "WAL MAC failure or monotonic gen rollback")
			}
			if meta.SchemaVersion > currentStateSchemaVer {
				versionBack = true
				addProhib("NO_RESUME", "NO_AUTO_CONTINUE", "NO_AUTO_WRITE")
				reasons = append(reasons, "state root schema newer than binary")
			} else if meta.WriterVersion != "v1.1.0" || meta.StateVersion < expectedStateVer {
				versionBack = true
				addProhib("NO_RESUME", "NO_AUTO_CONTINUE", "NO_AUTO_WRITE")
				reasons = append(reasons, "unexpected external write or state version rollback in new leaf")
			}
		}
	}

	var plist []string
	for k := range prohibs {
		plist = append(plist, k)
	}
	sort.Strings(plist)

	primary := "clean"
	if halted {
		primary = "Halted"
	} else if versionBack {
		primary = "version_back"
	}
	return LeafIntegrityStatus{
		PrimaryState: primary,
		Prohibitions: plist,
		ReadOnly:     halted || versionBack,
		Reason:       strings.Join(reasons, "; "),
	}
}
