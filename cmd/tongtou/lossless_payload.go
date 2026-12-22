package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const (
	maxLosslessTransportBytes  = 256 << 10 // 256 KiB single-item hard transport cap
	maxLosslessReviewItemBytes = 128 << 10 // 128 KiB per-item proposal/critique/synthesis/handoff cap
	maxLosslessPreviewBytes    = 64 << 10  // 64 KiB non-vote preview/diff/swap context cap
	busSummaryInlineThreshold  = protocol.MaxSummaryBytes - 64
	defaultBusChunkBytes       = 16 << 10
	defaultBusBlobTTL          = 24 * time.Hour
	minBusBlobTTL              = 5 * time.Minute
	maxBusBlobTTL              = 30 * 24 * time.Hour
)

var (
	errEvidenceGap = errors.New("ERR_EVIDENCE_GAP")
	validBlobRefRe = regexp.MustCompile(`^blob-[a-f0-9]{64}-c[0-9]{4}\.json$`)
)

func evidenceGapErr(reason string) error { return fmt.Errorf("%w: %s", errEvidenceGap, reason) }

type payloadProvenance struct {
	OriginalBytes        int    `json:"original_bytes"`
	OriginalSHA256       string `json:"original_sha256"`
	EffectiveBytes       int    `json:"effective_bytes"`
	IsRedactedDerivative bool   `json:"is_redacted_derivative"`
	DerivativeSHA256     string `json:"derivative_sha256,omitempty"`
	ExpiresAtUnix        int64  `json:"expires_at_unix,omitempty"`
}

func (p payloadProvenance) EffectiveSHA256() string {
	if p.IsRedactedDerivative {
		return p.DerivativeSHA256
	}
	return p.OriginalSHA256
}

func verifyBytesWithRedactFinal(payload []byte) error {
	if redact.HasCrashForbiddenP3Marker([]string{string(payload)}) || redact.HasCoreP3Marker(payload) {
		return redact.ErrRedactionFailed
	}
	if json.Valid(payload) {
		return redact.VerifyCleanFinalBytes(payload)
	}
	if localPemHeadRe.Match(payload) {
		return redact.ErrRedactionFailed
	}
	wrapped, err := json.Marshal(struct {
		Payload string `json:"payload"`
	}{Payload: string(payload)})
	if err != nil {
		return redact.ErrRedactionFailed
	}
	return redact.VerifyCleanFinalBytes(wrapped)
}

func verifyCleanPrimaryPayload(raw []byte) (payloadProvenance, error) {
	if !utf8.Valid(raw) || len(raw) > maxLosslessTransportBytes {
		return payloadProvenance{}, evidenceGapErr("payload invalid UTF-8 or exceeds 256 KiB transport cap")
	}
	if verifyBytesWithRedactFinal(raw) != nil {
		return payloadProvenance{}, evidenceGapErr("sensitive token leakage blocked by VerifyCleanFinalBytes")
	}
	return payloadProvenance{OriginalBytes: len(raw), OriginalSHA256: digestHex(raw), EffectiveBytes: len(raw)}, nil
}

func deriveRedactedPayload(original []byte, transform func([]byte) ([]byte, error)) ([]byte, payloadProvenance, error) {
	if !utf8.Valid(original) || len(original) > maxLosslessTransportBytes {
		return nil, payloadProvenance{}, evidenceGapErr("primary material invalid UTF-8 or exceeds 256 KiB cap")
	}
	if redact.HasCrashForbiddenP3Marker([]string{string(original)}) || redact.HasCoreP3Marker(original) {
		return nil, payloadProvenance{}, evidenceGapErr("P3 core secret material forbidden across seats")
	}
	var effective []byte
	var err error
	switch {
	case transform != nil:
		effective, err = transform(original)
	case json.Valid(original):
		effective, err = redact.RedactFinalBytes(original)
	default:
		cleanStr, rerr := redact.RedactPlainText(string(original))
		effective, err = []byte(cleanStr), rerr
	}
	if err != nil || !utf8.Valid(effective) || len(effective) > maxLosslessTransportBytes || verifyBytesWithRedactFinal(effective) != nil {
		return nil, payloadProvenance{}, evidenceGapErr("redacted derivative failed VerifyCleanFinalBytes: secret leakage blocked")
	}
	prov := payloadProvenance{OriginalBytes: len(original), OriginalSHA256: digestHex(original), EffectiveBytes: len(effective)}
	if !bytes.Equal(original, effective) {
		prov.IsRedactedDerivative, prov.DerivativeSHA256 = true, digestHex(effective)
	}
	return effective, prov, nil
}

type busBlobChunk struct {
	BoundVersion         string   `json:"bound_version"`
	BlobID               string   `json:"blob_id"`
	Session              string   `json:"session,omitempty"`
	FromSeat             string   `json:"from_seat,omitempty"`
	ToSeat               string   `json:"to_seat,omitempty"`
	AllowedSeats         []string `json:"allowed_seats,omitempty"`
	ChunkIndex           int      `json:"chunk_index"`
	ChunkTotal           int      `json:"chunk_total"`
	MetaSHA256           string   `json:"meta_sha256"`
	ChunkSHA256          string   `json:"chunk_sha256"`
	WholeSHA256          string   `json:"whole_sha256"`
	WholeBytes           int      `json:"whole_bytes"`
	OriginalSHA256       string   `json:"original_sha256,omitempty"`
	IsRedactedDerivative bool     `json:"is_redacted_derivative,omitempty"`
	DerivativeSHA256     string   `json:"derivative_sha256,omitempty"`
	ExpiresAtUnix        int64    `json:"expires_at_unix"`
	Data                 []byte   `json:"data"`
}

type busBlobWriteOpts struct {
	Session, FromSeat, ToSeat, BoundVersion string
	AllowedSeats                            []string
	ChunkSize                               int
	TTL                                     time.Duration
	Now                                     time.Time
	Original                                []byte
	RequireClean                            bool // Explicit requirement wins over a conflicting opt-out.
	SkipCleanVerify                         bool
}

func openBusBlobsRoot(stateDir string) (string, *os.Root, error) {
	rootDir, err := resolveStateDir(stateDir)
	if err != nil {
		return "", nil, err
	}
	blobsDir := filepath.Join(rootDir, "bus-blobs")
	if err := privateDirectory(blobsDir); err != nil {
		return "", nil, evidenceGapErr("bus-blobs requires private 0700 directory: " + err.Error())
	}
	if lst, err := os.Lstat(blobsDir); err != nil || !lst.IsDir() || lst.Mode()&os.ModeSymlink != 0 {
		return "", nil, evidenceGapErr("bus-blobs directory invalid or symlink")
	}
	osRoot, err := os.OpenRoot(blobsDir)
	return blobsDir, osRoot, err
}

// The canonical JSON structure binds the ACL, session, chunk position, both
// payload digests and expiry without ambiguous string delimiters. This detects
// corruption, but is not a signature against a writer able to reseal the files.
func (ch busBlobChunk) metadataDigest() string {
	ch.Data, ch.MetaSHA256 = nil, ""
	raw, _ := json.Marshal(ch) // fixed fields of supported JSON types only
	return digestHex(raw)
}

// Pin this digest in the ledger so editing the ACL and recomputing the
// metadata hash in the blob alone cannot authorize an additional reader.
func (ch busBlobChunk) reference() string {
	return fmt.Sprintf("blob-%s-c%04d.json", ch.MetaSHA256, ch.ChunkIndex)
}

// Seat authorization is a protocol constraint within one UID, not OS isolation.
// --to is routing-only at every payload length; only explicit AllowedSeats restricts reading.
func (ch busBlobChunk) permits(viewer string) bool {
	if len(ch.AllowedSeats) == 0 {
		return true
	}
	seats := parseSeatCSV(viewer)
	if len(seats) == 0 {
		return false
	}
	for _, s := range seats {
		if s == "" || s == "*" || strings.EqualFold(s, "all") {
			return false
		}
	}
	for _, s := range seats {
		if s == ch.FromSeat || slices.Contains(ch.AllowedSeats, s) {
			return true
		}
	}
	return false
}

func validateBusChunkSize(n int) error {
	if n < minBusChunkBytes || n > maxBusChunkBytes {
		return evidenceGapErr("chunk-size must be 4096..65536 bytes (default 16384)")
	}
	return nil
}

func storeBusPayloadChunks(stateDir string, effective []byte, opts busBlobWriteOpts) ([]string, payloadProvenance, error) {
	if opts.ChunkSize == 0 {
		opts.ChunkSize = defaultBusChunkBytes
	}
	if err := validateBusChunkSize(opts.ChunkSize); err != nil {
		return nil, payloadProvenance{}, err
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	if opts.TTL < 0 {
		return nil, payloadProvenance{}, evidenceGapErr("negative attachment ttl rejected")
	}
	if opts.TTL == 0 {
		opts.TTL = defaultBusBlobTTL
	}
	if opts.TTL < minBusBlobTTL || opts.TTL > maxBusBlobTTL {
		return nil, payloadProvenance{}, evidenceGapErr("attachment ttl must be between 5m and 720h")
	}
	if opts.BoundVersion == "" {
		opts.BoundVersion = protocol.SchemaVersion
	}
	if opts.BoundVersion != protocol.SchemaVersion {
		return nil, payloadProvenance{}, evidenceGapErr("unsupported attachment schema version")
	}
	prov, err := verifyBusBlobPayload(effective, opts)
	if err != nil {
		return nil, payloadProvenance{}, err
	}
	prov.ExpiresAtUnix = opts.Now.Add(opts.TTL).Unix()
	batch, err := encodeBusChunks(effective, prov, opts)
	if err != nil {
		return nil, payloadProvenance{}, err
	}
	refs, err := persistBusChunks(stateDir, opts.Now, batch)
	if err != nil {
		return nil, payloadProvenance{}, err
	}
	return refs, prov, nil
}

func verifyBusBlobPayload(effective []byte, opts busBlobWriteOpts) (payloadProvenance, error) {
	if !utf8.Valid(effective) || len(effective) > maxLosslessTransportBytes {
		return payloadProvenance{}, evidenceGapErr("payload invalid UTF-8 or exceeds 256 KiB transport cap")
	}
	if (opts.RequireClean || !opts.SkipCleanVerify) && verifyBytesWithRedactFinal(effective) != nil {
		return payloadProvenance{}, evidenceGapErr("sensitive token leakage blocked by VerifyCleanFinalBytes")
	}
	orig := effective
	if opts.Original != nil {
		if !utf8.Valid(opts.Original) || len(opts.Original) > maxLosslessTransportBytes {
			return payloadProvenance{}, evidenceGapErr("primary material invalid UTF-8 or exceeds 256 KiB cap")
		}
		orig = opts.Original
	}
	prov := payloadProvenance{OriginalBytes: len(orig), OriginalSHA256: digestHex(orig), EffectiveBytes: len(effective)}
	if !bytes.Equal(orig, effective) {
		prov.IsRedactedDerivative, prov.DerivativeSHA256 = true, digestHex(effective)
	}
	return prov, nil
}

type encodedBusChunk struct {
	name string
	raw  []byte
}

func encodeBusChunks(effective []byte, prov payloadProvenance, opts busBlobWriteOpts) ([]encodedBusChunk, error) {
	size := opts.ChunkSize
	total := max(1, (len(effective)+size-1)/size)
	if total > maxBusChunks {
		return nil, evidenceGapErr("attachment exceeds 64 chunks")
	}
	batch := make([]encodedBusChunk, total)
	ch := busBlobChunk{
		BoundVersion: opts.BoundVersion, BlobID: "blob-" + strings.ToLower(rand.Text()), Session: opts.Session,
		FromSeat: opts.FromSeat, ToSeat: opts.ToSeat, AllowedSeats: slices.Clone(opts.AllowedSeats),
		ChunkTotal: total, WholeSHA256: prov.EffectiveSHA256(), WholeBytes: len(effective),
		OriginalSHA256: prov.OriginalSHA256, IsRedactedDerivative: prov.IsRedactedDerivative,
		DerivativeSHA256: prov.DerivativeSHA256, ExpiresAtUnix: prov.ExpiresAtUnix,
	}
	for idx := range batch {
		ch.ChunkIndex = idx
		ch.Data = effective[idx*size : min(len(effective), (idx+1)*size)]
		ch.ChunkSHA256 = digestHex(ch.Data)
		ch.MetaSHA256 = ch.metadataDigest()
		raw, err := json.Marshal(ch)
		if err != nil || len(raw) > busChunkWireLimit(len(ch.Data)) {
			return nil, evidenceGapErr("attachment metadata exceeds wire budget")
		}
		batch[idx] = encodedBusChunk{ch.reference(), raw}
	}
	return batch, nil
}

var (
	errBusAttachmentUnauthorized = evidenceGapErr("attachment seat unauthorized")
	errBusAttachmentExpired      = evidenceGapErr("attachment chunk expired")
	errBusAttachmentMissing      = evidenceGapErr("missing attachment chunk")
)

type busChunkStat func(*os.Root, string) (os.FileInfo, error)

func reconstructBusPayloadChunks(stateDir string, refs []string, expectedSHA string, expectedBytes int, viewerSeat, expectedSession string, now time.Time) ([]byte, error) {
	return busChunkStat((*os.Root).Lstat).reconstruct(stateDir, refs, expectedSHA, expectedBytes, viewerSeat, expectedSession, now)
}

func (stat busChunkStat) reconstruct(stateDir string, refs []string, expectedSHA string, expectedBytes int, viewerSeat, expectedSession string, now time.Time) ([]byte, error) {
	if len(refs) == 0 || len(refs) > maxBusChunks || expectedSHA == "" || expectedBytes < 0 || expectedBytes > maxLosslessTransportBytes {
		return nil, evidenceGapErr("invalid attachment chunk metadata or exceeds transport cap")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, root, err := openBusBlobsRoot(stateDir)
	if err != nil {
		return nil, evidenceGapErr("cannot open bus-blobs directory")
	}
	defer root.Close()
	viewer, blobID := strings.TrimSpace(viewerSeat), ""
	var out bytes.Buffer
	for idx, ref := range refs {
		if !validBlobRefRe.MatchString(ref) {
			return nil, evidenceGapErr("invalid attachment reference")
		}
		info, err := stat(root, ref)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, errBusAttachmentMissing
			}
			return nil, fmt.Errorf("%w: cannot stat attachment chunk: %w", errEvidenceGap, err)
		}
		ch, err := readBusChunk(root, ref, info)
		if err != nil || ch.BoundVersion != protocol.SchemaVersion || ch.MetaSHA256 != ch.metadataDigest() {
			return nil, evidenceGapErr("corrupt, substituted or version-mismatched attachment chunk")
		}
		// Enforce seat authorization before expiry and session checks; missing or corrupt
		// blob files fail closed before seat inspection without leaking ref filenames.
		if !ch.permits(viewer) {
			return nil, errBusAttachmentUnauthorized
		}
		if ch.ExpiresAtUnix <= 0 || now.Unix() > ch.ExpiresAtUnix {
			return nil, errBusAttachmentExpired
		}
		if expectedSession != "" && ch.Session != expectedSession {
			return nil, evidenceGapErr("attachment session mismatch")
		}
		if idx == 0 {
			blobID = ch.BlobID
		}
		if blobID == "" || ch.BlobID != blobID || ref != ch.reference() || ch.ChunkTotal != len(refs) || ch.ChunkIndex != idx ||
			ch.WholeSHA256 != expectedSHA || ch.WholeBytes != expectedBytes || digestHex(ch.Data) != ch.ChunkSHA256 || out.Len()+len(ch.Data) > expectedBytes {
			return nil, evidenceGapErr("missing, out-of-order, or sha256-mismatched attachment chunk")
		}
		out.Write(ch.Data)
	}
	assembled := out.Bytes()
	if len(assembled) != expectedBytes || digestHex(assembled) != expectedSHA || !utf8.Valid(assembled) {
		return nil, evidenceGapErr("reconstructed whole-payload sha256 or UTF-8 verification failed")
	}
	return assembled, nil
}
