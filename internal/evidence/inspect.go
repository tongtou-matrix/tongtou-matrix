package evidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type PackSummary struct {
	SchemaVer         string        `json:"schema_ver,omitempty"`
	PackID            string        `json:"pack_id"`
	PackPath          string        `json:"pack_path"`
	ModTimeUTC        time.Time     `json:"mod_time_utc"`
	RouteMode         string        `json:"route_mode"`
	ReviewOutcome     ReviewOutcome `json:"review_outcome"`
	IntegrityOK       bool          `json:"integrity_ok"`
	ReviewSatisfied   bool          `json:"review_satisfied"`
	DrillOK           bool          `json:"drill_ok"`
	OfficialPass      bool          `json:"official_pass,omitempty"`
	SeatHeterogeneity string        `json:"seat_heterogeneity,omitempty"`
	ExitCode          int           `json:"exit_code"`
	VerifyError       string        `json:"verify_error,omitempty"`
}
type InspectResult struct {
	PackSummary
	PolicyMode             string                    `json:"policy_mode,omitempty"`
	BillingMode            string                    `json:"billing_mode,omitempty"`
	CostUnknown            bool                      `json:"cost_unknown,omitempty"`
	CanStampIndependent    bool                      `json:"can_stamp_independent,omitempty"`
	BypassedItems          []string                  `json:"bypassed_items,omitempty"`
	DegradedSeats          []provenance.DegradedSeat `json:"degraded_seats,omitempty"`
	Fingerprint            *ProvenanceFingerprint    `json:"provenance_fingerprint,omitempty"`
	Summary                string                    `json:"summary"`
	Rollback               json.RawMessage           `json:"rollback"`
	Attachments            []Artifact                `json:"attachments"`
	ProofBoundary          string                    `json:"proof_boundary"`
	AuditChainStatusSource string                    `json:"audit_chain_status_source"`
}
type RollbackEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}
type RollbackFileStatus struct {
	Path           string `json:"path"`
	ExpectedSHA256 string `json:"expected_sha256"`
	ActualSHA256   string `json:"actual_sha256,omitempty"`
	Status         string `json:"status"`
}
type RollbackCheckResult struct {
	IntegrityOK  bool                 `json:"integrity_ok"`
	SafeToApply  bool                 `json:"safe_to_apply"`
	PathSafe     bool                 `json:"path_safe"`
	ContentMatch bool                 `json:"content_match"`
	EntryCount   int                  `json:"entry_count"`
	Entries      []RollbackFileStatus `json:"entries"`
	ExitCode     int                  `json:"exit_code"`
}

func cleanAbsoluteDir(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("clean absolute directory required")
	}
	if runtime.GOOS == "windows" {
		return ErrUnsupportedPlatformIsolation
	}
	current := filepath.VolumeName(path) + string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(path, current), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0022 != 0 {
			return fmt.Errorf("unsafe directory")
		}
	}
	return nil
}
func ListPacks(evidenceRoot string) ([]PackSummary, error) {
	if _, err := os.Lstat(evidenceRoot); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	out, err := listPacksBound(evidenceRoot)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b PackSummary) int {
		if n := b.ModTimeUTC.Compare(a.ModTimeUTC); n != 0 {
			return n
		}
		return strings.Compare(a.PackID, b.PackID)
	})
	return out, nil
}
func InspectPack(packPath string) (InspectResult, error) {
	var out InspectResult
	fail := func(err error) (InspectResult, error) {
		out.IntegrityOK, out.ReviewSatisfied, out.DrillOK, out.OfficialPass, out.CanStampIndependent, out.ExitCode = false, false, false, false, false, 3
		out.VerifyError = err.Error()
		return out, err
	}
	out.PackID, out.PackPath = filepath.Base(packPath), packPath
	v, err := VerifyPack(packPath)
	out.SchemaVer = v.SchemaVer
	out.IntegrityOK, out.ReviewSatisfied, out.DrillOK = v.IntegrityOK, v.ReviewSatisfied, v.DrillOK
	out.OfficialPass, out.CanStampIndependent = v.OfficialPass, v.CanStampIndependent
	out.BillingMode, out.CostUnknown = v.BillingMode, v.CostUnknown
	out.SeatHeterogeneity, out.BypassedItems, out.DegradedSeats = v.SeatHeterogeneity, v.BypassedItems, v.DegradedSeats
	out.ExitCode = ExitCode(v, err, false)
	if err != nil {
		return fail(err)
	}
	dir, err := openPackDirectory(packPath)
	if err != nil {
		return fail(err)
	}
	defer dir.close()
	summary, err := dir.read("summary.md")
	if err != nil {
		return fail(err)
	}
	rollback, err := dir.read("rollback.json")
	if err != nil {
		return fail(err)
	}
	if err := rejectDuplicateKeys(rollback); err != nil {
		return fail(err)
	}
	if hashBytes(summary) != v.Manifest.SummarySHA256 || hashBytes(rollback) != v.Manifest.RollbackSHA256 {
		return fail(ErrInvalidManifest)
	}
	out.Summary, out.Rollback = string(summary), rollback
	out.RouteMode, out.ReviewOutcome = v.Manifest.RouteMode, v.Manifest.ReviewOutcome
	out.ProofBoundary, out.AuditChainStatusSource = v.Manifest.ProofBoundary, v.Manifest.AuditChainStatusSource
	out.Attachments = v.Manifest.Artifacts
	if v.ManifestV2 != nil {
		out.PolicyMode = v.ManifestV2.PolicyMode
		fp := v.ManifestV2.Fingerprint
		out.Fingerprint = &fp
	}
	return out, nil
}
func ReadVerifiedArtifact(packPath, filename string) ([]byte, VerifyResult, error) {
	if err := ValidArtifactFilename(filename); err != nil {
		return nil, VerifyResult{}, err
	}
	v, err := VerifyPack(packPath)
	if err != nil || !v.IntegrityOK {
		if err == nil {
			err = ErrInvalidManifest
		}
		return nil, v, err
	}
	var artifact *Artifact
	for i := range v.Manifest.Artifacts {
		if v.Manifest.Artifacts[i].Name == filename {
			artifact = &v.Manifest.Artifacts[i]
			break
		}
	}
	if artifact == nil || artifact.ContentScanStatus != ScannedClean {
		return nil, v, ErrInvalidManifest
	}
	dir, err := openPackDirectory(packPath)
	if err != nil {
		return nil, v, err
	}
	defer dir.close()
	b, err := dir.read(filename)
	if err == nil && (len(b) != artifact.SizeBytes || hashBytes(b) != artifact.SHA256) {
		err = ErrInvalidManifest
	}
	if err != nil {
		return nil, v, err
	}
	if err := redact.VerifyCleanFinalBytes(b); err != nil {
		return nil, v, err
	}
	if redact.ClassifyFragments([]string{string(b)}, nil) == protocol.DataClassP3 {
		return nil, v, ErrInvalidManifest
	}
	return b, v, nil
}
func validRollbackPath(path, expected string) bool {
	if !filepath.IsLocal(path) || filepath.Clean(path) != path || strings.Contains(path, "\\") || len(expected) != 64 {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	_, err := hex.DecodeString(expected)
	return err == nil
}
func inspectRollbackFile(rootFD int, e RollbackEntry) (RollbackFileStatus, error) {
	s := RollbackFileStatus{Path: e.Path, ExpectedSHA256: e.SHA256}
	if !validRollbackPath(e.Path, e.SHA256) {
		s.Status = "UNSAFE_PATH"
		return s, nil
	}
	f, status, err := openRollbackAt(rootFD, e.Path)
	if err != nil {
		return s, err
	}
	if status != "" {
		s.Status = status
		return s, nil
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return s, err
	}
	s.ActualSHA256 = hex.EncodeToString(h.Sum(nil))
	s.Status = "DRIFT"
	if s.ActualSHA256 == e.SHA256 {
		s.Status = "MATCH"
	}
	return s, nil
}
func CheckRollback(packPath, targetRoot string) (RollbackCheckResult, error) {
	out := RollbackCheckResult{ExitCode: 3}
	v, err := VerifyPack(packPath)
	if err != nil {
		return out, err
	}
	out.IntegrityOK = v.IntegrityOK
	if err := cleanAbsoluteDir(targetRoot); err != nil {
		return out, err
	}
	dir, err := openPackDirectory(packPath)
	if err != nil {
		return out, err
	}
	raw, err := dir.read("rollback.json")
	dir.close()
	if err != nil {
		return out, err
	}
	if hashBytes(raw) != v.Manifest.RollbackSHA256 {
		return out, ErrInvalidManifest
	}
	if err := rejectDuplicateKeys(raw); err != nil {
		return out, err
	}
	if len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' {
		return out, ErrInvalidManifest
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return out, ErrInvalidManifest
	}
	if _, ok := keys["entries"]; !ok || len(keys) != 1 {
		return out, ErrInvalidManifest
	}
	var rollback struct {
		Entries []RollbackEntry `json:"entries"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rollback); err != nil {
		return out, ErrInvalidManifest
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return out, ErrInvalidManifest
	}
	if rollback.Entries == nil {
		return out, ErrInvalidManifest
	}
	root, err := openRollbackRoot(targetRoot)
	if err != nil {
		return out, err
	}
	defer closeRollbackRoot(root)
	out.EntryCount, out.SafeToApply, out.PathSafe, out.ContentMatch, out.ExitCode = len(rollback.Entries), true, true, true, 0
	for _, entry := range rollback.Entries {
		s, err := inspectRollbackFile(root, entry)
		if err != nil {
			out.ExitCode = 3
			return out, err
		}
		out.Entries = append(out.Entries, s)
		switch s.Status {
		case "UNSAFE_PATH":
			out.SafeToApply, out.PathSafe, out.ContentMatch, out.ExitCode = false, false, false, 3
		case "DRIFT", "MISSING":
			out.SafeToApply, out.ContentMatch = false, false
			if out.ExitCode == 0 {
				out.ExitCode = 4
			}
		}
	}
	return out, nil
}
