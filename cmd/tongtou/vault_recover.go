package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

const vaultMaxBackupBytes = 64 * 1024

var ErrVaultBackupMismatch = errors.New("vault backup VRK does not match existing leaf state anchor")

// ExportVaultBackup exports an encrypted backup of the in-memory VRK sealed
// under backupPassphrase.
func ExportVaultBackup(vrk []byte, backupPassphrase string, iterations int, outPath string) error {
	if len(vrk) != vaultKeyBytes {
		return errors.New("invalid VRK length")
	}
	if iterations == 0 {
		iterations = vaultDefaultPBKDF2Iter
	}
	salt := make([]byte, vaultSaltBytes)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return err
	}
	kek, err := deriveVaultKEK(backupPassphrase, salt, iterations)
	if err != nil {
		return err
	}
	defer zeroBytes(kek)

	block, err := aes.NewCipher(kek)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, vaultGCMNonceBytes)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	ct := gcm.Seal(nil, nonce, vrk, []byte(vaultBackupKeyInfo))
	bk := VaultBackup{
		SchemaVersion: vaultBackupSchemaVersion,
		SaltB64:       base64.StdEncoding.EncodeToString(salt),
		Iterations:    iterations,
		NonceB64:      base64.StdEncoding.EncodeToString(nonce),
		CiphertextB64: base64.StdEncoding.EncodeToString(ct),
		ExportedUnix:  time.Now().UTC().Unix(),
	}
	raw, err := json.MarshalIndent(bk, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFileAtomicDurable(outPath, raw, 0o600)
}

func openVaultBackup(backupPath, backupPassphrase string) ([]byte, error) {
	info, err := os.Lstat(backupPath)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Size() > vaultMaxBackupBytes {
		return nil, ErrVaultCorrupt
	}
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		return nil, err
	}
	var bk VaultBackup
	if err := json.Unmarshal(raw, &bk); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVaultCorrupt, err)
	}
	if bk.SchemaVersion != vaultBackupSchemaVersion || bk.Iterations < vaultMinPBKDF2Iter {
		return nil, ErrVaultCorrupt
	}
	salt, err := base64.StdEncoding.DecodeString(bk.SaltB64)
	if err != nil || len(salt) != vaultSaltBytes {
		return nil, ErrVaultCorrupt
	}
	nonce, err := base64.StdEncoding.DecodeString(bk.NonceB64)
	if err != nil || len(nonce) != vaultGCMNonceBytes {
		return nil, ErrVaultCorrupt
	}
	ct, err := base64.StdEncoding.DecodeString(bk.CiphertextB64)
	if err != nil || len(ct) == 0 {
		return nil, ErrVaultCorrupt
	}
	kek, err := deriveVaultKEK(backupPassphrase, salt, bk.Iterations)
	if err != nil {
		return nil, ErrVaultAuthFailed
	}
	defer zeroBytes(kek)

	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	vrk, err := gcm.Open(nil, nonce, ct, []byte(vaultBackupKeyInfo))
	if err != nil || len(vrk) != vaultKeyBytes {
		zeroBytes(vrk)
		return nil, ErrVaultAuthFailed
	}
	return vrk, nil
}

// createUniqueArchiveDir creates an exclusive archive directory under
// <leaf>/vault/archive-<timestamp>[-n]/ so prior archives are never overwritten (F1-14).
func createUniqueArchiveDir(vdir string, ts time.Time) (string, error) {
	if err := os.MkdirAll(vdir, 0o700); err != nil {
		return "", err
	}
	base := fmt.Sprintf("archive-%s", ts.UTC().Format("20060102T150405.000000000Z"))
	for i := 0; i < 100; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		cand := filepath.Join(vdir, name)
		err := os.Mkdir(cand, 0o700)
		if err == nil {
			if sErr := brand.SyncDir(vdir); sErr != nil {
				return "", sErr
			}
			return cand, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", errors.New("exhausted unique archive directory names")
}

// archiveVaultGeneration moves prior vault header/state and (on rebuild) stale
// encrypted state/migrate artifacts under <leaf>/vault/archive-<ts>/ without
// deleting any prior ciphertext so a rebuilt empty Vault never mixes keys (F1-14).
func archiveVaultGeneration(leafDir string, includeStateAndMigrate bool, ts time.Time) (string, error) {
	vdir := vaultDirPath(leafDir)
	var vaultItems []string
	if entries, err := os.ReadDir(vdir); err == nil {
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "archive-") {
				vaultItems = append(vaultItems, e.Name())
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	hasState := false
	if includeStateAndMigrate {
		if _, err := os.Lstat(leafStateDirPath(leafDir)); err == nil {
			hasState = true
		}
	}
	hasMigrate := false
	if includeStateAndMigrate {
		if _, err := os.Lstat(migrateDirPath(leafDir)); err == nil {
			hasMigrate = true
		}
	}
	if len(vaultItems) == 0 && !hasState && !hasMigrate {
		return "", nil
	}
	archDir, err := createUniqueArchiveDir(vdir, ts)
	if err != nil {
		return "", err
	}
	for _, name := range vaultItems {
		if err := brand.AtomicRenameDurable(filepath.Join(vdir, name), filepath.Join(archDir, name)); err != nil {
			return archDir, err
		}
	}
	if hasState {
		if err := brand.AtomicRenameDurable(leafStateDirPath(leafDir), filepath.Join(archDir, "prev-state")); err != nil {
			return archDir, err
		}
	}
	if hasMigrate {
		if err := brand.AtomicRenameDurable(migrateDirPath(leafDir), filepath.Join(archDir, "prev-migrate")); err != nil {
			return archDir, err
		}
	}
	return archDir, nil
}

// RecoverVaultRebuild archives existing Vault header, stale encrypted state,
// and migration logs under <leaf>/vault/archive-<timestamp>/ (zero deletion!)
// and initializes a clean new empty Vault (Plan V3.6 §3.3, F1-04 / F1-08 / F1-14).
func RecoverVaultRebuild(leafDir, newPassphrase string, iterations int, confirm bool, now func() time.Time) (string, []byte, error) {
	if !confirm {
		return "", nil, ErrVaultConfirmNeeded
	}
	if newPassphrase == "" {
		return "", nil, errors.New("new passphrase required for vault rebuild")
	}
	if err := brand.EnsureProtectedLeaf(leafDir); err != nil {
		return "", nil, err
	}
	lockFile, err := brand.LockExclusiveFile(leafExclusiveLockPath(leafDir))
	if err != nil {
		return "", nil, err
	}
	defer lockFile.Close()
	if now == nil {
		now = time.Now
	}
	archDir, err := archiveVaultGeneration(leafDir, true, now())
	if err != nil {
		return archDir, nil, err
	}
	vrk, err := initVaultWithStateLocked(leafDir, newPassphrase, iterations, now)
	if err != nil {
		return archDir, nil, err
	}
	return archDir, vrk, nil
}

// RecoverVaultImportBackup verifies the backup file, passphrase, and (if
// <leaf>/state exists) anchor/library compatibility FIRST in memory; only after
// full verification does it archive the old vault header and install the VRK (F1-14).
func RecoverVaultImportBackup(leafDir, backupPath, backupPassphrase, newPassphrase string, iterations int, confirm bool, now func() time.Time) (string, []byte, error) {
	if !confirm {
		return "", nil, ErrVaultConfirmNeeded
	}
	if err := brand.EnsureProtectedLeaf(leafDir); err != nil {
		return "", nil, err
	}
	lockFile, err := brand.LockExclusiveFile(leafExclusiveLockPath(leafDir))
	if err != nil {
		return "", nil, err
	}
	defer lockFile.Close()

	if newPassphrase == "" {
		newPassphrase = backupPassphrase
	}
	if iterations == 0 {
		iterations = vaultDefaultPBKDF2Iter
	}
	if now == nil {
		now = time.Now
	}
	vrk, err := openVaultBackup(backupPath, backupPassphrase)
	if err != nil {
		return "", nil, err
	}
	// Verify backup VRK matches existing <leaf>/state anchor if state is present (F1-14).
	if info, stErr := os.Lstat(leafStateDirPath(leafDir)); stErr == nil && info.IsDir() {
		if _, aErr := readAndVerifyAnchor(leafDir, vrk); aErr != nil {
			zeroBytes(vrk)
			return "", nil, fmt.Errorf("%w: %v", ErrVaultBackupMismatch, aErr)
		}
	}
	salt := make([]byte, vaultSaltBytes)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		zeroBytes(vrk)
		return "", nil, err
	}
	hdr, err := buildVaultHeader(vrk, newPassphrase, salt, iterations)
	if err != nil {
		zeroBytes(vrk)
		return "", nil, err
	}
	archDir, err := archiveVaultGeneration(leafDir, false, now())
	if err != nil {
		zeroBytes(vrk)
		return archDir, nil, err
	}
	if err := writeVaultHeaderDurable(leafDir, hdr); err != nil {
		zeroBytes(vrk)
		return archDir, nil, err
	}
	st := VaultUnlockState{LastObservedUnix: now().UTC().Unix()}
	if err := saveUnlockStateDurable(leafDir, st); err != nil {
		zeroBytes(vrk)
		return archDir, nil, err
	}
	return archDir, vrk, nil
}

const vaultUsage = `usage: tongtou vault recover [--leaf DIR] (--rebuild | --import FILE) [--passphrase-fd N] --confirm
  --rebuild   Archive prior Vault header/ciphertext under <leaf>/vault/archive-<ts>/ and create a new empty Vault (prior ciphertext is NOT deleted and cannot be decrypted with the new key).
  --import    Verify encrypted backup integrity and library compatibility first, then restore Vault key.
  --confirm   Required explicit confirmation before any write; zero disk writes occur without --confirm.
`

func runVaultCmd(args []string) int {
	if err := RejectInsecurePassphraseFlags(args); err != nil {
		fmt.Fprintf(os.Stderr, "tongtou vault: %v\n", err)
		return 1
	}
	if len(args) == 0 || isHelpArg(args) || (len(args) == 2 && args[0] == "recover" && isHelpArg(args[1:])) {
		fmt.Fprint(os.Stdout, vaultUsage)
		if len(args) == 0 {
			return 1
		}
		return 0
	}
	if args[0] != "recover" {
		fmt.Fprint(os.Stderr, vaultUsage)
		return 1
	}
	fs := flag.NewFlagSet("vault recover", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	leaf := fs.String("leaf", "", "protected state leaf directory")
	rebuild := fs.Bool("rebuild", false, "archive old ciphertext and create a new empty Vault")
	importFile := fs.String("import", "", "verified Vault backup file to import")
	passFD := fs.Int("passphrase-fd", -1, "inherited file descriptor carrying passphrase (non-argv, non-env)")
	confirm := fs.Bool("confirm", false, "explicit user confirmation required before any write")
	if err := fs.Parse(args[1:]); err != nil {
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "tongtou vault recover: unexpected positional arguments: %v\n", fs.Args())
		return 1
	}
	if !*confirm {
		fmt.Fprintf(os.Stderr, "tongtou vault recover: %v\n", ErrVaultConfirmNeeded)
		return 1
	}
	if (*rebuild && *importFile != "") || (!*rebuild && *importFile == "") {
		fmt.Fprintln(os.Stderr, "tongtou vault recover: choose exactly one of --rebuild or --import FILE")
		return 1
	}
	targetLeaf := *leaf
	if targetLeaf == "" {
		var err error
		targetLeaf, err = brand.DefaultStateLeaf("")
		if err != nil {
			fmt.Fprintf(os.Stderr, "tongtou vault recover: %v\n", err)
			return 1
		}
	}
	pass, err := AcquirePassphraseCLI(*passFD, "Vault passphrase: ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou vault recover: %v\n", err)
		return 1
	}
	if *rebuild {
		arch, vrk, rErr := RecoverVaultRebuild(targetLeaf, pass, 0, true, nil)
		zeroBytes(vrk)
		if rErr != nil {
			fmt.Fprintf(os.Stderr, "tongtou vault recover: %v\n", rErr)
			return 1
		}
		fmt.Fprintf(os.Stdout, "vault rebuilt (archived=%q)\n", arch)
		return 0
	}
	arch, vrk, rErr := RecoverVaultImportBackup(targetLeaf, *importFile, pass, pass, 0, true, nil)
	zeroBytes(vrk)
	if rErr != nil {
		fmt.Fprintf(os.Stderr, "tongtou vault recover: %v\n", rErr)
		return 1
	}
	fmt.Fprintf(os.Stdout, "vault restored from backup (archived=%q)\n", arch)
	return 0
}
