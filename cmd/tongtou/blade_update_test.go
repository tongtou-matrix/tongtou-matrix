package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestBladeDryRunRoutingAndSeparation(t *testing.T) {
	if code, out, _ := captureRun(t, "help", "blade"); code != 0 || !strings.Contains(out, "--via agy|claude") || strings.Contains(out, "--via auto") || strings.Contains(out, "[--via") {
		t.Fatalf("help blade failed: %d %q", code, out)
	}
	if code, out, _ := captureRun(t, "--help"); code != 0 || !strings.Contains(out, "--via agy|claude") || strings.Contains(out, "--via auto") || strings.Contains(out, "[--via") {
		t.Fatalf("top help failed: %d %q", code, out)
	}
	// Default audit mode -> Sonnet 5.5 medium
	code, out, diag := captureRun(t, "blade", "--via", "agy", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("blade dry-run failed: %d %q %q", code, out, diag)
	}
	var pAudit bladePlan
	if err := json.Unmarshal([]byte(out), &pAudit); err != nil {
		t.Fatal(err)
	}
	if pAudit.Mode != "audit" || pAudit.Effort != "medium" || !strings.Contains(pAudit.Model, "sonnet") {
		t.Fatalf("unexpected default audit blade plan: %+v", pAudit)
	}

	// Plan mode -> Opus 5.5 medium
	code, out, _ = captureRun(t, "blade", "--mode", "plan", "--via", "agy", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("blade plan dry-run failed: %d", code)
	}
	var pPlan bladePlan
	_ = json.Unmarshal([]byte(out), &pPlan)
	if pPlan.Channel != "agy_builtin_claude" || pPlan.Model != "claude-opus-5-5" || pPlan.Effort != "medium" {
		t.Fatalf("expected agy_builtin_claude opus medium, got %+v", pPlan)
	}

	// Standalone Claude Code channel strictly distinct from AGY built-in Claude
	code, out, _ = captureRun(t, "blade", "--via", "claude", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("blade claude dry-run failed: %d", code)
	}
	var pClaude bladePlan
	_ = json.Unmarshal([]byte(out), &pClaude)
	if pClaude.Channel != "standalone_claude_cli" || pClaude.ViaCLI != "claude" {
		t.Fatalf("expected standalone_claude_cli, got %+v", pClaude)
	}
}

func TestUpdateEd25519VerifyTamperBlockAndAtomicSwap(t *testing.T) {
	// Model an older installed release independently of the build version.
	originalVersion := Version
	Version = "0.6.6"
	t.Cleanup(func() { Version = originalVersion })
	if runtime.GOOS == "windows" {
		t.Skip("shell script dummy binary uses POSIX sh")
	}
	if compareSemVer3("0.6.10", "0.6.7") <= 0 || compareSemVer3("0.7.0", "0.6.99") <= 0 {
		t.Fatal("compareSemVer3 ordering failed")
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)
	rootPubHex := hex.EncodeToString(rootPub)

	fakeNewBin := []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'tongtou 0.7.1'; exit 0; fi\nexit 0\n")
	sum := sha256.Sum256(fakeNewBin)
	goodSHA := hex.EncodeToString(sum[:])

	var servePayload []byte
	var activeManifest seal.UpdateManifestV2
	var mux http.ServeMux
	meshHandlerTransport(t, &mux)
	const baseURL = "http://127.0.0.1:0"

	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(activeManifest)
	})
	mux.HandleFunc("/bin", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(servePayload)
	})

	now := time.Now().UTC()
	baseManifest := seal.UpdateManifestV2{
		SchemaVer: seal.UpdateManifestSchemaV2, Version: "0.7.1", MonotonicSeq: 2,
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
		KeyID: "rel-v2",
		Artifacts: []seal.UpdateArtifact{
			{
				Platform: runtime.GOOS, Arch: runtime.GOARCH, Filename: "tongtou",
				PackageType: "cli", URL: baseURL + "/bin", CNURL: baseURL + "/bin",
				SHA256: goodSHA, SizeBytes: int64(len(fakeNewBin)),
			},
		},
	}
	if err := seal.SignUpdateManifestV2(&baseManifest, "rel-v2", priv); err != nil {
		t.Fatal(err)
	}

	tmpDir := t.TempDir()
	targetBin := filepath.Join(tmpDir, "tongtou")
	origBytes := []byte("#!/bin/sh\necho 'tongtou 0.6.6'\n")
	if err := os.WriteFile(targetBin, origBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	origKeyID, origPub, origRootID, origRootPub := ReleaseKeyID, ReleasePublicKeyHex, ReleaseRootKeyID, ReleaseRootPublicKeyHex
	ReleaseKeyID, ReleasePublicKeyHex = "rel-v2", pubHex
	ReleaseRootKeyID, ReleaseRootPublicKeyHex = "root-1", rootPubHex
	t.Cleanup(func() {
		ReleaseKeyID, ReleasePublicKeyHex = origKeyID, origPub
		ReleaseRootKeyID, ReleaseRootPublicKeyHex = origRootID, origRootPub
	})

	commonFlags := []string{
		"update", "--manifest-url", baseURL + "/manifest.json",
		"--target-bin", targetBin,
	}

	// 1. Tampered manifest version (1 byte altered after Ed25519 signing) MUST be blocked!
	tamperedM := baseManifest
	tamperedM.Version = "0.7.9"
	activeManifest = tamperedM
	servePayload = fakeNewBin
	code, _, diag := captureRun(t, commonFlags...)
	if code == 0 || !strings.Contains(diag, "ERR_UPDATE_KEY_REJECTED") {
		t.Fatalf("expected Ed25519 tamper rejection, got code=%d diag=%q", code, diag)
	}

	// 2. Valid Ed25519 manifest, but mirror binary payload tampered by 1 byte MUST be blocked!
	activeManifest = baseManifest
	corruptBin := append([]byte(nil), fakeNewBin...)
	corruptBin[len(corruptBin)-2] = 'X'
	servePayload = corruptBin
	code, _, diag = captureRun(t, commonFlags...)
	if code == 0 || !strings.Contains(diag, "ERR_UPDATE_SHA256_MISMATCH") {
		t.Fatalf("expected SHA-256 tamper rejection, got code=%d diag=%q", code, diag)
	}
	stillOrig, _ := os.ReadFile(targetBin)
	if string(stillOrig) != string(origBytes) {
		t.Fatal("target binary must remain 100% untouched on failed verification")
	}

	// 3. Valid Ed25519 signature + valid SHA-256 + --version smoke check -> atomic upgrade PASS!
	servePayload = fakeNewBin
	code, out, diag := captureRun(t, append(append([]string(nil), commonFlags...), "--json")...)
	if code != 0 || !strings.Contains(out, `"installed_version":"0.7.1"`) {
		t.Fatalf("expected clean verified upgrade, got code=%d out=%q diag=%q", code, out, diag)
	}
	upgraded, _ := os.ReadFile(targetBin)
	if string(upgraded) != string(fakeNewBin) {
		t.Fatal("target binary was not atomically replaced with verified 0.7.1 payload")
	}
}

func TestPerWindowIndependentWorkspaceIsolation(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	_ = os.WriteFile(filepath.Join(dirA, "a_only.go"), []byte("package a\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dirB, "b_only.go"), []byte("package b\n"), 0o600)

	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), dirA, false)
	if err != nil {
		t.Fatal(err)
	}
	h := app.handler()

	// Window 2 binds dirB with tab_only=true -> must NOT overwrite Window 1's dirA!
	postReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/workspace",
		strings.NewReader(`{"path":`+mustJSONString(dirB)+`,"tab_only":true}`))
	signTestRequest(app, postReq)
	postReq.Header.Set("Content-Type", "application/json")
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != 200 || !strings.Contains(postRec.Body.String(), filepath.Base(dirB)) {
		t.Fatalf("tab_only bind failed: %d %s", postRec.Code, postRec.Body.String())
	}

	// Window 1 default / scoped workspace & files must still be dirA (a_only.go), while Window 2 sees b_only.go!
	checkFiles := func(wt string) string {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/workspace/files?worktree="+wt, nil)
		signTestRequest(app, req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	if outA := checkFiles(dirA); !strings.Contains(outA, "a_only.go") || strings.Contains(outA, "b_only.go") {
		t.Fatalf("Window 1 workspace leaked Window 2 files: %s", outA)
	}
	if outB := checkFiles(dirB); !strings.Contains(outB, "b_only.go") || strings.Contains(outB, "a_only.go") {
		t.Fatalf("Window 2 workspace leaked Window 1 files: %s", outB)
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
