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
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const (
	// OfflineRequestSchema identifies the P0 redacted offline request bundle format.
	OfflineRequestSchema       = "tongtou.offline_request.v1"
	OfflineReportSchema        = "tongtou.offline_report.v1"
	OfflineRequestMatchMatched = "matched"
	OfflineRequestMatchSkipped = "skipped"
	// OfflineReportDomain separates offline report projection Ed25519 signatures.
	OfflineReportDomain = "tongtou.offline_report_projection.v1\n"
	// MaxOfflineRequestBytes is the hard UTF-8 byte ceiling (8 KiB) for offline requests.
	MaxOfflineRequestBytes = 8192
	// MaxOfflineReportBytes is the hard UTF-8 byte ceiling (1 MiB) for offline reports.
	MaxOfflineReportBytes = 1 << 20
)

var (
	ErrOfflineBundleInvalid  = errors.New("invalid offline bundle")
	ErrOfflineRequestTooBig  = errors.New("offline request exceeds 8192-byte UTF-8 limit")
	ErrOfflineP3Rejected     = errors.New("offline request contains forbidden P3 or secret material")
	ErrOfflineSigInvalid     = errors.New("offline report Ed25519 signature verification failed")
	ErrOfflineDigestMismatch = errors.New("offline report request_sha256 does not match request bundle")
)

// OfflineRequestBundle is the deterministic, P0-sanitized JSON request envelope
// exported for offline / air-gapped handoff.
type OfflineRequestBundle struct {
	Schema           string `json:"schema"`
	DataClass        string `json:"data_class"`
	Title            string `json:"title,omitempty"`
	PayloadUTF8      string `json:"payload_utf8"`
	PayloadBytes     int    `json:"payload_bytes"`
	PayloadSHA256    string `json:"payload_sha256"`
	PayloadSHA256_16 string `json:"payload_sha256_16"`
	Redacted         bool   `json:"redacted"`
	CreatedAtUTC     string `json:"created_at_utc"`
}

// OfflineReportVerifyResult is populated only after all requested checks succeed.
// Verdict is the signed business decision, independent of verification success.
type OfflineReportVerifyResult struct {
	SignatureValid  bool   `json:"signature_valid"`
	RequestMatch    string `json:"request_match"`
	ReportSHA256    string `json:"report_sha256"`
	ReportSHA256_16 string `json:"report_sha256_16"`
	RequestSHA256   string `json:"request_sha256"`
	Schema          string `json:"schema"`
	Verdict         string `json:"verdict"`
	Attribution     string `json:"attribution"`
}

type offlineReportMetadata struct {
	Schema        string              `json:"schema"`
	RequestSHA256 offlineReportDigest `json:"request_sha256"`
	Verdict       string              `json:"verdict"`
	Attribution   string              `json:"attribution"`
}

// The digest may be omitted, but an explicit null is not a string.
type offlineReportDigest string

func (d *offlineReportDigest) UnmarshalJSON(raw []byte) error {
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil ||
		(*value != "" && !isCanonicalSHA256Hex(*value)) {
		return errors.New("invalid request_sha256")
	}
	*d = offlineReportDigest(*value)
	return nil
}

// ExportOfflineRequest validates, redacts, and serializes a P0 offline request bundle.
// It fails closed on invalid UTF-8, empty input, >8 KiB payloads, P3 markers, or
// residual secrets after redaction. It performs zero network calls and never truncates.
func ExportOfflineRequest(raw []byte, title string, createdAt time.Time) ([]byte, OfflineRequestBundle, error) {
	var empty OfflineRequestBundle
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, empty, fmt.Errorf("%w: payload must be valid UTF-8 without NUL bytes", ErrOfflineBundleInvalid)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, empty, fmt.Errorf("%w: payload must not be empty", ErrOfflineBundleInvalid)
	}
	if len(raw) > MaxOfflineRequestBytes {
		return nil, empty, fmt.Errorf("%w: got %d bytes", ErrOfflineRequestTooBig, len(raw))
	}
	if redact.HasCoreP3Marker(raw) || redact.ClassifyFragments([]string{string(raw)}, nil) == protocol.DataClassP3 {
		return nil, empty, ErrOfflineP3Rejected
	}

	cleanTitle := strings.TrimSpace(title)
	if cleanTitle != "" {
		if strings.IndexByte(cleanTitle, 0) >= 0 || !utf8.ValidString(cleanTitle) {
			return nil, empty, fmt.Errorf("%w: title must be valid UTF-8 without NUL bytes", ErrOfflineBundleInvalid)
		}
		if redact.HasCoreP3Marker([]byte(cleanTitle)) || redact.ClassifyFragments([]string{cleanTitle}, nil) == protocol.DataClassP3 {
			return nil, empty, ErrOfflineP3Rejected
		}
		var err error
		cleanTitle, err = redact.RedactPlainText(cleanTitle)
		if err != nil {
			return nil, empty, fmt.Errorf("%w: %v", ErrOfflineP3Rejected, err)
		}
		if err := redact.VerifyCleanPlainText(cleanTitle); err != nil {
			return nil, empty, fmt.Errorf("%w: %v", ErrOfflineP3Rejected, err)
		}
	}

	redacted, err := redact.RedactPlainText(string(raw))
	if err != nil {
		return nil, empty, fmt.Errorf("%w: %v", ErrOfflineP3Rejected, err)
	}
	if err := redact.VerifyCleanPlainText(redacted); err != nil {
		return nil, empty, fmt.Errorf("%w: %v", ErrOfflineP3Rejected, err)
	}
	if len(redacted) > MaxOfflineRequestBytes {
		return nil, empty, fmt.Errorf("%w: redacted payload is %d bytes", ErrOfflineRequestTooBig, len(redacted))
	}
	if strings.TrimSpace(redacted) == "" {
		return nil, empty, fmt.Errorf("%w: redacted payload is empty", ErrOfflineBundleInvalid)
	}

	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	payloadHash := offlineSHA256Hex([]byte(redacted))
	bundle := OfflineRequestBundle{
		Schema:           OfflineRequestSchema,
		DataClass:        string(protocol.DataClassP0),
		Title:            cleanTitle,
		PayloadUTF8:      redacted,
		PayloadBytes:     len(redacted),
		PayloadSHA256:    payloadHash,
		PayloadSHA256_16: payloadHash[:16],
		Redacted:         true,
		CreatedAtUTC:     createdAt.UTC().Format(time.RFC3339),
	}

	wire, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, empty, fmt.Errorf("marshal offline request bundle: %w", err)
	}
	wire = append(wire, '\n')
	if redact.HasCoreP3Marker(wire) || redact.VerifyCleanFinalBytes(wire) != nil {
		return nil, empty, ErrOfflineP3Rejected
	}
	return wire, bundle, nil
}

// SignOfflineReportProjection signs a JSON report projection with Ed25519 using
// OfflineReportDomain separation and returns lowercase hex signature bytes.
func SignOfflineReportProjection(reportBytes []byte, priv ed25519.PrivateKey) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: invalid Ed25519 private key", ErrOfflineSigInvalid)
	}
	if err := validateOfflineReportBytes(reportBytes); err != nil {
		return nil, err
	}
	if _, err := parseOfflineReportMetadata(reportBytes); err != nil {
		return nil, err
	}
	msg := offlineReportSigningMessage(reportBytes)
	sig := ed25519.Sign(priv, msg)
	return []byte(hex.EncodeToString(sig)), nil
}

// VerifyOfflineReportProjection verifies an offline JSON report projection against
// its Ed25519 hex signature, Ed25519 hex public key, and optional request bundle.
// Only a nil request omits the binding check.
func VerifyOfflineReportProjection(reportBytes, sigHexBytes, pubKeyHexBytes, optionalRequestBundleBytes []byte) (OfflineReportVerifyResult, error) {
	var empty OfflineReportVerifyResult
	if err := validateOfflineReportBytes(reportBytes); err != nil {
		return empty, err
	}
	sig, err := decodeExactHexBytes(sigHexBytes, ed25519.SignatureSize, "Ed25519 signature")
	if err != nil {
		return empty, fmt.Errorf("%w: %v", ErrOfflineSigInvalid, err)
	}
	pubKey, err := decodeExactHexBytes(pubKeyHexBytes, ed25519.PublicKeySize, "Ed25519 public key")
	if err != nil {
		return empty, fmt.Errorf("%w: %v", ErrOfflineSigInvalid, err)
	}
	msg := offlineReportSigningMessage(reportBytes)
	if !ed25519.Verify(ed25519.PublicKey(pubKey), msg, sig) {
		return empty, ErrOfflineSigInvalid
	}

	meta, err := parseOfflineReportMetadata(reportBytes)
	if err != nil {
		return empty, err
	}
	match := OfflineRequestMatchSkipped
	if optionalRequestBundleBytes != nil {
		expectedReqSHA, err := parseVerifiedRequestBundleDigest(optionalRequestBundleBytes)
		if err != nil {
			return empty, err
		}
		if meta.RequestSHA256 == "" {
			return empty, fmt.Errorf("%w: report missing request_sha256", ErrOfflineDigestMismatch)
		}
		if subtle.ConstantTimeCompare([]byte(meta.RequestSHA256), []byte(expectedReqSHA)) != 1 {
			return empty, ErrOfflineDigestMismatch
		}
		match = OfflineRequestMatchMatched
	}

	reportHash := offlineSHA256Hex(reportBytes)
	return OfflineReportVerifyResult{
		SignatureValid:  true,
		RequestMatch:    match,
		ReportSHA256:    reportHash,
		ReportSHA256_16: reportHash[:16],
		RequestSHA256:   string(meta.RequestSHA256),
		Schema:          meta.Schema,
		Verdict:         meta.Verdict,
		Attribution:     meta.Attribution,
	}, nil
}

func parseOfflineReportMetadata(raw []byte) (offlineReportMetadata, error) {
	var meta offlineReportMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return offlineReportMetadata{}, fmt.Errorf("%w: parse report metadata: %v", ErrOfflineBundleInvalid, err)
	}
	if meta.Schema != OfflineReportSchema {
		return offlineReportMetadata{}, fmt.Errorf("%w: unexpected report schema", ErrOfflineBundleInvalid)
	}
	switch meta.Verdict {
	case "PASS", "ACCEPT", "CONDITIONAL_APPROVE", "REJECT", "BLOCKED", "EVIDENCE_GAP":
		return meta, nil
	default:
		return offlineReportMetadata{}, fmt.Errorf("%w: unexpected report verdict", ErrOfflineBundleInvalid)
	}
}

func validateOfflineReportBytes(reportBytes []byte) error {
	if len(reportBytes) == 0 || len(reportBytes) > MaxOfflineReportBytes {
		return fmt.Errorf("%w: report size must be in 1..%d bytes", ErrOfflineBundleInvalid, MaxOfflineReportBytes)
	}
	if bytes.IndexByte(reportBytes, 0) >= 0 || !utf8.Valid(reportBytes) {
		return fmt.Errorf("%w: report must be valid UTF-8 without NUL bytes", ErrOfflineBundleInvalid)
	}
	trimmed := bytes.TrimSpace(reportBytes)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("%w: report must be a JSON object", ErrOfflineBundleInvalid)
	}
	if err := redact.ValidateJSONStructure(reportBytes); err != nil {
		return fmt.Errorf("%w: invalid or duplicate JSON keys", ErrOfflineBundleInvalid)
	}
	return nil
}

func parseVerifiedRequestBundleDigest(raw []byte) (string, error) {
	if len(raw) == 0 || len(raw) > MaxOfflineReportBytes {
		return "", fmt.Errorf("%w: request bundle size out of range", ErrOfflineBundleInvalid)
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return "", fmt.Errorf("%w: request bundle must be valid UTF-8", ErrOfflineBundleInvalid)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", fmt.Errorf("%w: request bundle must be a JSON object", ErrOfflineBundleInvalid)
	}
	if err := redact.ValidateJSONStructure(raw); err != nil {
		return "", fmt.Errorf("%w: request bundle has invalid or duplicate JSON keys", ErrOfflineBundleInvalid)
	}
	var bundle OfflineRequestBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return "", fmt.Errorf("%w: parse request bundle: %v", ErrOfflineBundleInvalid, err)
	}
	if bundle.Schema != OfflineRequestSchema {
		return "", fmt.Errorf("%w: unexpected request bundle schema %q", ErrOfflineBundleInvalid, bundle.Schema)
	}
	if !isCanonicalSHA256Hex(bundle.PayloadSHA256) {
		return "", fmt.Errorf("%w: request bundle missing valid payload_sha256", ErrOfflineBundleInvalid)
	}
	computed := offlineSHA256Hex([]byte(bundle.PayloadUTF8))
	if subtle.ConstantTimeCompare([]byte(computed), []byte(bundle.PayloadSHA256)) != 1 {
		return "", fmt.Errorf("%w: request bundle payload_sha256 does not match payload_utf8", ErrOfflineBundleInvalid)
	}
	if bundle.PayloadBytes != len(bundle.PayloadUTF8) {
		return "", fmt.Errorf("%w: request bundle payload_bytes mismatch", ErrOfflineBundleInvalid)
	}
	return bundle.PayloadSHA256, nil
}

func offlineReportSigningMessage(reportBytes []byte) []byte {
	msg := make([]byte, 0, len(OfflineReportDomain)+len(reportBytes))
	msg = append(msg, OfflineReportDomain...)
	msg = append(msg, reportBytes...)
	return msg
}

func decodeExactHexBytes(raw []byte, wantBytes int, label string) ([]byte, error) {
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, fmt.Errorf("%s must be valid UTF-8 hex", label)
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) != wantBytes*2 {
		return nil, fmt.Errorf("%s must be %d hex chars", label, wantBytes*2)
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != wantBytes {
		return nil, fmt.Errorf("%s hex decode failed", label)
	}
	return decoded, nil
}

func isCanonicalSHA256Hex(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	decoded, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(decoded) == s
}

func offlineSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
