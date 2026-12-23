package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestUpdateF5EG13aDisabledModeAndLocalRollbackCLI(t *testing.T) {
	origPub := ReleasePublicKeyHex
	ReleasePublicKeyHex = ""
	t.Cleanup(func() { ReleasePublicKeyHex = origPub })

	// EG-13a: without embedded release pubkey or --pubkey-hex, update fails closed immediately (no network!).
	code, out, diag := captureRun(t, "update", "--check", "--json")
	if code == 0 || !strings.Contains(diag, "ERR_UPDATE_DISABLED_EG13A") {
		t.Fatalf("expected ERR_UPDATE_DISABLED_EG13A when unprovisioned, got code=%d out=%q diag=%q", code, out, diag)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("expected JSON EG-13a disclosure, got %q err=%v", out, err)
	}
	if payload["update_enabled"] != false || payload["evidence_gap"] != "EG-13a" {
		t.Fatalf("unexpected EG-13a payload: %+v", payload)
	}

	// Local rollback without .prev fails closed cleanly.
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "tongtou")
	_ = os.WriteFile(bin, []byte("v1.1.0"), 0o755)
	if code, _, diag := captureRun(t, "update", "--rollback", "--target-bin", bin); code == 0 || !strings.Contains(diag, "ERR_UPDATE_ROLLBACK_UNAVAILABLE") {
		t.Fatalf("rollback without .prev must fail closed, got code=%d diag=%q", code, diag)
	}

	// Local rollback with .prev restores exact bytes with zero network access.
	_ = os.WriteFile(bin+".prev", []byte("v1.0.0-prev"), 0o755)
	if code, out, diag := captureRun(t, "update", "--rollback", "--target-bin", bin, "--json"); code != 0 {
		t.Fatalf("local rollback failed: code=%d out=%q diag=%q", code, out, diag)
	}
	got, _ := os.ReadFile(bin)
	if string(got) != "v1.0.0-prev" {
		t.Fatalf("expected restored v1.0.0-prev bytes, got %q", got)
	}
}

func TestUpdateF5V2ManifestEndToEndAndAntiDowngradeCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script dummy binary uses POSIX sh")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)

	fakeBin := []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'tongtou 1.1.0'; exit 0; fi\nexit 0\n")
	sum := sha256.Sum256(fakeBin)
	goodSHA := hex.EncodeToString(sum[:])

	var mux http.ServeMux
	meshHandlerTransport(t, &mux)
	const baseURL = "http://127.0.0.1:0"

	now := time.Now().UTC()
	m := seal.UpdateManifestV2{
		SchemaVer:    seal.UpdateManifestSchemaV2,
		Version:      "1.1.0",
		MonotonicSeq: 10,
		IssuedAt:     now.Add(-time.Minute).Format(time.RFC3339),
		ExpiresAt:    now.Add(24 * time.Hour).Format(time.RFC3339),
		KeyID:        "rel-2026",
		Artifacts: []seal.UpdateArtifact{
			{
				Platform: runtime.GOOS, Arch: runtime.GOARCH, Filename: "tongtou-bin",
				PackageType: "cli", URL: baseURL + "/bin", SizeBytes: int64(len(fakeBin)), SHA256: goodSHA,
			},
		},
	}
	if err := seal.SignUpdateManifestV2(&m, "rel-2026", priv); err != nil {
		t.Fatal(err)
	}

	mux.HandleFunc("/v2.json", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("/bin", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(fakeBin)
	})

	dir := t.TempDir()
	targetBin := filepath.Join(dir, "tongtou")
	hwFile := filepath.Join(dir, "update-hw.json")
	_ = os.WriteFile(targetBin, []byte("#!/bin/sh\necho 'tongtou 1.0.0'\n"), 0o755)

	// 1. Upgrade succeeds, verifies --version == 1.1.0, saves .prev, and advances hwFile to seq=10.
	code, out, diag := captureRun(t, "update",
		"--manifest-url", baseURL+"/v2.json", "--pubkey-hex", pubHex, "--key-id", "rel-2026",
		"--hw-file", hwFile, "--target-bin", targetBin, "--json")
	if code != 0 || !strings.Contains(out, `"monotonic_seq":10`) {
		t.Fatalf("v2 CLI upgrade failed: code=%d out=%q diag=%q", code, out, diag)
	}
	// 2. Replaying same seq=10 manifest MUST be blocked by persisted high-water mark (T-UPD-02)!
	code, _, diag = captureRun(t, "update",
		"--manifest-url", baseURL+"/v2.json", "--pubkey-hex", pubHex, "--key-id", "rel-2026",
		"--hw-file", hwFile, "--target-bin", targetBin)
	if code == 0 || !strings.Contains(diag, "ERR_UPDATE_DOWNGRADE") {
		t.Fatalf("T-UPD-02 CLI replay must be rejected, got code=%d diag=%q", code, diag)
	}
}
