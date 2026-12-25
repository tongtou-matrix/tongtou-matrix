package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

// errD09Unconfigured is returned when d09.json is absent. Callers that seal a
// bus verdict treat a missing snapshot as unconfigured. A present file that
// cannot be read or bound is a hard gap.
var errD09Unconfigured = errors.New("EVIDENCE_GAP: d09 snapshot unconfigured")

func checkPostCommitSnapshot(dir string) error {
	path := filepath.Join(dir, "d09.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return errD09Unconfigured
		}
		return evidenceGapErr("EVIDENCE_GAP: d09 snapshot unreadable")
	}
	var declared seal.D09Seal
	if err := json.Unmarshal(raw, &declared); err != nil {
		return evidenceGapErr("EVIDENCE_GAP: d09 snapshot unreadable")
	}
	if strings.TrimSpace(declared.RepoDir) == "" || strings.TrimSpace(declared.BaseCommit) == "" || strings.TrimSpace(declared.ReceiptPath) == "" {
		return evidenceGapErr("EVIDENCE_GAP: d09 binding incomplete")
	}
	receipt, rerr := readIndependentReceipt(declared.ReceiptPath)
	if rerr != nil {
		clearD09Observation(&declared)
		return seal.VerifyD09Seal(declared)
	}
	declared.ObservedReceipt = digestHex(receipt)
	out, herr := gitOneShot(context.Background(), declared.RepoDir, nil, "rev-parse", "HEAD")
	head := strings.TrimSpace(string(out))
	if herr != nil || head == "" {
		clearD09Observation(&declared)
		return seal.VerifyD09Seal(declared)
	}
	declared.ObservedHead = head
	diff, derr := gitOneShot(context.Background(), declared.RepoDir, nil, "diff", declared.BaseCommit+".."+head)
	if derr != nil {
		clearD09Observation(&declared)
		return seal.VerifyD09Seal(declared)
	}
	declared.ObservedDiff = digestHex(diff)
	return seal.VerifyD09Seal(declared)
}

func clearD09Observation(s *seal.D09Seal) {
	s.ObservedHead, s.ObservedDiff, s.ObservedReceipt = "", "", ""
}

func readIndependentReceipt(path string) ([]byte, error) {
	if path == "" || strings.Contains(path, "..") || strings.Contains(path, "\x00") {
		return nil, errors.New("EVIDENCE_GAP: receipt path rejected")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("EVIDENCE_GAP: receipt is not a regular file")
	}
	base := filepath.Base(path)
	if base == "." || base == ".." {
		return nil, errors.New("EVIDENCE_GAP: receipt path rejected")
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(base)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, int64(seal.MaxArtifactBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(buf) > seal.MaxArtifactBytes {
		return nil, errors.New("EVIDENCE_GAP: receipt exceeds cap")
	}
	return buf, nil
}
