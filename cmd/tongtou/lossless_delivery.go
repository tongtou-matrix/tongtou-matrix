package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	if err := verifyBytesWithRedactFinal(effective); err != nil {
		return deliveryBytes{}, evidenceGapErr("redaction verification failed")
	}
	rec := deliveryBytes{OriginalBytes: len(original), OriginalSHA256: digestHex(original)}
	if bytes.Equal(original, effective) {
		return rec, nil
	}
	rec.IsSanitizedDerivative = true
	rec.DerivativeSHA256 = digestHex(effective)
	if rec.DerivativeSHA256 == "" || rec.DerivativeSHA256 == rec.OriginalSHA256 {
		return deliveryBytes{}, evidenceGapErr("derivative digest collided with original")
	}
	return rec, nil
}

func sealCaliberASynthesis(runID, synthesis string) (string, []string, error) {
	return sealCaliberAChecked(runID, synthesis)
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
	path := "/tongtou/verdict/" + runID + ".md"
	artifact, res, err := seal.SealBytes([]byte(strings.Join(lines, "\n")), path)
	if err != nil {
		return "", evasions, evidenceGapErr("caliber seal failed")
	}
	fullSum := sha256.Sum256(artifact)
	full := hex.EncodeToString(fullSum[:])
	if err := seal.VerifyDomainDigestWithPath(seal.DomainCaliberAPrefix, seal.DomainCaliberAPrefix, res.SHA256_16, nil, artifact, full, path); err != nil {
		return "", evasions, evidenceGapErr("caliber seal failed")
	}
	return res.SHA256_16, evasions, nil
}

func rejectAcceptOnPreview(previewOnly bool, verdict string) error {
	if previewOnly && strings.EqualFold(strings.TrimSpace(verdict), "ACCEPT") {
		return evidenceGapErr("EVIDENCE_GAP: truncated preview cannot ACCEPT")
	}
	return nil
}
