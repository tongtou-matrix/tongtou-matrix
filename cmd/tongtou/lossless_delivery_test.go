package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeliveryBytesKeepOriginalAndDerivativeApart(t *testing.T) {
	original := []byte("token sk-live-secret stays in the original")
	clean, prov, err := deriveRedactedPayload(original, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := classifyDeliveryBytes(original, clean)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsSanitizedDerivative || got.OriginalSHA256 != prov.OriginalSHA256 || got.DerivativeSHA256 != prov.DerivativeSHA256 || got.OriginalSHA256 == got.DerivativeSHA256 {
		t.Fatalf("digests collided: %+v prov=%+v", got, prov)
	}
	if _, err := classifyDeliveryBytes(original, []byte("sk-live-secret")); err == nil {
		t.Fatal("dirty derivative was accepted")
	}
}

func TestSealFailureDoesNotForgeDigest(t *testing.T) {
	_, _, err := sealCaliberAChecked("../x", "body")
	if err == nil || !strings.Contains(err.Error(), "ERR_EVIDENCE_GAP") {
		t.Fatalf("seal error: %v", err)
	}
	sha, evasions := sealCaliberASynthesis("../x", "body")
	if sha != "" || evasions != nil {
		t.Fatalf("forged digest %q evasions=%v", sha, evasions)
	}
	okSHA, okEv, err := sealCaliberAChecked("run-ok", "plain synthesis")
	if err != nil || len(okSHA) != 16 || okEv == nil && false {
		t.Fatalf("valid seal sha=%q err=%v", okSHA, err)
	}
}

func TestOversizeSpillRoundTripAndTamper(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(home, ".tongtou-s3-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	raw := []byte(strings.Repeat("R", maxLosslessReviewItemBytes+8))
	inline, spilled, err := stageOversizeText(dir, string(raw), maxLosslessReviewItemBytes)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(inline, spilled.OriginalSHA256) {
		t.Fatalf("inline ref %q", inline)
	}
	info, err := os.Stat(filepath.Join(dir, spilled.RelPath))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info, err)
	}
	got, err := readSpilledBytes(dir, spilled.RelPath, spilled.OriginalSHA256)
	if err != nil || string(got) != string(raw) {
		t.Fatalf("round trip: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, spilled.RelPath), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readSpilledBytes(dir, spilled.RelPath, spilled.OriginalSHA256); err == nil || !strings.Contains(err.Error(), "tampered") {
		t.Fatalf("tamper: %v", err)
	}
	preview, _, err := stageOversizeText(dir, "short", maxLosslessPreviewBytes)
	if err != nil || preview != "short" {
		t.Fatalf("under-limit changed: %q %v", preview, err)
	}
}

func TestPreviewCannotAccept(t *testing.T) {
	if err := rejectAcceptOnPreview(true, "ACCEPT"); err == nil || !strings.Contains(err.Error(), "EVIDENCE_GAP") {
		t.Fatalf("preview accept: %v", err)
	}
	if err := rejectAcceptOnPreview(true, "CONTEST"); err != nil {
		t.Fatal(err)
	}
	if err := rejectAcceptOnPreview(false, "ACCEPT"); err != nil {
		t.Fatal(err)
	}
}
