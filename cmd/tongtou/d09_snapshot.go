package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func checkPostCommitSnapshot(dir string) error {
	path := filepath.Join(dir, "d09.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return evidenceGapErr("EVIDENCE_GAP: d09 snapshot unreadable")
	}
	var declared seal.D09Seal
	if err := json.Unmarshal(raw, &declared); err != nil {
		return evidenceGapErr("EVIDENCE_GAP: d09 snapshot unreadable")
	}
	out, herr := gitOneShot(context.Background(), dir, nil, "rev-parse", "HEAD")
	head := strings.TrimSpace(string(out))
	if herr != nil || head == "" {
		declared.ObservedHead, declared.ObservedDiff, declared.ObservedReceipt = "", "", ""
		return seal.VerifyD09Seal(declared)
	}
	declared.ObservedHead = head
	diff, derr := gitOneShot(context.Background(), dir, nil, "diff", "HEAD")
	if derr != nil {
		declared.ObservedHead, declared.ObservedDiff, declared.ObservedReceipt = "", "", ""
		return seal.VerifyD09Seal(declared)
	}
	declared.ObservedDiff = digestHex(diff)
	declared.ObservedReceipt = digestHex(raw)
	return seal.VerifyD09Seal(declared)
}
