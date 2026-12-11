package protocol

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// SchemaVersion is the P0 open protocol envelope version.
const SchemaVersion = "v1"

// MaxSummaryBytes bounds envelope summaries to prevent raw body leaks.
const MaxSummaryBytes = 4096

var sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// DataClass classifies sensitivity tiers (P0..P3) per the Confidentiality Iron Rule.
type DataClass string

const (
	DataClassP0 DataClass = "P0" // Public schemas, synthetic fixtures, audited benchmarks
	DataClassP1 DataClass = "P1" // Internal roadmaps & general designs
	DataClassP2 DataClass = "P2" // Confidential source & workspace slices
	DataClassP3 DataClass = "P3" // Core secrets (cloud-only, never leaves trust boundary)
)

// RiskLevel defines the R0/R1/R2 unattended safety tiers.
type RiskLevel string

const (
	RiskR0 RiskLevel = "R0" // Read-only
	RiskR1 RiskLevel = "R1" // Reversible writes inside OS-sandboxed worktree
	RiskR2 RiskLevel = "R2" // Destructive/egress/push/install/grant -> human owner approval required
)

// Envelope is the P0 versioned cross-seat message header (no raw private body inline).
type Envelope struct {
	SchemaVersion  string    `json:"schema_version"`
	EnvelopeID     string    `json:"envelope_id"`
	TaskID         string    `json:"task_id"`
	StageID        string    `json:"stage_id"`
	FromSeat       string    `json:"from_seat"`
	ToSeat         string    `json:"to_seat"`
	Kind           string    `json:"kind"`
	DataClass      DataClass `json:"data_class"`
	Summary        string    `json:"summary"`
	ArtifactRef    string    `json:"artifact_ref,omitempty"`
	ArtifactSHA256 string    `json:"artifact_sha256,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// Validate enforces P0 envelope invariants, including banning P3 egress and bounding summary size.
func (e Envelope) Validate() error {
	if e.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schema_version %q", e.SchemaVersion)
	}
	if strings.TrimSpace(e.EnvelopeID) == "" || len(e.EnvelopeID) < 8 || strings.TrimSpace(e.TaskID) == "" || strings.TrimSpace(e.StageID) == "" || strings.TrimSpace(e.FromSeat) == "" || strings.TrimSpace(e.ToSeat) == "" {
		return errors.New("missing required envelope routing fields")
	}
	for _, value := range []string{e.EnvelopeID, e.TaskID, e.StageID, e.FromSeat, e.ToSeat, e.Summary, e.ArtifactRef, e.ArtifactSHA256} {
		if hasControl(value) {
			return errors.New("control character forbidden in envelope")
		}
	}
	switch e.Kind {
	case "brief", "proposal", "critique", "vote", "verdict", "halt", "handoff":
	default:
		return fmt.Errorf("invalid envelope kind %q", e.Kind)
	}
	switch e.DataClass {
	case DataClassP0, DataClassP1, DataClassP2:
	case DataClassP3:
		return errors.New("P3 core secrets forbidden in envelope")
	default:
		return fmt.Errorf("invalid data_class %q", e.DataClass)
	}
	if len(e.Summary) > MaxSummaryBytes {
		return fmt.Errorf("summary exceeds %d bytes", MaxSummaryBytes)
	}
	if e.ArtifactSHA256 != "" && !sha256HexRe.MatchString(e.ArtifactSHA256) {
		return errors.New("invalid artifact_sha256 format")
	}
	if e.CreatedAt.IsZero() {
		return errors.New("created_at required")
	}
	return nil
}
