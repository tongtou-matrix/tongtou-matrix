package evidence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// VerifyPack reads a pack without SQLite, network, or write operations.
func VerifyPack(path string) (VerifyResult, error) {
	pub, err := trustedEvidencePublicKey()
	if err != nil {
		return VerifyResult{}, err
	}
	return VerifyPackWithTrustAnchor(path, pub)
}

func trustedEvidencePublicKey() (ed25519.PublicKey, error) {
	if PinnedTrustAnchorPath == "" {
		return nil, nil
	}
	return TrustedOwnerKey(PinnedTrustAnchorPath)
}

func VerifyPackWithTrustAnchor(path string, pinnedOfficialPubKey ed25519.PublicKey) (VerifyResult, error) {
	dir, err := openPackDirectory(path)
	if err != nil {
		return VerifyResult{}, err
	}
	defer dir.close()
	return verifyPackOpenedWithTrustAnchor(path, dir, pinnedOfficialPubKey)
}

func verifyPackOpenedWithTrustAnchor(path string, dir packDir, pinnedOfficialPubKey ed25519.PublicKey) (VerifyResult, error) {
	var out VerifyResult
	manifestBytes, err := dir.read("manifest.json")
	if err != nil {
		return out, err
	}
	// Step 1: Reject duplicate keys anywhere + require a single top-level JSON object terminated by EOF.
	if err := rejectDuplicateKeys(manifestBytes); err != nil {
		return out, err
	}
	if err := ensureTopLevelObject(manifestBytes); err != nil {
		return out, err
	}
	// Step 2: Lexical scan for unique top-level string schema_ver ("v1" or "v2").
	schemaVer, err := scanTopLevelSchemaVer(manifestBytes)
	if err != nil {
		return out, err
	}
	// Step 3: Strict versioned dispatch with DisallowUnknownFields.
	switch schemaVer {
	case SchemaVerV1:
		return verifyManifestV1(path, dir, manifestBytes)
	case SchemaVerV2:
		return verifyManifestV2(path, dir, manifestBytes, pinnedOfficialPubKey)
	default:
		return out, ErrUnknownSchemaVersion
	}
}

func verifyManifestV1(path string, dir packDir, manifestBytes []byte) (VerifyResult, error) {
	var out VerifyResult
	d := json.NewDecoder(bytes.NewReader(manifestBytes))
	d.DisallowUnknownFields()
	var m EvidenceManifest
	if err := d.Decode(&m); err != nil {
		return out, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return out, ErrInvalidManifest
	}
	if m.PackID != filepath.Base(path) {
		return out, ErrInvalidManifest
	}
	self := m.ManifestContentSHA256
	m.ManifestContentSHA256 = ""
	canonical, err := json.Marshal(m)
	if err != nil {
		return out, err
	}
	if hashBytes(append(canonical, '\n')) != self {
		return out, ErrInvalidManifest
	}
	m.ManifestContentSHA256 = self
	if err := ValidateManifestSemantics(m); err != nil {
		return out, err
	}
	if err := verifyPackFiles(dir, manifestBytes, m.RollbackSHA256, m.SummarySHA256, m.Artifacts); err != nil {
		return out, err
	}
	out = VerifyResult{
		SchemaVer:         SchemaVerV1,
		IntegrityOK:       true,
		OfficialPass:      false,
		BillingMode:       "unknown",
		SeatHeterogeneity: "unknown",
		Manifest:          m,
	}
	switch {
	case m.RouteMode == "fast":
		out.ReviewSatisfied = false
	case m.ReviewSourceKind == SourceBaselineDrill && m.ReviewOutcome == OutcomeBaselineDrillPass:
		out.DrillOK = true
	}
	return out, nil
}

func verifyPackFiles(dir packDir, manifestBytes []byte, rollbackSHA, summarySHA string, artifacts []Artifact) error {
	want := map[string]string{"manifest.json": hashBytes(manifestBytes), "rollback.json": rollbackSHA, "summary.md": summarySHA}
	for _, a := range artifacts {
		want[a.Name] = a.SHA256
	}
	names, err := dir.names()
	if err != nil {
		return err
	}
	if len(names) != len(want) {
		return ErrInvalidManifest
	}
	for _, name := range names {
		if _, ok := want[name]; !ok {
			return ErrInvalidManifest
		}
	}
	for name, expected := range want {
		raw, err := dir.read(name)
		if err != nil {
			return err
		}
		if strings.EqualFold(filepath.Ext(name), ".json") {
			if err := rejectDuplicateKeys(raw); err != nil {
				return err
			}
		}
		if hashBytes(raw) != expected {
			return ErrInvalidManifest
		}
		for _, artifact := range artifacts {
			if artifact.Name == name && len(raw) != artifact.SizeBytes {
				return ErrInvalidManifest
			}
		}
		scanRaw := raw
		if name == "summary.md" {
			second, err := dir.read(name)
			if err != nil || !bytes.Equal(raw, second) {
				return ErrInvalidManifest
			}
			scanRaw, err = verifiedSummaryBody(raw)
			if err != nil {
				return err
			}
		}
		if name == "manifest.json" || name == "rollback.json" || name == "summary.md" || supportedText(name) {
			var err error
			if strings.EqualFold(filepath.Ext(name), ".json") {
				err = redact.VerifyCleanFinalBytes(raw)
			} else {
				err = redact.VerifyCleanMixedText(scanRaw)
			}
			if err != nil {
				return err
			}
		}
		if (name == "manifest.json" || name == "rollback.json" || name == "summary.md") && redact.HasCoreP3Marker(scanRaw) {
			return ErrInvalidManifest
		}
		if (name == "manifest.json" || name == "rollback.json" || name == "summary.md") && redact.ClassifyFragments([]string{string(scanRaw)}, nil) == protocol.DataClassP3 {
			return ErrInvalidManifest
		}
		for _, artifact := range artifacts {
			if artifact.Name == name && artifact.ContentScanStatus == ScannedClean && redact.ClassifyFragments([]string{string(scanRaw)}, nil) == protocol.DataClassP3 {
				return ErrInvalidManifest
			}
		}
	}
	return nil
}

func verifiedSummaryBody(raw []byte) ([]byte, error) {
	if _, err := seal.VerifyCanonicalBytes(raw, "summary.md"); err != nil {
		return nil, ErrInvalidManifest
	}
	i := bytes.LastIndex(raw, []byte("\n\npath: summary.md\n\nsha256_16: "))
	if i < 0 {
		return nil, ErrInvalidManifest
	}
	return raw[:i], nil
}

func rejectDuplicateKeys(raw []byte) error {
	if err := redact.ValidateJSONStructure(raw); err != nil {
		return ErrInvalidManifest
	}
	return nil
}

func walkJSON(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			s, ok := key.(string)
			if !ok || seen[s] {
				return ErrInvalidManifest
			}
			seen[s] = true
			if err := walkJSON(dec); err != nil {
				return err
			}
		}
	case '[':
		for dec.More() {
			if err := walkJSON(dec); err != nil {
				return err
			}
		}
	default:
		return ErrInvalidManifest
	}
	_, err = dec.Token()
	return err
}

// Classification keeps malformed claims on exit 3 and valid unmet review on exit 4.
func ExitCode(result VerifyResult, err error, allowBaselineDrill bool) int {
	if err != nil || !result.IntegrityOK {
		return 3
	}
	if result.SchemaVer == SchemaVerV2 {
		if result.ManifestV2 != nil && result.ManifestV2.RouteMode == "fast" {
			return 4
		}
		if result.ReviewSatisfied && result.OfficialPass {
			return 0
		}
		return 4
	}
	// V1 has no external signature. Preserve integrity details but never
	// promote a self-authored legacy review to an official exit code.
	return 4
}
