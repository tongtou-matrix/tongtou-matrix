package evidence

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type PackInput struct {
	StateDir                string
	PackID                  string
	RouteMode               string
	ReviewSourceKind        ReviewSourceKind
	ReviewOutcome           ReviewOutcome
	DissentRecords          []DissentRecord
	Author                  provenance.Record
	Reviewer                provenance.Reviewer
	Reviewers               []provenance.Reviewer
	ExportedAuditChainValid bool
	Rollback                any
	Summary                 string
	Attachments             map[string][]byte
}

// BuildPack fixes all final bytes in memory before creating an immutable directory.
func BuildPack(in PackInput) (string, EvidenceManifest, error) {
	if err := ValidPackID(in.PackID); err != nil {
		return "", EvidenceManifest{}, err
	}
	files, artifacts, rollbackSHA, summarySHA, err := preparePackFiles(in.Rollback, in.Summary, in.Attachments)
	if err != nil {
		return "", EvidenceManifest{}, err
	}
	m := EvidenceManifest{
		SchemaVer: SchemaVerV1, PackID: in.PackID, RouteMode: in.RouteMode,
		ReviewSourceKind: in.ReviewSourceKind, ReviewOutcome: in.ReviewOutcome,
		DissentRecords: in.DissentRecords, Author: in.Author, Reviewer: in.Reviewer,
		ExportedAuditChainValid: in.ExportedAuditChainValid,
		AuditChainStatusSource:  AuditChainStatusSource, ProofBoundary: CanonicalProofBoundaryV1,
		RollbackSHA256: rollbackSHA, SummarySHA256: summarySHA, Artifacts: artifacts,
	}
	if err := ValidateManifestSemantics(m); err != nil {
		return "", EvidenceManifest{}, err
	}
	canonical, err := json.Marshal(m)
	if err != nil {
		return "", EvidenceManifest{}, err
	}
	m.ManifestContentSHA256 = hashBytes(append(canonical, '\n'))
	manifest, err := finalizeManifestBytes(m)
	if err != nil {
		return "", EvidenceManifest{}, err
	}
	files["manifest.json"] = manifest
	path, err := writeImmutablePack(in.StateDir, in.PackID, files)
	if err != nil {
		return "", EvidenceManifest{}, err
	}
	return path, m, nil
}

func preparePackFiles(rollbackIn any, summaryIn string, attachments map[string][]byte) (map[string][]byte, []Artifact, string, string, error) {
	if redact.ClassifyFragments([]string{summaryIn}, nil) == protocol.DataClassP3 {
		return nil, nil, "", "", redact.ErrRedactionFailed
	}
	rollback, err := json.Marshal(rollbackIn)
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("marshal rollback: %w", err)
	}
	if redact.ClassifyFragments([]string{string(rollback)}, nil) == protocol.DataClassP3 {
		return nil, nil, "", "", redact.ErrRedactionFailed
	}
	rollback, err = redact.RedactFinalBytes(append(rollback, '\n'))
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("redact rollback: %w", err)
	}
	rollback = appendNewline(rollback)
	cleanSummary, err := redact.RedactPlainText(summaryIn)
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("redact summary: %w", err)
	}
	summary := []byte(cleanSummary)
	summary, _, err = seal.SealBytes(summary, "summary.md")
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("seal summary: %w", err)
	}
	if err := redact.VerifyCleanFinalBytes(rollback); err != nil {
		return nil, nil, "", "", fmt.Errorf("scan core: %w", err)
	}
	if err := redact.VerifyCleanPlainText(string(summary)); err != nil {
		return nil, nil, "", "", fmt.Errorf("scan core: %w", err)
	}
	files := map[string][]byte{"rollback.json": rollback, "summary.md": summary}
	names := make([]string, 0, len(attachments))
	for name := range attachments {
		if err := ValidArtifactFilename(name); err != nil {
			return nil, nil, "", "", err
		}
		names = append(names, name)
	}
	slices.Sort(names)
	var artifacts []Artifact
	for _, name := range names {
		raw := attachments[name]
		if supportedText(name) && redact.ClassifyFragments([]string{string(raw)}, nil) == protocol.DataClassP3 {
			return nil, nil, "", "", redact.ErrRedactionFailed
		}
		status := HashOnlyNotScanned
		if supportedText(name) {
			if strings.EqualFold(filepath.Ext(name), ".json") {
				raw, err = redact.RedactFinalBytes(raw)
			} else {
				var clean string
				clean, err = redact.RedactPlainText(string(raw))
				raw = []byte(clean)
			}
			if err != nil {
				return nil, nil, "", "", fmt.Errorf("redact attachment %s: %w", name, err)
			}
			if err := redact.VerifyCleanPlainText(string(raw)); err != nil {
				return nil, nil, "", "", fmt.Errorf("scan attachment %s: %w", name, err)
			}
			status = ScannedClean
		}
		files[name] = raw
		artifacts = append(artifacts, Artifact{Name: name, SHA256: hashBytes(raw), SizeBytes: len(raw), ContentScanStatus: status})
	}
	return files, artifacts, hashBytes(rollback), hashBytes(summary), nil
}

func finalizeManifestBytes(m any) ([]byte, error) {
	manifest, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	manifest = append(manifest, '\n')
	if redact.ClassifyFragments([]string{string(manifest)}, nil) == protocol.DataClassP3 {
		return nil, redact.ErrRedactionFailed
	}
	if err := redact.VerifyCleanFinalBytes(manifest); err != nil {
		return nil, fmt.Errorf("scan manifest: %w", err)
	}
	return manifest, nil
}

func writeImmutablePack(stateDir, packID string, files map[string][]byte) (string, error) {
	dir, err := createPackDirectory(stateDir, packID)
	if err != nil {
		return "", err
	}
	writeNames := make([]string, 0, len(files))
	for name := range files {
		writeNames = append(writeNames, name)
	}
	slices.Sort(writeNames)
	for _, name := range writeNames {
		if err := dir.write(name, files[name]); err != nil {
			dir.rollback(writeNames)
			return "", fmt.Errorf("write evidence %s: %w", name, err)
		}
	}
	if err := dir.publish(); err != nil {
		dir.rollback(writeNames)
		return "", fmt.Errorf("publish evidence pack: %w", err)
	}
	dir.close()
	return filepath.Join(stateDir, "evidence", packID), nil
}

func appendNewline(b []byte) []byte {
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return append(b, '\n')
	}
	return b
}
