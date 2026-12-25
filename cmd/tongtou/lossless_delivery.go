package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

type deliveryBytes struct {
	OriginalBytes         int
	OriginalSHA256        string
	IsSanitizedDerivative bool
	DerivativeSHA256      string
}

func classifyDeliveryBytes(original, effective []byte) (deliveryBytes, error) {
	if original == nil {
		return deliveryBytes{}, evidenceGapErr("original bytes missing")
	}
	rec := deliveryBytes{OriginalBytes: len(original), OriginalSHA256: digestHex(original)}
	if bytes.Equal(original, effective) {
		return rec, nil
	}
	if err := verifyBytesWithRedactFinal(effective); err != nil {
		return deliveryBytes{}, evidenceGapErr("redaction verification failed")
	}
	rec.IsSanitizedDerivative = true
	rec.DerivativeSHA256 = digestHex(effective)
	if rec.DerivativeSHA256 == "" || rec.DerivativeSHA256 == rec.OriginalSHA256 {
		return deliveryBytes{}, evidenceGapErr("derivative digest collided with original")
	}
	return rec, nil
}

func sealCaliberAChecked(runID, synthesis string) (string, []string, error) {
	norm := strings.ReplaceAll(synthesis, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	evasions := seal.FindEvasionPhrases(norm)
	lines := strings.Split(norm, "\n")
	for i, ln := range lines {
		if strings.HasPrefix(ln, "path:") || strings.HasPrefix(ln, "path=") ||
			strings.HasPrefix(ln, "sha256_16:") || strings.HasPrefix(ln, "sha256_16=") {
			lines[i] = " " + ln
		}
	}
	_, res, err := seal.SealBytes([]byte(strings.Join(lines, "\n")), "/tongtou/verdict/"+runID+".md")
	if err != nil {
		return "", evasions, evidenceGapErr("caliber seal failed")
	}
	return res.SHA256_16, evasions, nil
}

type spilledBytes struct {
	RelPath        string
	OriginalBytes  int
	OriginalSHA256 string
}

func spillLosslessBytes(stateDir string, raw []byte) (spilledBytes, error) {
	if strings.TrimSpace(stateDir) == "" {
		return spilledBytes{}, evidenceGapErr("state dir missing for lossless spill")
	}
	dir := filepath.Join(stateDir, "lossless")
	if err := privateDirectory(dir); err != nil {
		return spilledBytes{}, err
	}
	sum := digestHex(raw)
	name := "spill-" + sum + ".bin"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return spilledBytes{}, err
	}
	got, err := os.ReadFile(path)
	if err != nil {
		return spilledBytes{}, err
	}
	if digestHex(got) != sum || !bytes.Equal(got, raw) {
		return spilledBytes{}, evidenceGapErr("lossless spill checksum mismatch")
	}
	return spilledBytes{RelPath: filepath.Join("lossless", name), OriginalBytes: len(raw), OriginalSHA256: sum}, nil
}

func readSpilledBytes(stateDir, rel, expectSHA string) ([]byte, error) {
	if strings.Contains(rel, "..") || filepath.IsAbs(rel) {
		return nil, evidenceGapErr("lossless spill path rejected")
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, rel))
	if err != nil {
		return nil, evidenceGapErr("lossless spill unreadable")
	}
	if digestHex(raw) != expectSHA {
		return nil, evidenceGapErr("lossless spill tampered")
	}
	return raw, nil
}

func rejectAcceptOnPreview(previewOnly bool, verdict string) error {
	if previewOnly && strings.EqualFold(strings.TrimSpace(verdict), "ACCEPT") {
		return evidenceGapErr("EVIDENCE_GAP: truncated preview cannot ACCEPT")
	}
	return nil
}

func stageOversizeText(stateDir, text string, limit int) (string, spilledBytes, error) {
	if len(text) <= limit {
		return text, spilledBytes{}, nil
	}
	spilled, err := spillLosslessBytes(stateDir, []byte(text))
	if err != nil {
		return "", spilledBytes{}, err
	}
	ref := fmt.Sprintf("[LOSSLESS rel=%s bytes=%d sha256=%s]", spilled.RelPath, spilled.OriginalBytes, spilled.OriginalSHA256)
	return ref, spilled, nil
}
