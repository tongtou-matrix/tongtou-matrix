package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

const (
	vaultSchemaVersion       = 1
	vaultSaltBytes           = 16
	vaultKeyBytes            = 32
	vaultGCMNonceBytes       = 12
	vaultDefaultPBKDF2Iter   = 600000 // provisional baseline per EG-11
	vaultMinPBKDF2Iter       = 100000
	vaultHeaderFilename      = "header.json"
	vaultUnlockStateFilename = "unlock.state"
	vaultDEKInfo             = "tongtou/vault-dek/v1"
	vaultHeaderMACInfo       = "tongtou/vault-header-mac/v1"
	vaultMigrateTxnMACInfo   = "tongtou/migrate-txn/v1"
	vaultSplitAnchorMACInfo  = "tongtou/split-anchor/v1"
	vaultBackupSchemaVersion = 1
	vaultBackupKeyInfo       = "tongtou/vault-backup/v1"
	vaultMaxHeaderBytes      = 16 * 1024
)

var (
	ErrVaultNotInitialized = errors.New("vault not initialized")
	ErrVaultAlreadyExists  = errors.New("vault header already exists; refusing to overwrite")
	ErrVaultCorrupt        = errors.New("vault header missing or corrupted")
	ErrVaultAuthFailed     = errors.New("vault passphrase verification failed")
	ErrVaultHalted         = errors.New("vault halted: unlock refused")
	ErrVaultConfirmNeeded  = errors.New("explicit user confirmation required before vault recovery writes")
)

// VaultHeader stores only salt, iteration count, wrapped VRK, and header MAC.
// KEK, VRK, and DEK are strictly memory-only and never written to disk.
type VaultHeader struct {
	Version        int    `json:"version"`
	KDF            string `json:"kdf"`
	SaltB64        string `json:"salt_b64"`
	Iterations     int    `json:"iterations"`
	NonceB64       string `json:"nonce_b64"`
	WrappedVRKB64  string `json:"wrapped_vrk_b64"`
	HeaderMACB64   string `json:"header_mac_b64"`
	CreatedAtUnix  int64  `json:"created_at_unix"`
	ProvisionalKDF bool   `json:"provisional_kdf"`
}

// VaultBackup is an encrypted portable backup of the Vault root key.
type VaultBackup struct {
	SchemaVersion int    `json:"schema_version"`
	SaltB64       string `json:"salt_b64"`
	Iterations    int    `json:"iterations"`
	NonceB64      string `json:"nonce_b64"`
	CiphertextB64 string `json:"ciphertext_b64"`
	ExportedUnix  int64  `json:"exported_unix"`
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func vaultDirPath(leafDir string) string {
	return filepath.Join(leafDir, "vault")
}

func leafExclusiveLockPath(leafDir string) string {
	return filepath.Join(leafDir, "leaf.lock")
}

func vaultHeaderPath(leafDir string) string {
	return filepath.Join(vaultDirPath(leafDir), vaultHeaderFilename)
}

func vaultHeaderState(leafDir string) (exists bool, err error) {
	_, err = os.Lstat(vaultHeaderPath(leafDir))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func vaultHeaderExists(leafDir string) bool {
	ok, err := vaultHeaderState(leafDir)
	return ok && err == nil
}

func deriveVaultKEK(passphrase string, salt []byte, iterations int) ([]byte, error) {
	if passphrase == "" {
		return nil, errors.New("vault passphrase cannot be empty")
	}
	if len(salt) != vaultSaltBytes {
		return nil, errors.New("invalid vault salt length")
	}
	if iterations < vaultMinPBKDF2Iter {
		return nil, fmt.Errorf("PBKDF2 iterations %d below minimum %d", iterations, vaultMinPBKDF2Iter)
	}
	return pbkdf2.Key(sha256.New, passphrase, salt, iterations, vaultKeyBytes)
}

func computeVaultHeaderMAC(vrk []byte, h *VaultHeader) ([]byte, error) {
	macKey, err := hkdf.Key(sha256.New, vrk, nil, vaultHeaderMACInfo, vaultKeyBytes)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(macKey)
	mac := hmac.New(sha256.New, macKey)
	canonical := fmt.Sprintf("v=%d|kdf=%s|salt=%s|iter=%d|nonce=%s|wrap=%s|ts=%d|prov=%t",
		h.Version, h.KDF, h.SaltB64, h.Iterations, h.NonceB64, h.WrappedVRKB64, h.CreatedAtUnix, h.ProvisionalKDF)
	mac.Write([]byte(canonical))
	return mac.Sum(nil), nil
}

// DeriveVaultDEK derives the data encryption key from the in-memory VRK.
func DeriveVaultDEK(vrk []byte) ([]byte, error) {
	if len(vrk) != vaultKeyBytes {
		return nil, errors.New("invalid VRK length")
	}
	return hkdf.Key(sha256.New, vrk, nil, vaultDEKInfo, vaultKeyBytes)
}

// DeriveMigrateTxnKey derives an isolated per-transaction MAC key from VRK.
func DeriveMigrateTxnKey(vrk, txnID []byte) ([]byte, error) {
	if len(vrk) != vaultKeyBytes || len(txnID) == 0 {
		return nil, errors.New("invalid VRK or txn_id")
	}
	return hkdf.Key(sha256.New, vrk, txnID, vaultMigrateTxnMACInfo, vaultKeyBytes)
}

// DeriveSplitAnchorKey derives an isolated split-brain anchor MAC key from VRK.
func DeriveSplitAnchorKey(vrk, txnID []byte) ([]byte, error) {
	if len(vrk) != vaultKeyBytes || len(txnID) == 0 {
		return nil, errors.New("invalid VRK or txn_id")
	}
	return hkdf.Key(sha256.New, vrk, txnID, vaultSplitAnchorMACInfo, vaultKeyBytes)
}

// InitVault initializes a new passphrase-protected Vault under <leaf>/vault/
// using Go stdlib PBKDF2 + HKDF + AES-256-GCM (zero CGO, zero new modules).
// Strictly refuses to overwrite an existing Vault header (B3 / F1-03).
func InitVault(leafDir, passphrase string, iterations int) ([]byte, error) {
	if iterations == 0 {
		iterations = vaultDefaultPBKDF2Iter
	}
	if err := brand.EnsureProtectedLeaf(leafDir); err != nil {
		return nil, err
	}
	exists, stErr := vaultHeaderState(leafDir)
	if stErr != nil {
		return nil, stErr
	}
	if exists {
		return nil, ErrVaultAlreadyExists
	}
	vdir := vaultDirPath(leafDir)
	if err := os.MkdirAll(vdir, 0o700); err != nil {
		return nil, err
	}
	if err := brand.SyncDir(leafDir); err != nil {
		return nil, err
	}
	salt := make([]byte, vaultSaltBytes)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	vrk := make([]byte, vaultKeyBytes)
	if _, err := io.ReadFull(rand.Reader, vrk); err != nil {
		return nil, err
	}
	hdr, err := buildVaultHeader(vrk, passphrase, salt, iterations)
	if err != nil {
		zeroBytes(vrk)
		return nil, err
	}
	if err := writeVaultHeaderDurable(leafDir, hdr); err != nil {
		zeroBytes(vrk)
		return nil, err
	}
	return vrk, nil
}

func buildVaultHeader(vrk []byte, passphrase string, salt []byte, iterations int) (*VaultHeader, error) {
	kek, err := deriveVaultKEK(passphrase, salt, iterations)
	if err != nil {
		return nil, err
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
	nonce := make([]byte, vaultGCMNonceBytes)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	wrapped := gcm.Seal(nil, nonce, vrk, []byte("tongtou/vrk/v1"))
	hdr := &VaultHeader{
		Version:        vaultSchemaVersion,
		KDF:            "pbkdf2-hmac-sha256",
		SaltB64:        base64.StdEncoding.EncodeToString(salt),
		Iterations:     iterations,
		NonceB64:       base64.StdEncoding.EncodeToString(nonce),
		WrappedVRKB64:  base64.StdEncoding.EncodeToString(wrapped),
		CreatedAtUnix:  time.Now().UTC().Unix(),
		ProvisionalKDF: iterations == vaultDefaultPBKDF2Iter,
	}
	mac, err := computeVaultHeaderMAC(vrk, hdr)
	if err != nil {
		return nil, err
	}
	hdr.HeaderMACB64 = base64.StdEncoding.EncodeToString(mac)
	return hdr, nil
}

func writeVaultHeaderDurable(leafDir string, hdr *VaultHeader) error {
	raw, err := json.MarshalIndent(hdr, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFileAtomicDurable(vaultHeaderPath(leafDir), raw, 0o600)
}

func readVaultHeader(leafDir string) (*VaultHeader, error) {
	p := vaultHeaderPath(leafDir)
	info, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrVaultNotInitialized
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Size() > vaultMaxHeaderBytes {
		return nil, ErrVaultCorrupt
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var hdr VaultHeader
	if err := json.Unmarshal(raw, &hdr); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVaultCorrupt, err)
	}
	if hdr.Version != vaultSchemaVersion || hdr.KDF != "pbkdf2-hmac-sha256" || hdr.Iterations < vaultMinPBKDF2Iter {
		return nil, ErrVaultCorrupt
	}
	return &hdr, nil
}

func unwrapVaultWithPassphrase(hdr *VaultHeader, passphrase string) ([]byte, error) {
	salt, err := base64.StdEncoding.DecodeString(hdr.SaltB64)
	if err != nil || len(salt) != vaultSaltBytes {
		return nil, ErrVaultCorrupt
	}
	nonce, err := base64.StdEncoding.DecodeString(hdr.NonceB64)
	if err != nil || len(nonce) != vaultGCMNonceBytes {
		return nil, ErrVaultCorrupt
	}
	wrapped, err := base64.StdEncoding.DecodeString(hdr.WrappedVRKB64)
	if err != nil || len(wrapped) == 0 {
		return nil, ErrVaultCorrupt
	}
	wantMAC, err := base64.StdEncoding.DecodeString(hdr.HeaderMACB64)
	if err != nil || len(wantMAC) != sha256.Size {
		return nil, ErrVaultCorrupt
	}
	kek, err := deriveVaultKEK(passphrase, salt, hdr.Iterations)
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
	vrk, err := gcm.Open(nil, nonce, wrapped, []byte("tongtou/vrk/v1"))
	if err != nil || len(vrk) != vaultKeyBytes {
		zeroBytes(vrk)
		return nil, ErrVaultAuthFailed
	}
	gotMAC, err := computeVaultHeaderMAC(vrk, hdr)
	if err != nil || !hmac.Equal(gotMAC, wantMAC) {
		zeroBytes(vrk)
		return nil, ErrVaultCorrupt
	}
	return vrk, nil
}

// SealWithVRK encrypts payload with the Vault DEK derived from VRK.
func SealWithVRK(vrk, plaintext, aad []byte) ([]byte, error) {
	dek, err := DeriveVaultDEK(vrk)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(dek)
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, vaultGCMNonceBytes)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(nonce)+len(plaintext)+gcm.Overhead())
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, plaintext, aad)
	return out, nil
}

// OpenWithVRK decrypts payload encrypted by SealWithVRK.
func OpenWithVRK(vrk, sealed, aad []byte) ([]byte, error) {
	if len(sealed) <= vaultGCMNonceBytes {
		return nil, ErrVaultCorrupt
	}
	dek, err := DeriveVaultDEK(vrk)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(dek)
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, sealed[:vaultGCMNonceBytes], sealed[vaultGCMNonceBytes:], aad)
}

// writeFileAtomicDurable writes data to a sibling temp file, fsyncs it,
// atomically renames to target, and fsyncs the parent directory.
func writeFileAtomicDurable(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := brand.SyncFile(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := brand.AtomicRenameDurable(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}
