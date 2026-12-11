package evidence

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	DomainEvidenceManifestV2 = "TONGTOU_EVIDENCE_MANIFEST_V2\n"
	DomainPolicySnapshotV2   = "TONGTOU_POLICY_SNAPSHOT_V2\n"
	DomainReviewVoteV2       = "TONGTOU_REVIEW_VOTE_V2\n"
)

// These pins must come from trusted deployment configuration, never from a pack.
// An unset pin leaves V2 official verdicts unavailable. The complete digest is
// checked before any anchor field can influence signature verification.
var PinnedTrustAnchorPath string
var PinnedTrustAnchorSHA256 string

// TrustAnchor contains only the keys and metadata needed to verify evidence.
type TrustAnchor struct {
	SchemaVer              string `json:"schema_ver"`
	TaskID                 string `json:"task_id"`
	OwnerPubKeyHex         string `json:"owner_pubkey_hex"`
	OwnerPubKeySHA256      string `json:"owner_pubkey_sha256"`
	CapabilityPubKeyHex    string `json:"capability_pubkey_hex"`
	CapabilityPubKeySHA256 string `json:"capability_pubkey_sha256"`
	KeyTier                string `json:"key_tier"`
	OSIsolationStatus      string `json:"os_isolation_status"`
	IssuedAtUTC            string `json:"issued_at_utc"`
}

func domainDigest(domain string, canonical []byte) ([sha256.Size]byte, error) {
	var empty [sha256.Size]byte
	switch domain {
	case DomainEvidenceManifestV2, DomainPolicySnapshotV2, DomainReviewVoteV2:
	default:
		return empty, errors.New("unsupported signature domain")
	}
	if len(canonical) == 0 {
		return empty, errors.New("empty canonical payload")
	}
	h := sha256.New()
	h.Write([]byte(domain))
	h.Write(canonical)
	var digest [sha256.Size]byte
	copy(digest[:], h.Sum(nil))
	return digest, nil
}

// SignDomainPayload signs a SHA-256 digest bound to an allowlisted domain.
func SignDomainPayload(domain string, canonical []byte, key ed25519.PrivateKey) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Ed25519 private key")
	}
	digest, err := domainDigest(domain, canonical)
	if err != nil {
		return nil, err
	}
	return ed25519.Sign(key, digest[:]), nil
}

func VerifyDomainPayload(domain string, canonical, signature []byte, key ed25519.PublicKey) error {
	if len(key) != ed25519.PublicKeySize || len(signature) != ed25519.SignatureSize {
		return errors.New("missing or invalid Ed25519 key or signature")
	}
	digest, err := domainDigest(domain, canonical)
	if err != nil {
		return err
	}
	if !ed25519.Verify(key, digest[:], signature) {
		return errors.New("Ed25519 signature verification failed")
	}
	return nil
}

// TrustedOwnerKey reads a pinned, strict JSON anchor and validates both key hashes.
func TrustedOwnerKey(anchorPath string) (ed25519.PublicKey, error) {
	if anchorPath == "" || PinnedTrustAnchorPath == "" || len(PinnedTrustAnchorSHA256) != sha256.Size*2 ||
		subtle.ConstantTimeCompare([]byte(anchorPath), []byte(PinnedTrustAnchorPath)) != 1 {
		return nil, errors.New("missing or mismatched trust anchor pin")
	}
	before, err := os.Lstat(anchorPath)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > 64*1024 {
		return nil, errors.New("invalid trust anchor file")
	}
	f, err := os.Open(anchorPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		return nil, errors.New("trust anchor changed during open")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 64*1024+1))
	if err != nil || len(raw) > 64*1024 {
		return nil, errors.New("invalid trust anchor size")
	}
	sum := sha256.Sum256(raw)
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(PinnedTrustAnchorSHA256)) != 1 {
		return nil, errors.New("trust anchor hash mismatch")
	}
	if err := rejectDuplicateKeys(raw); err != nil {
		return nil, err
	}
	var anchor TrustAnchor
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&anchor); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("trailing trust anchor data")
	}
	if anchor.SchemaVer != "v1" || (anchor.KeyTier != "DEV_TEST_ONLY_NON_PRODUCTION" && anchor.KeyTier != "OWNER_KEYCHAIN_ISOLATED_MACOS") {
		return nil, errors.New("invalid trust anchor version or tier")
	}
	owner, err := checkedAnchorKey(anchor.OwnerPubKeyHex, anchor.OwnerPubKeySHA256)
	if err != nil {
		return nil, fmt.Errorf("owner key: %w", err)
	}
	if _, err := checkedAnchorKey(anchor.CapabilityPubKeyHex, anchor.CapabilityPubKeySHA256); err != nil {
		return nil, fmt.Errorf("capability key: %w", err)
	}
	return owner, nil
}

func checkedAnchorKey(encoded, expectedHash string) (ed25519.PublicKey, error) {
	key, err := hex.DecodeString(encoded)
	if err != nil || len(key) != ed25519.PublicKeySize || hex.EncodeToString(key) != encoded || len(expectedHash) != sha256.Size*2 {
		return nil, errors.New("invalid key encoding")
	}
	sum := sha256.Sum256(key)
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(expectedHash)) != 1 {
		return nil, errors.New("key fingerprint mismatch")
	}
	return ed25519.PublicKey(key), nil
}
