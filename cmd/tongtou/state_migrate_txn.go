package main

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

const (
	migrateAnchorFilename    = "migrate.anchor"
	migrateTombstoneFilename = ".tongtou-migrated-readonly.txt"
	stateMetaFilename        = "state.meta.json"
	currentStateSchemaVer    = 1
)

var (
	ErrMigrationHalted      = errors.New("migration halted")
	ErrMigrationConfirm     = errors.New("explicit user confirmation required")
	ErrMigrationReinitOnly  = errors.New("reinit permitted only on verifiable row-2 committed-missing-state")
	ErrMigrationVaultSeal   = errors.New("vault seal or read-back verification failed")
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
	ReinitFrom    string      `json:"reinit_from,omitempty"`
	MAC           string      `json:"mac"`
}

// MigrateAnchor is the sole authoritative anti-split-brain anchor stored at
// <leaf>/state/migrate.anchor (Plan V3.6 §2.4).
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
	Row                 RecoveryRow
	Verifiable          bool // V
	StateExists         bool // S
	HasCommitted        bool // C (includes --reinit archive crash window)
	AnchorConsistent    bool // A
	ActiveJournalPath   string
	ActiveTxnID         string
	ActiveRecords       []MigrateJournalRecord
	ArchiveCommittedID  string
	ArchiveCrashWindow  bool
	Reason              string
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

func migrateDirPath(leafDir string) string       { return filepath.Join(leafDir, "migrate") }
func leafStateDirPath(leafDir string) string     { return filepath.Join(leafDir, "state") }
func migrateLockPath(leafDir string) string      { return filepath.Join(migrateDirPath(leafDir), "migrate.lock") }
func activeJournalPath(leafDir, txnID string) string {
	return filepath.Join(migrateDirPath(leafDir), "txn-"+txnID+".journal")
}
func archiveJournalPath(leafDir, txnID string) string {
	return filepath.Join(migrateDirPath(leafDir), "archive-"+txnID+".journal")
}
func rolledBackArchivePath(leafDir, txnID string) string {
	return filepath.Join(migrateDirPath(leafDir), "archive-"+txnID+"-rolledback.journal")
}
func stagingDirPath(leafDir, txnID string) string {
	return filepath.Join(migrateDirPath(leafDir), "staging-"+txnID)
}

func newTxnID() (string, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func digestStringSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func computeRecordMAC(vrk []byte, rec MigrateJournalRecord) (string, error) {
	txnBytes, err := hex.DecodeString(rec.TxnID)
	if err != nil || len(txnBytes) == 0 {
		txnBytes = []byte(rec.TxnID)
	}
	key, err := DeriveMigrateTxnKey(vrk, txnBytes)
	if err != nil {
		return "", err
	}
	defer zeroBytes(key)
	m := hmac.New(sha256.New, key)
	canon := fmt.Sprintf("txn=%s|seq=%d|step=%s|src=%s|dst=%s|sha=%s|gen=%d|reinit=%s",
		rec.TxnID, rec.Seq, rec.Step, rec.SrcPathDigest, rec.DstPathDigest, rec.SrcSHA256, rec.Gen, rec.ReinitFrom)
	m.Write([]byte(canon))
	return hex.EncodeToString(m.Sum(nil)), nil
}

func computeAnchorMAC(vrk []byte, a MigrateAnchor) (string, error) {
	txnBytes, err := hex.DecodeString(a.TxnID)
	if err != nil || len(txnBytes) == 0 {
		txnBytes = []byte(a.TxnID)
	}
	key, err := DeriveSplitAnchorKey(vrk, txnBytes)
	if err != nil {
		return "", err
	}
	defer zeroBytes(key)
	m := hmac.New(sha256.New, key)
	canon := fmt.Sprintf("txn=%s|path=%s|sha=%s|size=%d|mtime=%d|gen=%d|ts=%d",
		a.TxnID, a.SrcPathDigest, a.SrcSHA256, a.SrcSize, a.SrcMtimeUnix, a.SrcGen, a.CommittedAt)
	m.Write([]byte(canon))
	return hex.EncodeToString(m.Sum(nil)), nil
}

func appendJournalRecordDurable(journalPath string, vrk []byte, rec MigrateJournalRecord) error {
	mac, err := computeRecordMAC(vrk, rec)
	if err != nil {
		return err
	}
	rec.MAC = mac
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(journalPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return err
	}
	if err := brand.SyncFile(f); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return brand.SyncDir(filepath.Dir(journalPath))
}

func verifyJournalFile(path string, vrk []byte) ([]MigrateJournalRecord, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return nil, errors.New("truncated migration journal tail")
	}
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	var recs []MigrateJournalRecord
	expectedSeq := 1
	var txnID string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			return nil, errors.New("unexpected blank line in migration journal")
		}
		var r MigrateJournalRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("malformed journal line: %w", err)
		}
		if r.Seq != expectedSeq || r.TxnID == "" {
			return nil, errors.New("invalid journal sequence or txn_id")
		}
		if txnID == "" {
			txnID = r.TxnID
		} else if r.TxnID != txnID {
			return nil, errors.New("mixed txn_id inside single journal")
		}
		wantMAC, err := computeRecordMAC(vrk, r)
		if err != nil || !hmac.Equal([]byte(wantMAC), []byte(r.MAC)) {
			return nil, errors.New("migration journal MAC mismatch")
		}
		recs = append(recs, r)
		expectedSeq++
	}
	if err := sc.Err(); err != nil || len(recs) == 0 {
		return nil, errors.New("empty or unreadable migration journal")
	}
	return recs, nil
}

func listMigrateJournals(leafDir string) (active []string, archives []string, err error) {
	mdir := migrateDirPath(leafDir)
	entries, err := os.ReadDir(mdir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, "txn-") && strings.HasSuffix(name, ".journal") {
			active = append(active, filepath.Join(mdir, name))
		} else if strings.HasPrefix(name, "archive-") && strings.HasSuffix(name, ".journal") {
			archives = append(archives, filepath.Join(mdir, name))
		}
	}
	sort.Strings(active)
	sort.Strings(archives)
	return active, archives, nil
}

func journalHasStep(recs []MigrateJournalRecord, step MigrateStep) bool {
	for _, r := range recs {
		if r.Step == step {
			return true
		}
	}
	return false
}

func readAndVerifyAnchor(leafDir string, vrk []byte) (*MigrateAnchor, error) {
	p := filepath.Join(leafStateDirPath(leafDir), migrateAnchorFilename)
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var a MigrateAnchor
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, err
	}
	want, err := computeAnchorMAC(vrk, a)
	if err != nil || !hmac.Equal([]byte(want), []byte(a.MAC)) {
		return nil, errors.New("migrate.anchor MAC mismatch")
	}
	return &a, nil
}

// RunMigrationTxn executes MigrationTxn v1 from srcDir into protected leafDir
// (Plan V3.6 §2.4). Source directory is NEVER modified or deleted.
func RunMigrationTxn(leafDir, srcDir string, vrk []byte, reinitFrom string, hooks *MigrateHooks) (string, error) {
	if len(vrk) != vaultKeyBytes {
		return "", fmt.Errorf("%w: vault VRK unavailable", ErrMigrationHalted)
	}
	if err := brand.EnsureProtectedLeaf(leafDir); err != nil {
		return "", err
	}
	lockFile, err := brand.LockExclusiveFile(migrateLockPath(leafDir))
	if err != nil {
		return "", err
	}
	defer lockFile.Close()

	txnID, err := newTxnID()
	if err != nil {
		return "", err
	}
	return runMigrationTxnLocked(leafDir, srcDir, vrk, txnID, reinitFrom, hooks)
}

func runMigrationTxnLocked(leafDir, srcDir string, vrk []byte, txnID, reinitFrom string, hooks *MigrateHooks) (string, error) {
	jpath := activeJournalPath(leafDir, txnID)
	staging := stagingDirPath(leafDir, txnID)
	stateDir := leafStateDirPath(leafDir)

	srcDigest := digestStringSHA256(filepath.Clean(srcDir))
	dstDigest := digestStringSHA256(filepath.Clean(stateDir))
	srcSHA, srcSize, srcMtime, err := snapshotTreeStats(srcDir)
	if err != nil {
		return txnID, err
	}

	seq := 0
	recStep := func(step MigrateStep) error {
		seq++
		r := MigrateJournalRecord{
			TxnID: txnID, Seq: seq, Step: step,
			SrcPathDigest: srcDigest, DstPathDigest: dstDigest,
			SrcSHA256: srcSHA, Gen: 1, ReinitFrom: reinitFrom,
		}
		if err := appendJournalRecordDurable(jpath, vrk, r); err != nil {
			return err
		}
		if hooks != nil && hooks.AfterStep != nil {
			return hooks.AfterStep(step, leafDir, txnID)
		}
		return nil
	}
	rollbackOnError := func(cause error) (string, error) {
		// Only auto-rollback when verifiable Row 1 holds (C-02 / C-04-B).
		if assess := ClassifyMigrationRecovery(leafDir, vrk); assess.Row == RecoveryRow1Rollback {
			_ = os.RemoveAll(staging)
			_ = recStep(StepRolledBack)
			if reinitFrom != "" {
				_ = brand.AtomicRenameDurable(jpath, rolledBackArchivePath(leafDir, txnID))
			}
		}
		return txnID, cause
	}

	if err := recStep(StepBegin); err != nil {
		return txnID, err
	}
	if err := copyTreeToStaging(srcDir, staging); err != nil {
		return rollbackOnError(err)
	}
	if err := recStep(StepCopied); err != nil {
		return rollbackOnError(err)
	}
	gotSHA, _, _, err := snapshotTreeStats(staging)
	if err != nil || gotSHA != srcSHA {
		return rollbackOnError(errors.New("staging tree SHA-256 mismatch"))
	}
	if err := recStep(StepVerified); err != nil {
		return rollbackOnError(err)
	}

	// Vault seal + mandatory read-back decrypt verification (T-MT-07 / T-V-07).
	if hooks != nil && hooks.FailVaultSeal != nil {
		if err := hooks.FailVaultSeal(); err != nil {
			return rollbackOnError(fmt.Errorf("%w: %v", ErrMigrationVaultSeal, err))
		}
	}
	sealPayload := []byte("tongtou-vault-seal:" + txnID + ":" + srcSHA)
	sealed, err := SealWithVRK(vrk, sealPayload, []byte(txnID))
	if err != nil {
		return rollbackOnError(fmt.Errorf("%w: %v", ErrMigrationVaultSeal, err))
	}
	sealedPath := filepath.Join(staging, ".vault_seal.bin")
	if err := writeFileAtomicDurable(sealedPath, sealed, 0o600); err != nil {
		return rollbackOnError(err)
	}
	readBack, err := os.ReadFile(sealedPath)
	if err != nil {
		return rollbackOnError(err)
	}
	opened, err := OpenWithVRK(vrk, readBack, []byte(txnID))
	if err != nil || string(opened) != string(sealPayload) {
		return rollbackOnError(ErrMigrationVaultSeal)
	}
	if err := recStep(StepVaultSealed); err != nil {
		return rollbackOnError(err)
	}

	// Write authoritative anchor and leaf metadata inside staging BEFORE commit rename.
	anchor := MigrateAnchor{
		TxnID: txnID, SrcPath: filepath.Clean(srcDir), SrcPathDigest: srcDigest,
		SrcSHA256: srcSHA, SrcSize: srcSize, SrcMtimeUnix: srcMtime,
		SrcGen: 1, CommittedAt: time.Now().UTC().Unix(),
	}
	aMAC, err := computeAnchorMAC(vrk, anchor)
	if err != nil {
		return rollbackOnError(err)
	}
	anchor.MAC = aMAC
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
			return txnID, err // simulate crash before rename without running rollback
		}
	}
	// SINGLE COMMIT POINT: same-volume atomic durable rename staging -> <leaf>/state.
	if err := brand.AtomicRenameDurable(staging, stateDir); err != nil {
		return rollbackOnError(err)
	}
	if hooks != nil && hooks.AfterRename != nil {
		if err := hooks.AfterRename(stateDir, txnID); err != nil {
			return txnID, err // simulate crash after rename before committed record
		}
	}
	if err := recStep(StepCommitted); err != nil {
		return txnID, err
	}
	if err := PostCommitIdempotentCleanup(leafDir, srcDir, vrk, txnID); err != nil {
		return txnID, err
	}
	return txnID, nil
}

// PostCommitIdempotentCleanup executes ONLY the 3 allowed idempotent actions
// after committed (Plan V3.6 §2.4, T-MT-09):
// (a) best-effort read-only tombstone at old location (failure never Halts),
// (b) delete staging leftovers, (c) append closed if not yet closed.
func PostCommitIdempotentCleanup(leafDir, srcDir string, vrk []byte, txnID string) error {
	if srcDir != "" {
		tomb := filepath.Join(srcDir, migrateTombstoneFilename)
		content := fmt.Sprintf("migrated_txn=%s\nreadonly_hint=true\n", txnID)
		_ = os.WriteFile(tomb, []byte(content), 0o444) // best-effort only; never authoritative
	}
	_ = os.RemoveAll(stagingDirPath(leafDir, txnID))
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
