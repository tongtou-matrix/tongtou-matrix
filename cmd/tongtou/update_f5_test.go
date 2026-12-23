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

func sha256HexBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestUpdateF5EG13aDisabledModeConflictingFlagsAndPinnedRollback(t *testing.T) {
	origPub, origKeyID, origRoot := ReleasePublicKeyHex, ReleaseKeyID, ReleaseRootPublicKeyHex
	ReleasePublicKeyHex, ReleaseKeyID, ReleaseRootPublicKeyHex = "", "", ""
	t.Cleanup(func() {
		ReleasePublicKeyHex, ReleaseKeyID, ReleaseRootPublicKeyHex = origPub, origKeyID, origRoot
	})

	// EG-13a: without pinned key_id + pubkey + root pubkey, update fails closed before network!
	code, out, diag := captureRun(t, "update", "--check", "--json")
	if code == 0 || !strings.Contains(diag, "ERR_UPDATE_DISABLED_EG13A") {
		t.Fatalf("expected ERR_UPDATE_DISABLED_EG13A, got code=%d out=%q diag=%q", code, out, diag)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil || payload["update_enabled"] != false || payload["evidence_gap"] != "EG-13a" {
		t.Fatalf("unexpected EG-13a JSON payload: %q err=%v", out, err)
	}

	// B1/F5-03: supplying --pubkey-hex alone WITHOUT --key-id or --root-pubkey-hex MUST fail closed (EG-13a)!
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if code, _, diag := captureRun(t, "update", "--check", "--pubkey-hex", hex.EncodeToString(pub)); code == 0 || !strings.Contains(diag, "ERR_UPDATE_DISABLED_EG13A") {
		t.Fatalf("missing --key-id/--root-pubkey-hex must fail closed EG-13a, got code=%d diag=%q", code, diag)
	}

	// F5-06: conflicting --check + --rollback MUST fail closed without writing disk!
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "tongtou")
	_ = os.WriteFile(bin, []byte("v1.1.0"), 0o755)
	if code, _, diag := captureRun(t, "update", "--check", "--rollback", "--target-bin", bin); code == 0 || !strings.Contains(diag, "ERR_UPDATE_CONFLICTING_FLAGS") {
		t.Fatalf("conflicting flags must fail closed, got code=%d diag=%q", code, diag)
	}

	// Local rollback without .prev.sha256 sidecar MUST fail closed!
	_ = os.WriteFile(bin+".prev", []byte("v1.0.0-prev"), 0o755)
	if code, _, diag := captureRun(t, "update", "--rollback", "--target-bin", bin); code == 0 || !strings.Contains(diag, "ERR_UPDATE_ROLLBACK_UNAVAILABLE") {
		t.Fatalf("unpinned .prev without .sha256 must fail closed, got code=%d diag=%q", code, diag)
	}

	// Local rollback with valid pinned .prev.sha256 restores exact bytes with zero network access!
	_ = os.WriteFile(bin+".prev.sha256", []byte(sha256HexBytes([]byte("v1.0.0-prev"))+"\n"), 0o600)
	if code, out, diag := captureRun(t, "update", "--rollback", "--target-bin", bin, "--json"); code != 0 {
		t.Fatalf("pinned local rollback failed: code=%d out=%q diag=%q", code, out, diag)
	}
	got, _ := os.ReadFile(bin)
	if string(got) != "v1.0.0-prev" {
		t.Fatalf("expected restored v1.0.0-prev bytes, got %q", got)
	}
}

func TestUpdateF5R2DefaultHWLegacyRejectRevocationPersistRotationAndDebChannel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script dummy binary uses POSIX sh")
	}
	rootPub, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
	curPub, curPriv, _ := ed25519.GenerateKey(rand.Reader)
	nextPub, nextPriv, _ := ed25519.GenerateKey(rand.Reader)
	rootHex := hex.EncodeToString(rootPub)
	curHex := hex.EncodeToString(curPub)
	nextHex := hex.EncodeToString(nextPub)

	fakeBin := []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'tongtou 1.1.0'; exit 0; fi\nexit 0\n")
	goodSHA := sha256HexBytes(fakeBin)

	var activeBody []byte
	var mux http.ServeMux
	meshHandlerTransport(t, &mux)
	const baseURL = "http://127.0.0.1:0"
	mux.HandleFunc("/m.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(activeBody) })
	mux.HandleFunc("/bin", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(fakeBin) })

	now := time.Now().UTC()
	cliArt := seal.UpdateArtifact{
		Platform: runtime.GOOS, Arch: runtime.GOARCH, Filename: "tongtou-bin",
		PackageType: "cli", URL: baseURL + "/bin", SizeBytes: int64(len(fakeBin)), SHA256: goodSHA,
	}
	debArt := seal.UpdateArtifact{
		Platform: runtime.GOOS, Arch: runtime.GOARCH, Filename: "tongtou-matrix_1.1.0.deb",
		PackageType: "deb", URL: baseURL + "/bin", SizeBytes: int64(len(fakeBin)), SHA256: goodSHA,
	}

	dir := t.TempDir()
	targetBin := filepath.Join(dir, "tongtou")
	_ = os.WriteFile(targetBin, []byte("#!/bin/sh\necho 'tongtou 1.0.0'\n"), 0o755)
	baseArgs := []string{
		"update", "--manifest-url", baseURL + "/m.json",
		"--key-id", "rel-2026", "--pubkey-hex", curHex,
		"--root-key-id", "root-1", "--root-pubkey-hex", rootHex,
		"--target-bin", targetBin,
	}

	// B3/F5-02: legacy tongtou-release-v1 manifest MUST be rejected!
	activeBody = []byte(`{"schema":"tongtou-release-v1","version":"1.1.0","artifacts":{}}`)
	if code, _, diag := captureRun(t, baseArgs...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_SCHEMA") {
		t.Fatalf("legacy v1 manifest must be rejected, got code=%d diag=%q", code, diag)
	}

	// B2/F5-01 & F5-07: WITHOUT --hw-file, [deb, cli] ordering on CLI channel still installs cli & persists default HW!
	m10 := seal.UpdateManifestV2{
		SchemaVer: seal.UpdateManifestSchemaV2, Version: "1.1.0", MonotonicSeq: 10,
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
		KeyID: "rel-2026", Artifacts: []seal.UpdateArtifact{debArt, cliArt},
	}
	_ = seal.SignUpdateManifestV2(&m10, "rel-2026", curPriv)
	activeBody, _ = json.Marshal(m10)
	if code, out, diag := captureRun(t, append(append([]string(nil), baseArgs...), "--json")...); code != 0 || !strings.Contains(out, `"monotonic_seq":10`) {
		t.Fatalf("default HW CLI upgrade failed: code=%d out=%q diag=%q", code, out, diag)
	}
	// Replaying seq=10 WITHOUT --hw-file MUST fail with ERR_UPDATE_DOWNGRADE!
	if code, _, diag := captureRun(t, baseArgs...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_DOWNGRADE") {
		t.Fatalf("default HW replay must fail ERR_UPDATE_DOWNGRADE, got code=%d diag=%q", code, diag)
	}

	// F5-07: deb install channel with [cli, deb] ordering MUST report deb_system_managed and NOT install!
	m11 := m10
	m11.MonotonicSeq = 11
	m11.Signatures = nil
	m11.Artifacts = []seal.UpdateArtifact{cliArt, debArt}
	_ = seal.SignUpdateManifestV2(&m11, "rel-2026", curPriv)
	activeBody, _ = json.Marshal(m11)
	if code, out, diag := captureRun(t, append(append([]string(nil), baseArgs...), "--install-channel", "deb", "--json")...); code != 0 || !strings.Contains(out, `"deb_system_managed":true`) {
		t.Fatalf("deb channel must exit self-install regardless of artifact order, got code=%d out=%q diag=%q", code, out, diag)
	}

	// F5-05: CLI transition window rejects single-sig and accepts current+next dual-sig!
	transArgs := append(append([]string(nil), baseArgs...), "--next-key-id", "rel-2027", "--next-pubkey-hex", nextHex, "--transition-window", "--check")
	if code, _, diag := captureRun(t, transArgs...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_KEY_REJECTED") {
		t.Fatalf("CLI transition window must reject single-sig, got code=%d diag=%q", code, diag)
	}
	_ = seal.SignUpdateManifestV2(&m11, "rel-2027", nextPriv)
	activeBody, _ = json.Marshal(m11)
	if code, _, diag := captureRun(t, transArgs...); code != 0 {
		t.Fatalf("CLI transition window dual-sig must pass, got code=%d diag=%q", code, diag)
	}

	// F5-04: Cross-invocation revocation persistence!
	// Call 1 carries root-signed revocation of rel-2026 -> fails AND persists revocation into default HW!
	mRev := seal.UpdateManifestV2{
		SchemaVer: seal.UpdateManifestSchemaV2, Version: "1.1.0", MonotonicSeq: 12,
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
		KeyID: "rel-2026", Artifacts: []seal.UpdateArtifact{cliArt},
	}
	rev := seal.UpdateRevocation{RevokedKeyIDs: []string{"rel-2026"}, RevocationSeq: 1}
	_ = seal.SignUpdateRevocation(&rev, rootPriv)
	mRev.Revocation = &rev
	_ = seal.SignUpdateManifestV2(&mRev, "rel-2026", curPriv)
	activeBody, _ = json.Marshal(mRev)
	if code, _, diag := captureRun(t, append(append([]string(nil), baseArgs...), "--check")...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_KEY_REJECTED") {
		t.Fatalf("revoked key manifest must fail, got code=%d diag=%q", code, diag)
	}
	// Call 2 sends a manifest WITHOUT revocation table signed by rel-2026 -> STILL rejected via persisted revocation!
	mNoRev := seal.UpdateManifestV2{
		SchemaVer: seal.UpdateManifestSchemaV2, Version: "1.1.0", MonotonicSeq: 13,
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
		KeyID: "rel-2026", Artifacts: []seal.UpdateArtifact{cliArt},
	}
	_ = seal.SignUpdateManifestV2(&mNoRev, "rel-2026", curPriv)
	activeBody, _ = json.Marshal(mNoRev)
	if code, _, diag := captureRun(t, append(append([]string(nil), baseArgs...), "--check")...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_KEY_REJECTED") {
		t.Fatalf("F5-04 failed: persisted revocation must survive across invocations, got code=%d diag=%q", code, diag)
	}
}
