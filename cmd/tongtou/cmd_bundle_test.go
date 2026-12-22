package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
)

func TestBundleCLIRoundtripAndTamper(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "prompt.txt")
	outPath := filepath.Join(dir, "request-bundle.json")

	rawInput := "Check token sk-demo-SYNTHETIC123456789 in /Users/example/src/main.go"
	if err := os.WriteFile(inPath, []byte(rawInput), 0600); err != nil {
		t.Fatal(err)
	}

	// 1. Export via CLI.
	code, out, diag := captureRun(t, "bundle", "export", "--in", inPath, "--out", outPath, "--title", "Roundtrip Audit", "--json")
	if code != 0 {
		t.Fatalf("bundle export failed: code=%d out=%q diag=%q", code, out, diag)
	}
	var exportResp struct {
		Status           string `json:"status"`
		Schema           string `json:"schema"`
		DataClass        string `json:"data_class"`
		PayloadSHA256    string `json:"payload_sha256"`
		PayloadSHA256_16 string `json:"payload_sha256_16"`
		Redacted         bool   `json:"redacted"`
	}
	if err := json.Unmarshal([]byte(out), &exportResp); err != nil {
		t.Fatalf("parse export JSON: %v (%q)", err, out)
	}
	if exportResp.Status != "OK" || exportResp.Schema != evidence.OfflineRequestSchema || exportResp.DataClass != "P0" || !exportResp.Redacted {
		t.Fatalf("unexpected export response: %+v", exportResp)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(outPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("expected 0600 mode on exported bundle, got %04o", info.Mode().Perm())
		}
	}
	bundleWire, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bundleWire), "sk-demo-SYNTHETIC123456789") || strings.Contains(string(bundleWire), "/Users/example") {
		t.Fatalf("secret leaked in exported bundle file: %s", string(bundleWire))
	}

	// 2. Sign a matching report projection and verify via CLI (inline hex pubkey & file pubkey).
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)
	pubPath := filepath.Join(dir, "report.pub")
	if err := os.WriteFile(pubPath, []byte(pubHex+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	reportBytes, err := json.MarshalIndent(map[string]any{
		"schema":         "tongtou.offline_report.v1",
		"request_sha256": exportResp.PayloadSHA256,
		"verdict":        "PASS",
		"attribution":    "Offline Projection",
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	sigHex, err := evidence.SignOfflineReportProjection(reportBytes, priv)
	if err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(dir, "report.json")
	sigPath := filepath.Join(dir, "report.sig")
	if err := os.WriteFile(reportPath, reportBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigPath, append(sigHex, '\n'), 0600); err != nil {
		t.Fatal(err)
	}

	code, out, diag = captureRun(t, "bundle", "verify", "--report", reportPath, "--sig", sigPath, "--pubkey", pubHex, "--request", outPath, "--json")
	if code != 0 || !strings.Contains(out, `"status":"PASS"`) || !strings.Contains(out, `"valid":true`) {
		t.Fatalf("verify (inline pubkey) failed: code=%d out=%q diag=%q", code, out, diag)
	}
	code, out, diag = captureRun(t, "bundle", "verify", "--report", reportPath, "--sig", sigPath, "--pubkey", pubPath, "--request", outPath)
	if code != 0 || !strings.Contains(out, "PASS:") {
		t.Fatalf("verify (file pubkey) failed: code=%d out=%q diag=%q", code, out, diag)
	}

	// 3. 1-byte tamper on report must fail with exit code 1 + REJECT.
	tampered := bytes.Clone(reportBytes)
	tampered[bytes.Index(tampered, []byte("PASS"))] = 'F'
	tamperedPath := filepath.Join(dir, "report_tampered.json")
	if err := os.WriteFile(tamperedPath, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	code, out, _ = captureRun(t, "bundle", "verify", "--report", tamperedPath, "--sig", sigPath, "--pubkey", pubHex, "--request", outPath, "--json")
	if code != 1 || !strings.Contains(out, `"status":"REJECT"`) {
		t.Fatalf("tampered report should reject: code=%d out=%q", code, out)
	}

	// 4. Request digest mismatch must fail with exit code 1 + REJECT.
	otherOut := filepath.Join(dir, "other-request.json")
	otherIn := filepath.Join(dir, "other.txt")
	if err := os.WriteFile(otherIn, []byte("Unrelated audit prompt."), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, diag := captureRun(t, "bundle", "export", "--in", otherIn, "--out", otherOut); code != 0 {
		t.Fatalf("other export failed: %d %q", code, diag)
	}
	code, out, _ = captureRun(t, "bundle", "verify", "--report", reportPath, "--sig", sigPath, "--pubkey", pubHex, "--request", otherOut, "--json")
	if code != 1 || !strings.Contains(out, `"status":"REJECT"`) {
		t.Fatalf("mismatched request should reject: code=%d out=%q", code, out)
	}
}

func TestBundleCLIStdinRejectionsAndHelp(t *testing.T) {
	if code, out, _ := captureRun(t, "help", "bundle"); code != 0 || !strings.Contains(out, "tongtou bundle") {
		t.Fatalf("help bundle failed: %d %q", code, out)
	}
	if code, out, _ := captureRun(t, "bundle", "export", "--help"); code != 0 || !strings.Contains(out, "bundle export") {
		t.Fatalf("bundle export --help failed: %d %q", code, out)
	}
	if code, out, _ := captureRun(t, "bundle", "verify", "--help"); code != 0 || !strings.Contains(out, "bundle verify") {
		t.Fatalf("bundle verify --help failed: %d %q", code, out)
	}
	if code, _, _ := captureRun(t, "bundle"); code != 1 {
		t.Fatalf("bundle with no subcommand should exit 1: %d", code)
	}

	dir := t.TempDir()

	// Stdin export happy path.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStdin := os.Stdin
	os.Stdin = r
	_, _ = w.WriteString("Stdin prompt without secrets.")
	w.Close()
	stdinOut := filepath.Join(dir, "stdin-bundle.json")
	code, out, diag := captureRun(t, "bundle", "export", "--in", "-", "--out", stdinOut)
	os.Stdin = oldStdin
	r.Close()
	if code != 0 || !strings.Contains(out, "OK:") {
		t.Fatalf("stdin bundle export failed: code=%d out=%q diag=%q", code, out, diag)
	}

	// >8 KiB rejection.
	bigIn := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(bigIn, bytes.Repeat([]byte("a"), evidence.MaxOfflineRequestBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := captureRun(t, "bundle", "export", "--in", bigIn, "--out", filepath.Join(dir, "big-out.json"), "--json"); code != 1 || !strings.Contains(out, `"status":"REJECT"`) {
		t.Fatalf("oversized input should reject: code=%d out=%q", code, out)
	}

	// P3 marker rejection.
	p3In := filepath.Join(dir, "p3.txt")
	if err := os.WriteFile(p3In, []byte("forbidden core_p3 content"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := captureRun(t, "bundle", "export", "--in", p3In, "--out", filepath.Join(dir, "p3-out.json"), "--json"); code != 1 || !strings.Contains(out, `"status":"REJECT"`) {
		t.Fatalf("P3 input should reject: code=%d out=%q", code, out)
	}
}
