package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

const (
	migrateAnchorFilename    = "migrate.anchor"
	migrateTombstoneFilename = ".tongtou-migrated-readonly.txt"
	stateMetaFilename        = "state.meta.json"
	sealedManifestFilename   = ".vault_sealed_manifest.json"
	sealedFileSuffix         = ".sealed"
	currentStateSchemaVer    = 1
	maxJournalFileBytes      = 4 * 1024 * 1024
)

var (
	ErrMigrationHalted      = errors.New("migration halted")
	ErrMigrationConfirm     = errors.New("explicit user confirmation required")
	ErrMigrationReinitOnly  = errors.New("reinit permitted only on verifiable row-2 committed-missing-state")
	ErrMigrationVaultSeal   = errors.New("vault seal or read-back verification failed")
	ErrMigrationOverlap     = errors.New("source and target leaf directories must not overlap")
	ErrMigrationReserved    = errors.New("source contains reserved internal migration filename")
	ErrMigrationSrcMismatch = errors.New("reinit source does not match committed predecessor identity or digest")
	ErrMigrationEntryDenied = errors.New("ordinary migration rejected by current recovery state")
)

// MigrateStep enumerates the strict MigrationTxn v1 steps (Plan V3.6 §2.4).
type MigrateStep string

const (
	StepBegin       MigrateStep = "begin"
	StepCopied      MigrateStep = "copied"
	StepVerified    MigrateStep = "verified"
	StepVaultSealed MigrateStep = "vault_sealed"
	StepCommitted   MigrateStep = "committed"
	StepClosed      MigrateStep = "closed"
	StepRolledBack  MigrateStep = "rolled_back"
	StepAborted     MigrateStep = "aborted"
)

// MigrateJournalRecord is one MAC-authenticated JSONL envelope stored under
// <leaf>/migrate/txn-<txn_id>.journal.
type MigrateJournalRecord struct {
	TxnID         string      `json:"txn_id"`
	Seq           int         `json:"seq"`
	Step          MigrateStep `json:"step"`
	SrcPathDigest string      `json:"src_path_digest"`
	DstPathDigest string      `json:"dst_path_digest"`
	SrcSHA256     string      `json:"src_sha256"`
	Gen           uint64      `json:"gen"`
	ReinitSeq     uint64      `json:"reinit_seq,omitempty"`
	ReinitFrom    string      `json:"reinit_from,omitempty"`
	MAC           string      `json:"mac"`
}

// MigrateAnchor is the sole authoritative anti-split-brain anchor stored at
// <leaf>/state/migrate.anchor (Plan V3.6 §2.4, B6 / F1-09).
type MigrateAnchor struct {
	TxnID         string `json:"txn_id"`
	SrcPath       string `json:"src_path"`
	SrcPathDigest string `json:"src_path_digest"`
	SrcSHA256     string `json:"src_sha256"`
	SrcSize       int64  `json:"src_size"`
	SrcMtimeUnix  int64  `json:"src_mtime_unix"`
	SrcGen        uint64 `json:"src_gen"`
	CommittedAt   int64  `json:"committed_at"`
	MAC           string `json:"mac"`
}

// SealedFileEntry records one real data file sealed under Vault DEK (F1-07 / B11).
type SealedFileEntry struct {
	RelPath      string `json:"rel_path"`
	PlainSHA256  string `json:"plain_sha256"`
	SealedSHA256 string `json:"sealed_sha256"`
	PlainSize    int64  `json:"plain_size"`
}

// StateLeafMeta tracks the new-side leaf writer/version/schema metadata for
// version_back vs Halted classification (Plan V3.6 §2.3a & §6.2).
type StateLeafMeta struct {
	SchemaVersion int    `json:"schema_version"`
	WriterVersion string `json:"writer_version"`
	StateVersion  uint64 `json:"state_version"`
	WALGen        uint64 `json:"wal_gen"`
	WALMAC        string `json:"wal_mac"`
}

// RecoveryRow identifies the 5 mutually exclusive & exhaustive rows of §2.4a.
type RecoveryRow int

const (
	RecoveryRow1Rollback     RecoveryRow = 1
	RecoveryRow2ReinitHalted RecoveryRow = 2
	RecoveryRow3Committed    RecoveryRow = 3
	RecoveryRow4AnchorHalted RecoveryRow = 4
	RecoveryRow5Unverifiable RecoveryRow = 5
)

// RecoveryAssessment captures the exact §2.4a boolean evaluation.
type RecoveryAssessment struct {
	Row                RecoveryRow
	Verifiable         bool // V
	StateExists        bool // S
	HasCommitted       bool // C (includes --reinit archive crash window)
	AnchorConsistent   bool // A
	ActiveJournalPath  string
	ActiveTxnID        string
	ActiveRecords      []MigrateJournalRecord
	ArchiveCommittedID string
	ArchiveCommitted   *MigrateJournalRecord
	ArchiveCrashWindow bool
	NextReinitSeq      uint64
	Reason             string
}

// MigrateHooks enables deterministic kill-point & seal-failure injection for
// T-MT-01..12 and T-V-07a/b without weakening production transaction paths.
type MigrateHooks struct {
	AfterStep       func(step MigrateStep, leafDir, txnID string) error
	BeforeRename    func(stagingDir, stateDir, txnID string) error
	AfterRename     func(stateDir, txnID string) error
	FailVaultSeal   func() error
	AfterArchiveOld func(archivePath string) error
}

func migrateDirPath(leafDir string) string   { return filepath.Join(leafDir, "migrate") }
func leafStateDirPath(leafDir string) string { return filepath.Join(leafDir, "state") }
func activeJournalPath(leafDir, txnID string) string {
	return filepath.Join(migrateDirPath(leafDir), "txn-"+txnID+".journal")
}
func archiveJournalPath(leafDir, txnID string) string {
	return filepath.Join(migrateDirPath(leafDir), "archive-"+txnID+".journal")
}
func rolledBackArchivePath(leafDir, txnID string) string {
	return filepath.Join(migrateDirPath(leafDir), "archive-"+txnID+"-rolledback.journal")
}
func abortedArchivePath(leafDir, txnID string) string {
	return filepath.Join(migrateDirPath(leafDir), "archive-"+txnID+"-aborted.journal")
}
func stagingDirPath(leafDir, txnID string) string {
	return filepath.Join(migrateDirPath(leafDir), "staging-"+txnID)
}

// RunMigrationTxn executes MigrationTxn v1 from srcDir into protected leafDir
// under the unified cross-process leaf lock with §2.4a entry-gate enforcement
// (Plan V3.6 §2.4, F1-04 / F1-05 / F1-07 / F1-09 / F1-11).
func RunMigrationTxn(leafDir, srcDir string, vrk []byte, reinitFrom string, hooks *MigrateHooks) (string, error) {
	if len(vrk) != vaultKeyBytes {
		return "", fmt.Errorf("%w: vault VRK unavailable", ErrMigrationHalted)
	}
	if err := brand.EnsureProtectedLeaf(leafDir); err != nil {
		return "", err
	}
	lockFile, err := brand.LockExclusiveFile(leafExclusiveLockPath(leafDir))
	if err != nil {
		return "", err
	}
	defer lockFile.Close()

	// Enforce 5-row entry check BEFORE allocating a new txn_id (F1-05 / B5).
	assess := ClassifyMigrationRecovery(leafDir, vrk)
	if assess.Row != RecoveryRow1Rollback {
		return "", fmt.Errorf("%w: row=%d (%s)", ErrMigrationEntryDenied, assess.Row, assess.Reason)
	}
	if assess.ActiveJournalPath != "" {
		if _, rErr := recoverMigrationLocked(leafDir, vrk); rErr != nil {
			return "", rErr
		}
	}
	txnID, err := newTxnID()
	if err != nil {
		return "", err
	}
	return runMigrationTxnLocked(leafDir, srcDir, vrk, txnID, reinitFrom, 0, hooks)
}

func runMigrationTxnLocked(leafDir, srcDir string, vrk []byte, txnID, reinitFrom string, reinitSeq uint64, hooks *MigrateHooks) (string, error) {
	absSrc, err := canonicalNonOverlappingSrc(srcDir, leafDir)
	if err != nil {
		return txnID, err
	}
	jpath := activeJournalPath(leafDir, txnID)
	staging := stagingDirPath(leafDir, txnID)
	stateDir := leafStateDirPath(leafDir)

	srcDigest := digestStringSHA256(absSrc)
	dstDigest := digestStringSHA256(filepath.Clean(stateDir))
	srcSHA, srcSize, srcMtime, err := snapshotTreeStats(absSrc, true)
	if err != nil {
		return txnID, err
	}

	durableSeq := 0
	recStep := func(step MigrateStep) error {
		nextSeq := durableSeq + 1
		r := MigrateJournalRecord{
			TxnID: txnID, Seq: nextSeq, Step: step,
			SrcPathDigest: srcDigest, DstPathDigest: dstDigest,
			SrcSHA256: srcSHA, Gen: 1, ReinitSeq: reinitSeq, ReinitFrom: reinitFrom,
		}
		if err := appendJournalRecordDurable(jpath, vrk, r); err != nil {
			return err
		}
		durableSeq = nextSeq
		if hooks != nil && hooks.AfterStep != nil {
			return hooks.AfterStep(step, leafDir, txnID)
		}
		return nil
	}
	rollbackOnError := func(cause error) (string, error) {
		if assess := ClassifyMigrationRecovery(leafDir, vrk); assess.Row == RecoveryRow1Rollback && assess.ActiveJournalPath == jpath {
			// Sync sequence counter from verified on-disk records so neither
			// SyncFile rollback nor SyncDir failure can ever emit a duplicate seq.
			durableSeq = len(assess.ActiveRecords)
			if rmErr := os.RemoveAll(staging); rmErr != nil {
				return txnID, fmt.Errorf("%w (rollback staging cleanup failed: %v)", cause, rmErr)
			}
			if rbErr := recStep(StepRolledBack); rbErr != nil {
				return txnID, fmt.Errorf("%w (rollback record failed: %v)", cause, rbErr)
			}
			archDst := rolledBackArchivePath(leafDir, txnID)
			if mvErr := archiveReadOnlyJournal(jpath, archDst); mvErr != nil {
				return txnID, fmt.Errorf("%w (archive rolledback journal failed: %v)", cause, mvErr)
			}
		}
		return txnID, cause
	}

	if err := recStep(StepBegin); err != nil {
		return txnID, err
	}
	if err := copyTreeToStaging(absSrc, staging); err != nil {
		return rollbackOnError(err)
	}
	if err := recStep(StepCopied); err != nil {
		return rollbackOnError(err)
	}
	gotSHA, _, _, err := snapshotTreeStats(staging, false)
	if err != nil || gotSHA != srcSHA {
		return rollbackOnError(errors.New("staging tree SHA-256 mismatch"))
	}
	if err := recStep(StepVerified); err != nil {
		return rollbackOnError(err)
	}

	// Real data encryption + mandatory read-back decrypt verification (F1-07 / B11).
	if hooks != nil && hooks.FailVaultSeal != nil {
		if err := hooks.FailVaultSeal(); err != nil {
			return rollbackOnError(fmt.Errorf("%w: %v", ErrMigrationVaultSeal, err))
		}
	}
	if _, err := sealStagingRealData(staging, vrk, txnID); err != nil {
		return rollbackOnError(err)
	}
	if err := recStep(StepVaultSealed); err != nil {
		return rollbackOnError(err)
	}

	anchor := MigrateAnchor{
		TxnID: txnID, SrcPath: absSrc, SrcPathDigest: srcDigest,
		SrcSHA256: srcSHA, SrcSize: srcSize, SrcMtimeUnix: srcMtime,
		SrcGen: 1, CommittedAt: time.Now().UTC().Unix(),
	}
	aMAC, err := computeAnchorMACBytes(vrk, anchor)
	if err != nil {
		return rollbackOnError(err)
	}
	anchor.MAC = hex.EncodeToString(aMAC)
	aRaw, _ := json.MarshalIndent(anchor, "", "  ")
	if err := writeFileAtomicDurable(filepath.Join(staging, migrateAnchorFilename), append(aRaw, '\n'), 0o600); err != nil {
		return rollbackOnError(err)
	}
	meta := buildInitialStateLeafMeta(vrk, 1, 1)
	mRaw, _ := json.MarshalIndent(meta, "", "  ")
	if err := writeFileAtomicDurable(filepath.Join(staging, stateMetaFilename), append(mRaw, '\n'), 0o600); err != nil {
		return rollbackOnError(err)
	}

	if hooks != nil && hooks.BeforeRename != nil {
		if err := hooks.BeforeRename(staging, stateDir, txnID); err != nil {
			return txnID, err
		}
	}
	// SINGLE COMMIT POINT: same-volume atomic durable rename staging -> <leaf>/state.
	if err := brand.AtomicRenameDurable(staging, stateDir); err != nil {
		return rollbackOnError(err)
	}
	if hooks != nil && hooks.AfterRename != nil {
		if err := hooks.AfterRename(stateDir, txnID); err != nil {
			return txnID, err
		}
	}
	if err := recStep(StepCommitted); err != nil {
		return txnID, err
	}
	if err := PostCommitIdempotentCleanup(leafDir, absSrc, vrk, txnID); err != nil {
		return txnID, err
	}
	return txnID, nil
}
