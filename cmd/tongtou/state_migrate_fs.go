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
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

func isReservedMigrateName(name string) bool {
	switch name {
	case migrateAnchorFilename, stateMetaFilename, sealedManifestFilename, ".vault_seal.bin":
		return true
	}
	return strings.HasSuffix(name, sealedFileSuffix)
}

func newTxnID() (string, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func isValidTxnID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16 && id == strings.ToLower(id)
}

func digestStringSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func computeRecordMACBytes(vrk []byte, rec MigrateJournalRecord) ([]byte, error) {
	txnBytes, err := hex.DecodeString(rec.TxnID)
	if err != nil || len(txnBytes) != 16 {
		return nil, errors.New("invalid 16-byte hex txn_id")
	}
	key, err := DeriveMigrateTxnKey(vrk, txnBytes)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(key)
	m := hmac.New(sha256.New, key)
	canon := fmt.Sprintf("txn=%s|seq=%d|step=%s|src=%s|dst=%s|sha=%s|gen=%d|rseq=%d|reinit=%s",
		rec.TxnID, rec.Seq, rec.Step, rec.SrcPathDigest, rec.DstPathDigest, rec.SrcSHA256, rec.Gen, rec.ReinitSeq, rec.ReinitFrom)
	m.Write([]byte(canon))
	return m.Sum(nil), nil
}

func computeAnchorMACBytes(vrk []byte, a MigrateAnchor) ([]byte, error) {
	txnBytes, err := hex.DecodeString(a.TxnID)
	if err != nil || len(txnBytes) != 16 {
		return nil, errors.New("invalid 16-byte hex txn_id in anchor")
	}
	key, err := DeriveSplitAnchorKey(vrk, txnBytes)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(key)
	m := hmac.New(sha256.New, key)
	// Include concrete SrcPath inside MAC so SrcPath cannot be redirected without VRK (B6 / F1-09).
	canon := fmt.Sprintf("txn=%s|srcpath=%s|path=%s|sha=%s|size=%d|mtime=%d|gen=%d|ts=%d",
		a.TxnID, a.SrcPath, a.SrcPathDigest, a.SrcSHA256, a.SrcSize, a.SrcMtimeUnix, a.SrcGen, a.CommittedAt)
	m.Write([]byte(canon))
	return m.Sum(nil), nil
}

func appendJournalRecordDurable(journalPath string, vrk []byte, rec MigrateJournalRecord) error {
	macBytes, err := computeRecordMACBytes(vrk, rec)
	if err != nil {
		return err
	}
	rec.MAC = hex.EncodeToString(macBytes)
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o700); err != nil {
		return err
	}
	st, stErr := os.Lstat(journalPath)
	if stErr != nil && !errors.Is(stErr, os.ErrNotExist) {
		return fmt.Errorf("inspect migration journal: %w", stErr)
	}
	created := errors.Is(stErr, os.ErrNotExist)
	var origSize int64
	openFlags := os.O_APPEND | os.O_WRONLY
	if created {
		openFlags = os.O_CREATE | os.O_EXCL | os.O_WRONLY
	} else {
		if !st.Mode().IsRegular() {
			return errors.New("migration journal is not a regular file")
		}
		origSize = st.Size()
	}
	f, err := os.OpenFile(journalPath, openFlags, 0o600)
	if err != nil {
		return err
	}
	rollbackAppend := func(cause error) error {
		var rollErr error
		if created {
			rollErr = errors.Join(f.Close(), os.Remove(journalPath))
		} else {
			tErr := f.Truncate(origSize)
			var sErr error
			if tErr == nil {
				sErr = f.Sync()
			}
			rollErr = errors.Join(tErr, sErr, f.Close())
		}
		return errors.Join(cause, rollErr)
	}
	if _, err := f.Write(line); err != nil {
		return rollbackAppend(err)
	}
	if err := brand.SyncFile(f); err != nil {
		return rollbackAppend(err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	return brand.SyncDir(filepath.Dir(journalPath))
}

func expectedTxnIDFromFilename(path string) (string, bool) {
	base := filepath.Base(path)
	if strings.HasPrefix(base, "txn-") && strings.HasSuffix(base, ".journal") {
		id := strings.TrimSuffix(strings.TrimPrefix(base, "txn-"), ".journal")
		return id, isValidTxnID(id)
	}
	if strings.HasPrefix(base, "archive-") && strings.HasSuffix(base, ".journal") {
		trim := strings.TrimSuffix(strings.TrimPrefix(base, "archive-"), ".journal")
		trim = strings.TrimSuffix(trim, "-rolledback")
		trim = strings.TrimSuffix(trim, "-aborted")
		return trim, isValidTxnID(trim)
	}
	return "", false
}

func verifyJournalFile(path string, vrk []byte) ([]MigrateJournalRecord, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Size() <= 0 || info.Size() > maxJournalFileBytes {
		return nil, errors.New("invalid or oversized migration journal")
	}
	wantID, ok := expectedTxnIDFromFilename(path)
	if !ok {
		return nil, errors.New("migration journal filename does not carry valid 16-byte txn_id")
	}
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
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			return nil, errors.New("unexpected blank line in migration journal")
		}
		var r MigrateJournalRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("malformed journal line: %w", err)
		}
		if r.Seq != expectedSeq || r.TxnID != wantID || !isValidTxnID(r.TxnID) {
			return nil, errors.New("invalid journal sequence or txn_id mismatch with filename")
		}
		if expectedSeq == 1 && r.Step != StepBegin {
			return nil, errors.New("journal must begin with begin step")
		}
		if len(recs) > 0 {
			first := recs[0]
			if r.SrcPathDigest != first.SrcPathDigest || r.DstPathDigest != first.DstPathDigest ||
				r.SrcSHA256 != first.SrcSHA256 || r.ReinitFrom != first.ReinitFrom || r.ReinitSeq != first.ReinitSeq {
				return nil, errors.New("immutable journal metadata changed across records")
			}
		}
		gotMAC, err := hex.DecodeString(r.MAC)
		if err != nil || len(gotMAC) != sha256.Size {
			return nil, errors.New("malformed journal MAC")
		}
		wantMAC, err := computeRecordMACBytes(vrk, r)
		if err != nil || !hmac.Equal(wantMAC, gotMAC) {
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
	if a.SrcPath == "" || digestStringSHA256(a.SrcPath) != a.SrcPathDigest {
		return nil, errors.New("migrate.anchor src_path digest mismatch")
	}
	gotMAC, err := hex.DecodeString(a.MAC)
	if err != nil || len(gotMAC) != sha256.Size {
		return nil, errors.New("malformed migrate.anchor MAC")
	}
	wantMAC, err := computeAnchorMACBytes(vrk, a)
	if err != nil || !hmac.Equal(wantMAC, gotMAC) {
		return nil, errors.New("migrate.anchor MAC mismatch")
	}
	return &a, nil
}

func canonicalNonOverlappingSrc(srcDir, leafDir string) (string, error) {
	if strings.TrimSpace(srcDir) == "" {
		return "", errors.New("source directory required")
	}
	absSrc, err := filepath.Abs(srcDir)
	if err != nil {
		return "", err
	}
	if eval, eErr := filepath.EvalSymlinks(absSrc); eErr == nil {
		absSrc = eval
	}
	info, err := os.Lstat(absSrc)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("source must be an existing real directory")
	}
	absLeaf, err := filepath.Abs(leafDir)
	if err != nil {
		return "", err
	}
	if eval, eErr := filepath.EvalSymlinks(absLeaf); eErr == nil {
		absLeaf = eval
	}
	sep := string(filepath.Separator)
	if absSrc == absLeaf || strings.HasPrefix(absSrc+sep, absLeaf+sep) || strings.HasPrefix(absLeaf+sep, absSrc+sep) {
		return "", ErrMigrationOverlap
	}
	return absSrc, nil
}

func archiveReadOnlyJournal(srcPath, dstPath string) error {
	if _, err := os.Lstat(dstPath); err == nil {
		return fmt.Errorf("archive journal already exists: %s", filepath.Base(dstPath))
	}
	if err := brand.AtomicRenameDurable(srcPath, dstPath); err != nil {
		return err
	}
	if err := os.Chmod(dstPath, 0o400); err != nil {
		return err
	}
	return brand.SyncDir(filepath.Dir(dstPath))
}

func snapshotTreeStats(root string, rejectReserved bool) (shaHex string, totalSize int64, maxMtime int64, err error) {
	var files []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || p == root {
			return wErr
		}
		rel, rErr := filepath.Rel(root, p)
		if rErr != nil {
			return rErr
		}
		slashRel := filepath.ToSlash(rel)
		if slashRel == migrateTombstoneFilename && !d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("symlink not allowed in state tree")
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return errors.New("non-regular file not allowed in state tree")
		}
		if rejectReserved && isReservedMigrateName(d.Name()) {
			return fmt.Errorf("%w: %s", ErrMigrationReserved, slashRel)
		}
		files = append(files, slashRel)
		return nil
	})
	if err != nil {
		return "", 0, 0, err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, rel := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		info, sErr := os.Lstat(full)
		if sErr != nil || !info.Mode().IsRegular() {
			return "", 0, 0, errors.New("source changed or became non-regular during snapshot")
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
		if wErr != nil || p == srcDir {
			return wErr
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		if filepath.ToSlash(rel) == migrateTombstoneFilename && !d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("symlink not allowed during migration copy")
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return errors.New("non-regular file not allowed during migration copy")
		}
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("source file changed to non-regular during copy")
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return writeFileAtomicDurable(target, data, 0o600)
	})
}

func sealStagingRealData(stagingDir string, vrk []byte, txnID string) ([]SealedFileEntry, error) {
	var rels []string
	err := filepath.WalkDir(stagingDir, func(p string, d os.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() {
			return wErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("symlink inside staging rejected")
		}
		rel, err := filepath.Rel(stagingDir, p)
		if err != nil {
			return err
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(rels)
	manifest := make([]SealedFileEntry, 0, len(rels))
	for _, rel := range rels {
		origPath := filepath.Join(stagingDir, filepath.FromSlash(rel))
		plain, err := os.ReadFile(origPath)
		if err != nil {
			return nil, err
		}
		plainSum := sha256.Sum256(plain)
		aad := []byte("tongtou-state-file:" + txnID + ":" + rel)
		sealed, err := SealWithVRK(vrk, plain, aad)
		if err != nil {
			return nil, err
		}
		sealedPath := origPath + sealedFileSuffix
		if err := writeFileAtomicDurable(sealedPath, sealed, 0o600); err != nil {
			return nil, err
		}
		rb, err := os.ReadFile(sealedPath)
		if err != nil {
			return nil, err
		}
		opened, err := OpenWithVRK(vrk, rb, aad)
		if err != nil {
			return nil, fmt.Errorf("%w: read-back decrypt %s: %v", ErrMigrationVaultSeal, rel, err)
		}
		openSum := sha256.Sum256(opened)
		if !hmac.Equal(openSum[:], plainSum[:]) {
			return nil, fmt.Errorf("%w: read-back digest mismatch for %s", ErrMigrationVaultSeal, rel)
		}
		if err := os.Remove(origPath); err != nil {
			return nil, err
		}
		sealedSum := sha256.Sum256(rb)
		manifest = append(manifest, SealedFileEntry{
			RelPath:      rel,
			PlainSHA256:  hex.EncodeToString(plainSum[:]),
			SealedSHA256: hex.EncodeToString(sealedSum[:]),
			PlainSize:    int64(len(plain)),
		})
	}
	mRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomicDurable(filepath.Join(stagingDir, sealedManifestFilename), append(mRaw, '\n'), 0o600); err != nil {
		return nil, err
	}
	return manifest, nil
}
