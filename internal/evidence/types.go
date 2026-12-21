// Package evidence builds private, immutable evidence packs and verifies them offline.
package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

const CanonicalProofBoundaryV1 = "OFFLINE_VERIFY_PROVES_PACK_INTEGRITY_AND_PROVENANCE_RECORD_CONSISTENCY_ONLY_NOT_UNLOGGED_RUNTIME_EXCLUSION"
const AuditChainStatusSource = "exporter_claimed_from_local_store"
const ScannedClean = "SCANNED_CLEAN"
const HashOnlyNotScanned = "HASH_ONLY_NOT_SCANNED"

var (
	ErrGitWorktreeForbidden                = errors.New("evidence under Git worktree forbidden")
	ErrUnsupportedPlatformIsolation        = errors.New("platform isolation unsupported")
	ErrBaselineDrillCannotClaimIndependent = errors.New("baseline drill cannot claim independent review")
	ErrSelfReviewDetected                  = errors.New("self review detected")
	ErrUnresolvedDissent                   = errors.New("unresolved dissent")
	ErrInvalidManifest                     = errors.New("invalid evidence manifest")
	ErrPackExists                          = errors.New("evidence pack already exists")
	ErrUnknownSchemaVersion                = errors.New("ERR_UNKNOWN_SCHEMA_VERSION")
	ErrUnknownField                        = errors.New("ERR_UNKNOWN_FIELD")
	ErrTamperedOrInconsistentVerdict       = errors.New("ERR_TAMPERED_OR_INCONSISTENT_VERDICT")
	ErrStaleEvidence                       = errors.New("ERR_STALE_EVIDENCE")
)

var flatName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func validFlatName(name string) bool {
	return flatName.MatchString(name) && name != "." && name != ".." &&
		!strings.Contains(name, "..") && !strings.ContainsAny(name, "/\\") &&
		!strings.HasPrefix(name, ".") && filepath.Base(name) == name
}

// ValidPackID rejects path traversal before any file system operation.
func ValidPackID(id string) error {
	if !validFlatName(id) {
		return fmt.Errorf("invalid pack ID: %q", id)
	}
	return nil
}

// ValidArtifactFilename accepts only a unique, flat, non-reserved component.
func ValidArtifactFilename(name string) error {
	if !validFlatName(name) || slices.Contains([]string{"manifest.json", "rollback.json", "summary.md"}, name) {
		return fmt.Errorf("invalid artifact filename: %q", name)
	}
	return nil
}

type ReviewSourceKind string
type ReviewOutcome string

const (
	SourceNone               ReviewSourceKind = "none"
	SourceBaselineDrill      ReviewSourceKind = "baseline_drill"
	SourceInjectedReviewer   ReviewSourceKind = "injected_reviewer"
	OutcomeSingleSeat        ReviewOutcome    = "single_seat"
	OutcomeBaselineDrillPass ReviewOutcome    = "baseline_drill_pass"
	OutcomeIndependentPass   ReviewOutcome    = "independent_pass"
	OutcomeDissentUnresolved ReviewOutcome    = "dissent_unresolved"
	OutcomeRevise            ReviewOutcome    = "revise"
	OutcomeBlock             ReviewOutcome    = "block"
)

type DissentRecord struct {
	Reason   string `json:"reason"`
	Resolved bool   `json:"resolved"`
}

type Artifact struct {
	Name              string `json:"name"`
	SHA256            string `json:"sha256"`
	SizeBytes         int    `json:"size_bytes"`
	ContentScanStatus string `json:"content_scan_status"`
}

type EvidenceManifest struct {
	SchemaVer               string              `json:"schema_ver"`
	PackID                  string              `json:"pack_id"`
	RouteMode               string              `json:"route_mode"`
	ReviewSourceKind        ReviewSourceKind    `json:"review_source_kind"`
	ReviewOutcome           ReviewOutcome       `json:"review_outcome"`
	DissentRecords          []DissentRecord     `json:"dissent_records"`
	Author                  provenance.Record   `json:"author"`
	Reviewer                provenance.Reviewer `json:"reviewer"`
	ExportedAuditChainValid bool                `json:"exported_audit_chain_valid"`
	AuditChainStatusSource  string              `json:"audit_chain_status_source"`
	ProofBoundary           string              `json:"proof_boundary"`
	RollbackSHA256          string              `json:"rollback_sha256"`
	SummarySHA256           string              `json:"summary_sha256"`
	Artifacts               []Artifact          `json:"artifacts"`
	ManifestContentSHA256   string              `json:"manifest_content_sha256"`
}

type VerifyResult struct {
	SchemaVer           string                    `json:"schema_ver,omitempty"`
	IntegrityOK         bool                      `json:"integrity_ok"`
	ReviewSatisfied     bool                      `json:"review_satisfied"`
	DrillOK             bool                      `json:"drill_ok"`
	OfficialPass        bool                      `json:"official_pass"`
	CanStampIndependent bool                      `json:"can_stamp_independent"`
	BillingMode         string                    `json:"billing_mode,omitempty"`
	CostUnknown         bool                      `json:"cost_unknown,omitempty"`
	SeatHeterogeneity   string                    `json:"seat_heterogeneity,omitempty"`
	BypassedItems       []string                  `json:"bypassed_items,omitempty"`
	DegradedSeats       []provenance.DegradedSeat `json:"degraded_seats,omitempty"`
	Manifest            EvidenceManifest          `json:"manifest"`
	ManifestV2          *EvidenceManifestV2       `json:"manifest_v2,omitempty"`
}

func hasOpenDissent(records []DissentRecord) bool {
	for _, r := range records {
		if !r.Resolved {
			return true
		}
	}
	return false
}

// ValidateManifestSemantics is shared by pack construction and offline verification.
func ValidateManifestSemantics(m EvidenceManifest) error {
	if m.SchemaVer != "v1" || ValidPackID(m.PackID) != nil || len(m.RollbackSHA256) != 64 || len(m.SummarySHA256) != 64 || m.ProofBoundary != CanonicalProofBoundaryV1 ||
		m.AuditChainStatusSource != AuditChainStatusSource {
		return ErrInvalidManifest
	}
	open := hasOpenDissent(m.DissentRecords)
	for _, d := range m.DissentRecords {
		if strings.TrimSpace(d.Reason) == "" {
			return ErrInvalidManifest
		}
	}
	hasReviewer := strings.TrimSpace(m.Reviewer.Seat) != "" || strings.TrimSpace(m.Reviewer.Provider) != "" || strings.TrimSpace(m.Reviewer.Account) != ""
	switch m.RouteMode {
	case "fast":
		if m.ReviewSourceKind != SourceNone || m.ReviewOutcome != OutcomeSingleSeat || len(m.DissentRecords) != 0 || hasReviewer {
			return ErrInvalidManifest
		}
	case "review":
		switch m.ReviewSourceKind {
		case SourceBaselineDrill:
			if m.ReviewOutcome == OutcomeIndependentPass {
				return ErrBaselineDrillCannotClaimIndependent
			}
			if hasReviewer {
				return ErrInvalidManifest
			}
			if m.ReviewOutcome == OutcomeBaselineDrillPass {
				if open {
					return ErrInvalidManifest
				}
			} else if !slices.Contains([]ReviewOutcome{OutcomeDissentUnresolved, OutcomeRevise, OutcomeBlock}, m.ReviewOutcome) || !open {
				return ErrInvalidManifest
			}
		case SourceInjectedReviewer:
			if m.ReviewOutcome == OutcomeIndependentPass {
				v := provenance.EvaluateReviewer(m.Author, m.Reviewer)
				if !v.CanStampIndependent || !v.Allowed || open {
					return ErrInvalidManifest
				}
			} else if !slices.Contains([]ReviewOutcome{OutcomeDissentUnresolved, OutcomeRevise, OutcomeBlock}, m.ReviewOutcome) || !open ||
				strings.TrimSpace(m.Reviewer.Seat) == "" || strings.TrimSpace(m.Reviewer.Provider) == "" || strings.TrimSpace(m.Reviewer.Account) == "" ||
				strings.EqualFold(strings.TrimSpace(m.Reviewer.Seat), strings.TrimSpace(m.Author.OriginSeat)) {
				return ErrInvalidManifest
			}
		default:
			return ErrInvalidManifest
		}
	default:
		return ErrInvalidManifest
	}
	return validateArtifacts(m.Artifacts)
}

func validateArtifacts(artifacts []Artifact) error {
	seen := map[string]bool{"manifest.json": true, "rollback.json": true, "summary.md": true}
	for _, a := range artifacts {
		if ValidArtifactFilename(a.Name) != nil || seen[a.Name] || len(a.SHA256) != 64 || a.SizeBytes < 0 {
			return ErrInvalidManifest
		}
		seen[a.Name] = true
		want := HashOnlyNotScanned
		if supportedText(a.Name) {
			want = ScannedClean
		}
		if a.ContentScanStatus != want {
			return ErrInvalidManifest
		}
	}
	return nil
}

func supportedText(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".json", ".md", ".txt", ".log", ".yaml", ".yml":
		return true
	}
	return false
}

func hashBytes(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
