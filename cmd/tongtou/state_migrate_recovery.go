package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

// snapshotTreeStats deterministically hashes and measures all regular files
// under root without ever mutating root (source protection).
func snapshotTreeStats(root string) (shaHex string, totalSize int64, maxMtime int64, err error) {
	var files []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if d.Name() == migrateTombstoneFilename {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("symlink not allowed in state tree")
		}
		if d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(root, p)
		if rErr != nil {
			return rErr
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", 0, 0, err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, rel := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		info, sErr := os.Stat(full)
		if sErr != nil {
			return "", 0, 0, sErr
		}
		totalSize += info.Size()
		if mt := info.ModTime().UTC().Unix(); mt > maxMtime {
			maxMtime = mt
		}
		data, rErr := os.ReadFile(full)
		if rErr != nil {
			return "", 0, 0, rErr
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), totalSize, maxMtime, nil
}

func copyTreeToStaging(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if d.Name() == migrateTombstoneFilename {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("symlink not allowed during migration copy")
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return writeFileAtomicDurable(target, data, 0o600)
	})
}

// ClassifyMigrationRecovery implements the exact 5-row mutually exclusive and
// exhaustive restart recovery table (Plan V3.6 §2.4a, C-04-A / C-04-B).
func ClassifyMigrationRecovery(leafDir string, vrk []byte) RecoveryAssessment {
	var out RecoveryAssessment
	if info, err := os.Lstat(leafStateDirPath(leafDir)); err == nil && info.IsDir() {
		out.StateExists = true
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
	// >= 2 active journals is unconditionally unverifiable -> Row 5 Halted (C-04-A).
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
	}

	// Verify all archive journals as part of V (Plan V3.6 §2.4a).
	var archiveCommittedID string
	for _, ap := range archives {
		recs, vErr := verifyJournalFile(ap, vrk)
		if vErr != nil {
			out.Row = RecoveryRow5Unverifiable
			out.Reason = fmt.Sprintf("archive journal unverifiable: %v", vErr)
			return out
		}
		if journalHasStep(recs, StepCommitted) {
			archiveCommittedID = recs[0].TxnID
		}
	}

	out.Verifiable = true
	activeUnfinalized := len(activeRecs) > 0 &&
		!journalHasStep(activeRecs, StepRolledBack) &&
		!journalHasStep(activeRecs, StepAborted) &&
		!journalHasStep(activeRecs, StepClosed)

	if !out.StateExists {
		activeCommitted := journalHasStep(activeRecs, StepCommitted)
		archiveWindow := !activeUnfinalized && archiveCommittedID != ""
		out.ArchiveCommittedID = archiveCommittedID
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

	// S == true: evaluate A (anchor consistency).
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

// RecoverMigrationOnRestart applies the exact §2.4a recovery table automatically
// for Rows 1 & 3, and returns ErrMigrationHalted without writes for Rows 2, 4, 5.
func RecoverMigrationOnRestart(leafDir string, vrk []byte) (RecoveryAssessment, error) {
	assess := ClassifyMigrationRecovery(leafDir, vrk)
	switch assess.Row {
	case RecoveryRow1Rollback:
		if assess.ActiveJournalPath == "" {
			return assess, nil // no logs and no archive crash window -> true no-op
		}
		_ = os.RemoveAll(stagingDirPath(leafDir, assess.ActiveTxnID))
		last := assess.ActiveRecords[len(assess.ActiveRecords)-1]
		if !journalHasStep(assess.ActiveRecords, StepRolledBack) {
			last.Seq++
			last.Step = StepRolledBack
			last.MAC = ""
			if err := appendJournalRecordDurable(assess.ActiveJournalPath, vrk, last); err != nil {
				return assess, err
			}
		}
		// If rolling back a --reinit attempt, archive rolled-back journal and
		// re-evaluate immediately into Row 2 Halted (C-04-B).
		if assess.ActiveRecords[0].ReinitFrom != "" {
			if err := brand.AtomicRenameDurable(assess.ActiveJournalPath, rolledBackArchivePath(leafDir, assess.ActiveTxnID)); err != nil {
				return assess, err
			}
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
		// Rows 2, 4, 5: strictly Halted, zero automatic cleanup or archive!
		return assess, fmt.Errorf("%w: row=%d %s", ErrMigrationHalted, assess.Row, assess.Reason)
	}
}

// AbortMigration implements the sole §2.4 & §6.4 item-1 --abort write set (C-03):
//   - Zero writes before confirm == true.
//   - Only deletes <leaf>/migrate/staging-*.
//   - ONLY appends a valid-MAC aborted record when VRK is unlocked AND active
//     journal is complete & verifiable; never writes unauthenticated records.
//   - NEVER touches <leaf>/state or source.
func AbortMigration(leafDir string, vrk []byte, confirm bool) error {
	if !confirm {
		return ErrMigrationConfirm
	}
	mdir := migrateDirPath(leafDir)
	if entries, err := os.ReadDir(mdir); err == nil {
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), "staging-") {
				_ = os.RemoveAll(filepath.Join(mdir, e.Name()))
			}
		}
	}
	assess := ClassifyMigrationRecovery(leafDir, vrk)
	if assess.Verifiable && assess.ActiveJournalPath != "" && len(assess.ActiveRecords) > 0 {
		last := assess.ActiveRecords[len(assess.ActiveRecords)-1]
		if !journalHasStep(assess.ActiveRecords, StepAborted) {
			last.Seq++
			last.Step = StepAborted
			last.MAC = ""
			return appendJournalRecordDurable(assess.ActiveJournalPath, vrk, last)
		}
		return nil
	}
	// Unverifiable journal or locked Vault -> do NOT append any record, remain Halted.
	return fmt.Errorf("%w: staging cleaned if present; unverifiable log/locked vault remains Halted", ErrMigrationHalted)
}

// ReinitMigration implements §2.4a Row 2 & §6.4 item 4 (C-04-A / C-04-B).
// Strictly rejected unless V=true && S=false && C=true (Row 2).
func ReinitMigration(leafDir, srcDir string, vrk []byte, confirm bool, hooks *MigrateHooks) (string, error) {
	if !confirm {
		return "", ErrMigrationConfirm
	}
	assess := ClassifyMigrationRecovery(leafDir, vrk)
	if assess.Row != RecoveryRow2ReinitHalted {
		return "", fmt.Errorf("%w: current row=%d (%s)", ErrMigrationReinitOnly, assess.Row, assess.Reason)
	}
	lockFile, err := brand.LockExclusiveFile(migrateLockPath(leafDir))
	if err != nil {
		return "", err
	}
	defer lockFile.Close()

	oldTxnID := assess.ArchiveCommittedID
	// Step 1: atomically archive active committed journal if still present
	// (idempotently skipped when resuming from archive crash window).
	if assess.ActiveJournalPath != "" {
		oldTxnID = assess.ActiveTxnID
		archPath := archiveJournalPath(leafDir, oldTxnID)
		if err := brand.AtomicRenameDurable(assess.ActiveJournalPath, archPath); err != nil {
			return "", err
		}
		if hooks != nil && hooks.AfterArchiveOld != nil {
			if err := hooks.AfterArchiveOld(archPath); err != nil {
				return "", err
			}
		}
	}
	// Step 2: create fresh new_txn_id with reinit_from=oldTxnID and run §2.4.
	newID, err := newTxnID()
	if err != nil {
		return "", err
	}
	return runMigrationTxnLocked(leafDir, srcDir, vrk, newID, oldTxnID, hooks)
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
// gen rollback (Halted), preserving union prohibitions on composite hit (C-01).
func CheckSplitBrainAndVersionBack(leafDir string, vrk []byte, expectedStateVer, expectedWALGen uint64, dualRootConflict bool) LeafIntegrityStatus {
	var halted, versionBack, readOnly bool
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

	// 1. Authoritative anchor check against old source (ignores tombstone tampering, T-MT-10/11).
	anchor, aErr := readAndVerifyAnchor(leafDir, vrk)
	if aErr != nil {
		halted = true
		addProhib("NO_WRITE", "NO_DISPATCH")
		reasons = append(reasons, "authoritative migrate.anchor unverifiable")
	} else if anchor.SrcPath != "" {
		if _, stErr := os.Stat(anchor.SrcPath); stErr == nil {
			sha, size, mtime, err := snapshotTreeStats(anchor.SrcPath)
			if err != nil || size != anchor.SrcSize || mtime != anchor.SrcMtimeUnix || sha != anchor.SrcSHA256 {
				halted = true
				addProhib("NO_WRITE", "NO_DISPATCH")
				reasons = append(reasons, "old source modified after migration")
			}
		}
	}

	// 2. New-side leaf meta check (T-R-07 / T-R-08 / C-01).
	rawMeta, mErr := os.ReadFile(filepath.Join(leafStateDirPath(leafDir), stateMetaFilename))
	if mErr == nil {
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
				readOnly = true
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
		ReadOnly:     readOnly || halted,
		Reason:       strings.Join(reasons, "; "),
	}
}
