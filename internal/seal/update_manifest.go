package seal

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	// UpdateManifestSchemaV2 is the Plan V3.6 §4.7 update manifest schema version.
	UpdateManifestSchemaV2 = "tongtou-update-v2"
	// MaxManifestValidityWindow is the §4.7 candidate 30-day maximum manifest window.
	MaxManifestValidityWindow = 30 * 24 * time.Hour
	// MaxClockSkewTolerance is the §4.7 candidate 5-minute clock skew allowance.
	MaxClockSkewTolerance = 5 * time.Minute
)

var (
	// ErrUpdateDisabledEG13a signals no production update root public key is embedded (EG-13a open).
	ErrUpdateDisabledEG13a = errors.New("ERR_UPDATE_DISABLED_EG13A: update root public key not provisioned; updater disabled")
	// ErrUpdateSchema signals an unsupported update manifest schema_ver.
	ErrUpdateSchema = errors.New("ERR_UPDATE_SCHEMA: unsupported update manifest schema_ver")
	// ErrUpdateVersion signals a non-SemVer 2.0.0 version string.
	ErrUpdateVersion = errors.New("ERR_UPDATE_VERSION: invalid SemVer 2.0.0 version")
	// ErrUpdateDowngrade signals monotonic_seq <= effective local floor (T-UPD-02).
	ErrUpdateDowngrade = errors.New("ERR_UPDATE_DOWNGRADE: manifest monotonic_seq <= local high-water floor")
	// ErrUpdateExpired signals expired or invalid issued_at/expires_at window (T-UPD-03).
	ErrUpdateExpired = errors.New("ERR_UPDATE_EXPIRED: manifest expired or outside valid time window")
	// ErrUpdateRevocation signals invalid root signature or revocation_seq rollback (T-UPD-04).
	ErrUpdateRevocation = errors.New("ERR_UPDATE_REVOCATION: revocation table invalid or rolled back")
	// ErrUpdateKeyRejected signals an unknown, revoked, or retired old-only key (T-UPD-04/T-UPD-05).
	ErrUpdateKeyRejected = errors.New("ERR_UPDATE_KEY_REJECTED: key unknown, revoked, or missing required rotation dual-sig")
	// ErrUpdateArtifactInvalid signals malformed artifact metadata or digest.
	ErrUpdateArtifactInvalid = errors.New("ERR_UPDATE_ARTIFACT_INVALID: invalid artifact entry")
)

var semver2Re = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-(?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*))*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
var sha256HexRe = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// UpdateSignature binds a key_id to an Ed25519 signature over the canonical manifest.
type UpdateSignature struct {
	KeyID      string `json:"key_id"`
	Ed25519Sig string `json:"ed25519_sig"`
}

// UpdateRevocation carries a root-signed monotonic key revocation list.
type UpdateRevocation struct {
	RevokedKeyIDs []string `json:"revoked_key_ids"`
	RevocationSeq uint64   `json:"revocation_seq"`
	RootSig       string   `json:"root_sig"`
}

// UpdateArtifact describes one platform release artifact in §4.7.
type UpdateArtifact struct {
	Platform    string `json:"platform"`
	Arch        string `json:"arch"`
	Filename    string `json:"filename"`
	PackageType string `json:"package_type,omitempty"`
	URL         string `json:"url,omitempty"`
	CNURL       string `json:"cn_url,omitempty"`
	SizeBytes   int64  `json:"size_bytes"`
	SHA256      string `json:"sha256"`
}

// UpdateManifestV2 implements the Plan V3.6 §4.7 signed manifest schema.
type UpdateManifestV2 struct {
	SchemaVer    string            `json:"schema_ver"`
	Version      string            `json:"version"`
	MonotonicSeq uint64            `json:"monotonic_seq"`
	IssuedAt     string            `json:"issued_at"`
	ExpiresAt    string            `json:"expires_at"`
	KeyID        string            `json:"key_id"`
	Signatures   []UpdateSignature `json:"signatures"`
	Revocation   *UpdateRevocation `json:"revocation,omitempty"`
	Artifacts    []UpdateArtifact  `json:"artifacts"`
}

// TrustKeySet holds the built-in Ed25519 trust anchors for update verification and rotation.
type TrustKeySet struct {
	RootKeyID        string
	RootPubKey       ed25519.PublicKey
	CurrentKeyID     string
	CurrentPubKey    ed25519.PublicKey
	NextKeyID        string
	NextPubKey       ed25519.PublicKey
	OldKeyID         string
	OldPubKey        ed25519.PublicKey
	TransitionWindow bool
}

// Provisioned reports whether pinned release and root Ed25519 trust anchors are configured (EG-13a).
func (t TrustKeySet) Provisioned() bool {
	return strings.TrimSpace(t.CurrentKeyID) != "" &&
		len(t.CurrentPubKey) == ed25519.PublicKeySize &&
		strings.TrimSpace(t.RootKeyID) != "" &&
		len(t.RootPubKey) == ed25519.PublicKeySize
}

// UpdateHighWaterState tracks local monotonic anti-downgrade & revocation floors.
type UpdateHighWaterState struct {
	PersistedMonotonicSeq     uint64   `json:"persisted_monotonic_seq"`
	EmbeddedBuildMonotonicSeq uint64   `json:"embedded_build_monotonic_seq"`
	MaxRevocationSeq          uint64   `json:"max_revocation_seq"`
	RevokedKeyIDs             []string `json:"revoked_key_ids,omitempty"`
}

// EffectiveMonotonicFloor enforces max(persisted, embedded) so deleting state files
// cannot lower the floor below the running binary's embedded monotonic_seq.
func (s UpdateHighWaterState) EffectiveMonotonicFloor() uint64 {
	if s.PersistedMonotonicSeq > s.EmbeddedBuildMonotonicSeq {
		return s.PersistedMonotonicSeq
	}
	return s.EmbeddedBuildMonotonicSeq
}

// VerifiedManifestResult holds verified manifest metadata and updated revocation state.
// Note: PersistedMonotonicSeq must ONLY be advanced after installation & smoke verification succeed.
type VerifiedManifestResult struct {
	Manifest            UpdateManifestV2
	ValidKeyIDs         []string
	NewMaxRevocationSeq uint64
	MergedRevokedKeyIDs []string
}

// CanonicalRevocationBytes builds deterministic signing bytes for UpdateRevocation.
func CanonicalRevocationBytes(r UpdateRevocation) []byte {
	ids := append([]string(nil), r.RevokedKeyIDs...)
	sort.Strings(ids)
	var b strings.Builder
	b.WriteString("tongtou-update-revocation-v2\n")
	fmt.Fprintf(&b, "revocation_seq=%d\n", r.RevocationSeq)
	for _, id := range ids {
		b.WriteString("revoked=" + strings.TrimSpace(id) + "\n")
	}
	return []byte(b.String())
}

// SignUpdateRevocation signs r with the root Ed25519 private key.
func SignUpdateRevocation(r *UpdateRevocation, rootPriv ed25519.PrivateKey) error {
	if r == nil || len(rootPriv) != ed25519.PrivateKeySize {
		return ErrUpdateRevocation
	}
	sig := ed25519.Sign(rootPriv, CanonicalRevocationBytes(*r))
	r.RootSig = hex.EncodeToString(sig)
	return nil
}

// CanonicalUpdateManifestBytes builds deterministic signing bytes for UpdateManifestV2.
func CanonicalUpdateManifestBytes(m UpdateManifestV2) []byte {
	var b strings.Builder
	b.WriteString("tongtou-update-v2\n")
	b.WriteString("schema_ver=" + strings.TrimSpace(m.SchemaVer) + "\n")
	b.WriteString("version=" + strings.TrimSpace(m.Version) + "\n")
	fmt.Fprintf(&b, "monotonic_seq=%d\n", m.MonotonicSeq)
	b.WriteString("issued_at=" + strings.TrimSpace(m.IssuedAt) + "\n")
	b.WriteString("expires_at=" + strings.TrimSpace(m.ExpiresAt) + "\n")
	b.WriteString("key_id=" + strings.TrimSpace(m.KeyID) + "\n")
	if m.Revocation != nil {
		fmt.Fprintf(&b, "revocation_seq=%d\n", m.Revocation.RevocationSeq)
		ids := append([]string(nil), m.Revocation.RevokedKeyIDs...)
		sort.Strings(ids)
		for _, id := range ids {
			b.WriteString("revoked_key=" + strings.TrimSpace(id) + "\n")
		}
	}
	arts := append([]UpdateArtifact(nil), m.Artifacts...)
	sort.Slice(arts, func(i, j int) bool {
		ki := arts[i].Platform + "/" + arts[i].Arch + "/" + arts[i].Filename
		kj := arts[j].Platform + "/" + arts[j].Arch + "/" + arts[j].Filename
		return ki < kj
	})
	for _, a := range arts {
		fmt.Fprintf(&b, "artifact=%s|%s|%s|%s|%d|%s|%s|%s\n",
			strings.TrimSpace(a.Platform), strings.TrimSpace(a.Arch), strings.TrimSpace(a.Filename),
			strings.TrimSpace(a.PackageType), a.SizeBytes, strings.ToLower(strings.TrimSpace(a.SHA256)),
			strings.TrimSpace(a.URL), strings.TrimSpace(a.CNURL))
	}
	return []byte(b.String())
}

// ValidateUpdateURL applies the same destination policy to signing, requests and redirects.
// Plain HTTP is reserved for explicit loopback endpoints.
func ValidateUpdateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || raw != strings.TrimSpace(raw) {
		return errors.New("invalid update URL")
	}
	host := strings.TrimRight(u.Hostname(), ".")
	if strings.EqualFold(host, "dl.tongtoumatrix.com") {
		return errors.New("该下载域名已停用，请移除旧的更新地址配置")
	}
	// Use ASCII hostnames to avoid implicit IDNA mappings before dialing.
	if host == "" || strings.IndexFunc(host, func(r rune) bool { return r > 127 }) >= 0 {
		return errors.New("invalid update host")
	}
	if u.Scheme == "https" || (u.Scheme == "http" && (strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback())) {
		return nil
	}
	return errors.New("update URL must use HTTPS")
}

// ValidateReleaseURLs rejects obsolete mirrors on new releases without
// changing the canonical representation of previously signed manifests.
func ValidateReleaseURLs(primary, mirror string) error {
	if mirror != "" {
		return errors.New("cn_url 已停用，请移除该字段")
	}
	return ValidateUpdateURL(primary)
}

// SignUpdateManifestV2 appends an Ed25519 signature for keyID over m's canonical bytes.
func SignUpdateManifestV2(m *UpdateManifestV2, keyID string, priv ed25519.PrivateKey) error {
	if m == nil || strings.TrimSpace(keyID) == "" || len(priv) != ed25519.PrivateKeySize {
		return ErrUpdateKeyRejected
	}
	for _, a := range m.Artifacts {
		if err := ValidateReleaseURLs(a.URL, a.CNURL); err != nil {
			return err
		}
	}
	if m.SchemaVer == "" {
		m.SchemaVer = UpdateManifestSchemaV2
	}
	sig := ed25519.Sign(priv, CanonicalUpdateManifestBytes(*m))
	m.Signatures = append(m.Signatures, UpdateSignature{
		KeyID:      strings.TrimSpace(keyID),
		Ed25519Sig: hex.EncodeToString(sig),
	})
	return nil
}

// VerifyUpdateManifestV2 enforces all §4.7 schema, SemVer, monotonic_seq, expiry,
// revocation, key rotation dual-sig, and artifact integrity checks fail-closed.
func VerifyUpdateManifestV2(m UpdateManifestV2, trust TrustKeySet, hw UpdateHighWaterState, now time.Time) (VerifiedManifestResult, error) {
	if !trust.Provisioned() {
		return VerifiedManifestResult{}, ErrUpdateDisabledEG13a
	}
	if strings.TrimSpace(m.SchemaVer) != UpdateManifestSchemaV2 {
		return VerifiedManifestResult{}, fmt.Errorf("%w: got %q", ErrUpdateSchema, m.SchemaVer)
	}
	if !semver2Re.MatchString(strings.TrimSpace(m.Version)) {
		return VerifiedManifestResult{}, fmt.Errorf("%w: %q", ErrUpdateVersion, m.Version)
	}
	floor := hw.EffectiveMonotonicFloor()
	if m.MonotonicSeq == 0 || m.MonotonicSeq <= floor {
		return VerifiedManifestResult{}, fmt.Errorf("%w: manifest=%d floor=%d", ErrUpdateDowngrade, m.MonotonicSeq, floor)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	issuedAt, err := time.Parse(time.RFC3339, strings.TrimSpace(m.IssuedAt))
	if err != nil {
		return VerifiedManifestResult{}, fmt.Errorf("%w: invalid issued_at", ErrUpdateExpired)
	}
	expiresAt, err := time.Parse(time.RFC3339, strings.TrimSpace(m.ExpiresAt))
	if err != nil {
		return VerifiedManifestResult{}, fmt.Errorf("%w: invalid expires_at", ErrUpdateExpired)
	}
	if !expiresAt.After(issuedAt) || expiresAt.Sub(issuedAt) > MaxManifestValidityWindow {
		return VerifiedManifestResult{}, fmt.Errorf("%w: invalid validity window", ErrUpdateExpired)
	}
	if now.After(expiresAt.Add(MaxClockSkewTolerance)) || issuedAt.After(now.Add(MaxClockSkewTolerance)) {
		return VerifiedManifestResult{}, fmt.Errorf("%w: now=%s expires=%s", ErrUpdateExpired, now.UTC().Format(time.RFC3339), expiresAt.UTC().Format(time.RFC3339))
	}
	if len(m.Artifacts) == 0 {
		return VerifiedManifestResult{}, fmt.Errorf("%w: empty artifacts", ErrUpdateArtifactInvalid)
	}
	for _, a := range m.Artifacts {
		if strings.TrimSpace(a.Platform) == "" || strings.TrimSpace(a.Arch) == "" || strings.TrimSpace(a.Filename) == "" ||
			a.SizeBytes <= 0 || !sha256HexRe.MatchString(strings.TrimSpace(a.SHA256)) {
			return VerifiedManifestResult{}, fmt.Errorf("%w: %s/%s %s", ErrUpdateArtifactInvalid, a.Platform, a.Arch, a.Filename)
		}
	}

	mergedRevoked := make(map[string]bool, len(hw.RevokedKeyIDs))
	for _, id := range hw.RevokedKeyIDs {
		if t := strings.TrimSpace(id); t != "" {
			mergedRevoked[t] = true
		}
	}
	newRevSeq := hw.MaxRevocationSeq
	if m.Revocation != nil {
		if len(trust.RootPubKey) != ed25519.PublicKeySize {
			return VerifiedManifestResult{}, fmt.Errorf("%w: missing root public key", ErrUpdateRevocation)
		}
		if m.Revocation.RevocationSeq < hw.MaxRevocationSeq {
			return VerifiedManifestResult{}, fmt.Errorf("%w: seq %d < local %d", ErrUpdateRevocation, m.Revocation.RevocationSeq, hw.MaxRevocationSeq)
		}
		rootSig, decErr := hex.DecodeString(strings.TrimSpace(m.Revocation.RootSig))
		if decErr != nil || len(rootSig) != ed25519.SignatureSize ||
			!ed25519.Verify(trust.RootPubKey, CanonicalRevocationBytes(*m.Revocation), rootSig) {
			return VerifiedManifestResult{}, fmt.Errorf("%w: root signature invalid", ErrUpdateRevocation)
		}
		newRevSeq = m.Revocation.RevocationSeq
		for _, id := range m.Revocation.RevokedKeyIDs {
			if t := strings.TrimSpace(id); t != "" {
				mergedRevoked[t] = true
			}
		}
	}

	// Build revocation-carrying partial result immediately once root-signed revocation is verified,
	// so callers can persist updated revocations even if the manifest's signing key is rejected (F5-04).
	revList := make([]string, 0, len(mergedRevoked))
	for k := range mergedRevoked {
		revList = append(revList, k)
	}
	sort.Strings(revList)
	partial := VerifiedManifestResult{
		Manifest:            m,
		NewMaxRevocationSeq: newRevSeq,
		MergedRevokedKeyIDs: revList,
	}

	if trust.TransitionWindow {
		nextID := strings.TrimSpace(trust.NextKeyID)
		curID := strings.TrimSpace(trust.CurrentKeyID)
		if nextID == "" || len(trust.NextPubKey) != ed25519.PublicKeySize || nextID == curID || string(trust.NextPubKey) == string(trust.CurrentPubKey) {
			return partial, fmt.Errorf("%w: transition window requires distinct valid current and next keys", ErrUpdateKeyRejected)
		}
	}

	trustedKeys := map[string]ed25519.PublicKey{}
	if strings.TrimSpace(trust.CurrentKeyID) != "" && len(trust.CurrentPubKey) == ed25519.PublicKeySize {
		trustedKeys[strings.TrimSpace(trust.CurrentKeyID)] = trust.CurrentPubKey
	}
	if strings.TrimSpace(trust.NextKeyID) != "" && len(trust.NextPubKey) == ed25519.PublicKeySize {
		trustedKeys[strings.TrimSpace(trust.NextKeyID)] = trust.NextPubKey
	}
	// Old key is only accepted during an explicit transition window alongside current/next.
	if trust.TransitionWindow && strings.TrimSpace(trust.OldKeyID) != "" && len(trust.OldPubKey) == ed25519.PublicKeySize {
		trustedKeys[strings.TrimSpace(trust.OldKeyID)] = trust.OldPubKey
	}

	primaryKey := strings.TrimSpace(m.KeyID)
	if primaryKey == "" || mergedRevoked[primaryKey] {
		return partial, fmt.Errorf("%w: primary key %q revoked or empty", ErrUpdateKeyRejected, primaryKey)
	}
	if _, known := trustedKeys[primaryKey]; !known {
		return partial, fmt.Errorf("%w: primary key %q untrusted", ErrUpdateKeyRejected, primaryKey)
	}

	payload := CanonicalUpdateManifestBytes(m)
	validSet := map[string]bool{}
	for _, s := range m.Signatures {
		kid := strings.TrimSpace(s.KeyID)
		if kid == "" || mergedRevoked[kid] {
			continue
		}
		pub, ok := trustedKeys[kid]
		if !ok {
			continue
		}
		sigBytes, decErr := hex.DecodeString(strings.TrimSpace(s.Ed25519Sig))
		if decErr != nil || len(sigBytes) != ed25519.SignatureSize {
			continue
		}
		if ed25519.Verify(pub, payload, sigBytes) {
			validSet[kid] = true
		}
	}
	if !validSet[primaryKey] {
		return partial, fmt.Errorf("%w: primary key %q signature invalid or missing", ErrUpdateKeyRejected, primaryKey)
	}
	if trust.TransitionWindow {
		if !validSet[strings.TrimSpace(trust.CurrentKeyID)] || !validSet[strings.TrimSpace(trust.NextKeyID)] {
			return partial, fmt.Errorf("%w: transition window requires valid dual-sig from current and next keys", ErrUpdateKeyRejected)
		}
	}

	validIDs := make([]string, 0, len(validSet))
	for k := range validSet {
		validIDs = append(validIDs, k)
	}
	sort.Strings(validIDs)
	partial.ValidKeyIDs = validIDs
	return partial, nil
}

// LoadUpdateHighWater loads persisted monotonic/revocation floors and enforces EmbeddedBuildMonotonicSeq.
func LoadUpdateHighWater(path string, embeddedBuildSeq uint64) (UpdateHighWaterState, error) {
	st := UpdateHighWaterState{EmbeddedBuildMonotonicSeq: embeddedBuildSeq}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return UpdateHighWaterState{EmbeddedBuildMonotonicSeq: embeddedBuildSeq}, err
	}
	if embeddedBuildSeq > st.EmbeddedBuildMonotonicSeq {
		st.EmbeddedBuildMonotonicSeq = embeddedBuildSeq
	}
	return st, nil
}

// SaveUpdateHighWater atomically persists monotonic and revocation high-water marks (0600).
func SaveUpdateHighWater(path string, st UpdateHighWaterState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	st.RevokedKeyIDs = slices.Compact(slices.Clone(st.RevokedKeyIDs))
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".update-hw-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
