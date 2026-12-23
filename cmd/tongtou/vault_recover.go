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

// archiveExistingVault moves all non-archive files inside <leaf>/vault/ into
// <leaf>/vault/archive-<timestamp>/ without deleting any prior ciphertext.
func archiveExistingVault(leafDir string, ts time.Time) (string, error) {
	vdir := vaultDirPath(leafDir)
	entries, err := os.ReadDir(vdir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	var toMove []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "archive-") {
			continue
		}
		toMove = append(toMove, e.Name())
	}
	if len(toMove) == 0 {
		return "", nil
	}
	archDir := filepath.Join(vdir, fmt.Sprintf("archive-%s", ts.UTC().Format("20060102T150405.000000000Z")))
	if err := os.MkdirAll(archDir, 0o700); err != nil {
		return "", err
	}
	for _, name := range toMove {
		src := filepath.Join(vdir, name)
		dst := filepath.Join(archDir, name)
		if err := brand.AtomicRenameDurable(src, dst); err != nil {
			return "", err
		}
	}
	if err := brand.SyncDir(vdir); err != nil {
		return "", err
	}
	return archDir, nil
}

// RecoverVaultRebuild archives existing Vault ciphertext/header into
// <leaf>/vault/archive-<timestamp>/ and creates a new empty Vault.
// Zero disk writes occur unless confirm == true (Plan V3.6 §3.3 & §6.4).
func RecoverVaultRebuild(leafDir, newPassphrase string, iterations int, confirm bool, now func() time.Time) (string, []byte, error) {
	if !confirm {
		return "", nil, ErrVaultConfirmNeeded
	}
	if newPassphrase == "" {
		return "", nil, errors.New("new passphrase required for vault rebuild")
	}
	if now == nil {
		now = time.Now
	}
	archDir, err := archiveExistingVault(leafDir, now())
	if err != nil {
		return "", nil, err
	}
	vrk, err := InitVaultWithState(leafDir, newPassphrase, iterations, now)
	if err != nil {
		return archDir, nil, err
	}
	return archDir, vrk, nil
}

// RecoverVaultImportBackup verifies the backup file and passphrase FIRST in
// memory; only after integrity succeeds (and confirm == true) does it archive
// the old vault and install the recovered VRK under newPassphrase.
func RecoverVaultImportBackup(leafDir, backupPath, backupPassphrase, newPassphrase string, iterations int, confirm bool, now func() time.Time) (string, []byte, error) {
	if !confirm {
		return "", nil, ErrVaultConfirmNeeded
	}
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
	archDir, err := archiveExistingVault(leafDir, now())
	if err != nil {
		zeroBytes(vrk)
		return "", nil, err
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

func runVaultCmd(args []string) int {
	if err := RejectInsecurePassphraseFlags(args); err != nil {
		fmt.Fprintf(os.Stderr, "tongtou vault: %v\n", err)
		return 1
	}
	if len(args) == 0 || args[0] != "recover" {
		fmt.Fprintln(os.Stderr, "usage: tongtou vault recover [--leaf DIR] (--rebuild | --import FILE) --passphrase-fd N --confirm")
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
	var pass string
	var err error
	if *passFD >= 0 {
		pass, err = ReadPassphraseFromFD(*passFD)
	} else {
		pass, err = ReadPassphraseFromReader(os.Stdin)
	}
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
