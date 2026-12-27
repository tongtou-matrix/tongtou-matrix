package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

// errD09Unconfigured is returned when d09.json is absent. Callers that seal a
// bus verdict treat a missing snapshot as unconfigured. A present file that
// cannot be read or bound is a hard gap.
var errD09Unconfigured = errors.New("EVIDENCE_GAP: d09 snapshot unconfigured")

var d09CommitRe = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func resolveBusSealDir(rawDir string) (string, error) {
	if rawDir == "." {
		return "", evidenceGapErr("d09 state directory unresolved")
	}
	stateDir, err := resolveStateDir(rawDir)
	if err != nil {
		return "", evidenceGapErr("d09 state directory unresolved")
	}
	return stateDir, nil
}

func gateBusD09(rawDir string, require bool) error {
	stateDir, err := resolveBusSealDir(rawDir)
	if err != nil {
		return err
	}
	return gateBusD09Resolved(stateDir, require)
}

func gateBusD09Resolved(stateDir string, require bool) error {
	configured, err := d09ConfigRequires(stateDir)
	if err != nil {
		return err
	}
	err = checkPostCommitSnapshot(stateDir)
	if errors.Is(err, errD09Unconfigured) && !require && !configured {
		return nil
	}
	return err
}

func d09ConfigRequires(stateDir string) (bool, error) {
	info, err := os.Lstat(filepath.Join(stateDir, "d09.required"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return false, evidenceGapErr("invalid or inaccessible d09.required")
	}
	return true, nil
}

func checkPostCommitSnapshot(dir string) error {
	if strings.TrimSpace(dir) == "" || dir == "." {
		return evidenceGapErr("EVIDENCE_GAP: d09 state directory unresolved")
	}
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
	base := strings.TrimSpace(declared.BaseCommit)
	if strings.TrimSpace(declared.RepoDir) == "" || !d09CommitRe.MatchString(base) || strings.TrimSpace(declared.ReceiptPath) == "" {
		return evidenceGapErr("EVIDENCE_GAP: d09 binding incomplete")
	}
	receipt, rerr := readIndependentReceipt(declared.ReceiptPath)
	if rerr != nil {
		return evidenceGapErr("EVIDENCE_GAP: d09 observation missing")
	}
	head, herr := observedGitHead(declared.RepoDir)
	if herr != nil {
		return evidenceGapErr("EVIDENCE_GAP: d09 observation missing")
	}
	diff, derr := gitOneShot(context.Background(), declared.RepoDir, nil, "diff", base+".."+head)
	if derr != nil {
		return evidenceGapErr("EVIDENCE_GAP: d09 observation missing")
	}
	again, aerr := observedGitHead(declared.RepoDir)
	if aerr != nil || again != head {
		return evidenceGapErr("EVIDENCE_GAP: d09 observation missing")
	}
	declared.ObservedReceipt = digestHex(receipt)
	declared.ObservedHead = head
	declared.ObservedDiff = digestHex(diff)
	return seal.VerifyD09Seal(declared)
}

func observedGitHead(repo string) (string, error) {
	out, err := gitOneShot(context.Background(), repo, nil, "rev-parse", "HEAD")
	head := strings.TrimSpace(string(out))
	if err != nil || !d09CommitRe.MatchString(head) {
		return "", errors.New("EVIDENCE_GAP: d09 observation missing")
	}
	return head, nil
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
	opened, serr := f.Stat()
	if serr != nil || !opened.Mode().IsRegular() {
		return nil, errors.New("EVIDENCE_GAP: receipt is not a regular file")
	}
	buf, err := io.ReadAll(io.LimitReader(f, int64(seal.MaxArtifactBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(buf) == 0 {
		return nil, errors.New("EVIDENCE_GAP: receipt is empty")
	}
	if len(buf) > seal.MaxArtifactBytes {
		return nil, errors.New("EVIDENCE_GAP: receipt exceeds cap")
	}
	return buf, nil
}
