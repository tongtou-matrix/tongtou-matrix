package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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
	if code != 0 || !strings.Contains(out, `"status":"VERIFIED"`) || !strings.Contains(out, `"signature_valid":true`) ||
		!strings.Contains(out, `"request_match":"matched"`) || !strings.Contains(out, `"verdict":"PASS"`) {
		t.Fatalf("verify (inline pubkey) failed: code=%d out=%q diag=%q", code, out, diag)
	}
	code, out, diag = captureRun(t, "bundle", "verify", "--report", reportPath, "--sig", sigPath, "--pubkey", pubPath, "--request", outPath)
	if code != 0 || !strings.HasPrefix(out, "VERIFIED: signature_valid=true request_match=matched verdict=PASS ") {
		t.Fatalf("verify (file pubkey) failed: code=%d out=%q diag=%q", code, out, diag)
	}

	// 3. 1-byte tamper on report must fail with exit code 1 + REJECT.
	tampered := bytes.Clone(reportBytes)
	tampered[bytes.Index(tampered, []byte("PASS"))] = 'F'
	tamperedPath := filepath.Join(dir, "report_tampered.json")
	if err := os.WriteFile(tamperedPath, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	requireBundleRejection(t, "--report", tamperedPath, "--sig", sigPath, "--pubkey", pubHex, "--request", outPath)

	// 4. Request digest mismatch must fail with exit code 1 + REJECT.
	otherOut := filepath.Join(dir, "other-request.json")
	otherIn := filepath.Join(dir, "other.txt")
	if err := os.WriteFile(otherIn, []byte("Unrelated audit prompt."), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, diag := captureRun(t, "bundle", "export", "--in", otherIn, "--out", otherOut); code != 0 {
		t.Fatalf("other export failed: %d %q", code, diag)
	}
	requireBundleRejection(t, "--report", reportPath, "--sig", sigPath, "--pubkey", pubHex, "--request", otherOut)
}

func requireBundleRejection(t *testing.T, flags ...string) {
	t.Helper()
	args := append([]string{"bundle", "verify"}, flags...)
	code, out, diag := captureRun(t, append(args, "--json")...)
	var got map[string]any
	if code != 1 || json.Unmarshal([]byte(out), &got) != nil || got["status"] != "REJECT" ||
		got["signature_valid"] != false || got["request_match"] != nil || got["verdict"] != nil {
		t.Fatalf("expected verification rejection: code=%d out=%q diag=%q", code, out, diag)
	}
	code, out, _ = captureRun(t, args...)
	if code != 1 || !strings.HasPrefix(out, "REJECT: ") || strings.Contains(out, "skipped") {
		t.Fatalf("expected text rejection: code=%d out=%q", code, out)
	}
}

// Sign the original bytes directly so invalid metadata reaches the CLI verifier.
func signedBundleFlags(t *testing.T, report string) []string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	reportPath, sigPath := filepath.Join(dir, "report.json"), filepath.Join(dir, "report.sig")
	if err := os.WriteFile(reportPath, []byte(report), 0600); err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, []byte(evidence.OfflineReportDomain+report))
	if err := os.WriteFile(sigPath, []byte(hex.EncodeToString(sig)), 0600); err != nil {
		t.Fatal(err)
	}
	return []string{"--report", reportPath, "--sig", sigPath, "--pubkey", hex.EncodeToString(pub)}
}

func TestBundleCLIVerifiedReject(t *testing.T) {
	wire, request, err := evidence.ExportOfflineRequest([]byte("Check this change."), "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(path, wire, 0600); err != nil {
		t.Fatal(err)
	}
	report := `{"schema":"tongtou.offline_report.v1","verdict":"REJECT","attribution":"Reviewer","request_sha256":"` +
		request.PayloadSHA256 + `"}`
	hash := sha256.Sum256([]byte(report))
	digest := hex.EncodeToString(hash[:])
	flags := signedBundleFlags(t, report)
	for _, match := range []string{"matched", "skipped"} {
		t.Run(match, func(t *testing.T) {
			args := append([]string{"bundle", "verify"}, flags...)
			if match == "matched" {
				args = append(args, "--request", path)
			}
			code, out, diag := captureRun(t, args...)
			want := "VERIFIED: signature_valid=true request_match=" + match + " verdict=REJECT report_sha256_16=" +
				digest[:16] + " request_sha256=" + request.PayloadSHA256 + "\n"
			if code != 0 || out != want || diag != "" {
				t.Fatalf("text result: code=%d out=%q diag=%q", code, out, diag)
			}
			code, out, diag = captureRun(t, append(args, "--json")...)
			var got map[string]any
			if code != 0 || diag != "" || json.Unmarshal([]byte(out), &got) != nil ||
				got["status"] != "VERIFIED" || got["signature_valid"] != true || got["request_match"] != match ||
				got["verdict"] != "REJECT" || got["schema"] != evidence.OfflineReportSchema ||
				got["report_sha256"] != digest || got["report_sha256_16"] != digest[:16] ||
				got["request_sha256"] != request.PayloadSHA256 || got["attribution"] != "Reviewer" ||
				strings.Contains(out, `"status":"PASS"`) || strings.Contains(out, "PASS:") {
				t.Fatalf("JSON result: code=%d out=%q diag=%q", code, out, diag)
			}
		})
	}
}

func TestBundleCLIRequestPresence(t *testing.T) {
	flags := signedBundleFlags(t, `{"schema":"tongtou.offline_report.v1","verdict":"ACCEPT"}`)
	args := append([]string{"bundle", "verify"}, flags...)
	code, out, _ := captureRun(t, args...)
	if code != 0 || !strings.Contains(out, "request_match=skipped") || !strings.HasSuffix(out, "request_sha256=-\n") {
		t.Fatalf("omitted request: code=%d out=%q", code, out)
	}
	requireBundleRejection(t, append(flags, "--request=")...)
	for _, raw := range []string{"", " \t\n", "{", strings.Repeat("x", evidence.MaxOfflineReportBytes+1)} {
		path := filepath.Join(t.TempDir(), "request.json")
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		requireBundleRejection(t, append(flags, "--request", path)...)
	}
}

func TestBundleCLIInvalidSignedMetadata(t *testing.T) {
	const prefix = `{"schema":"tongtou.offline_report.v1","verdict":`
	for name, report := range map[string]string{
		"unknown schema":    `{"schema":"tongtou.offline_report.v2","verdict":"ACCEPT"}`,
		"empty schema":      `{"schema":"","verdict":"ACCEPT"}`,
		"unknown verdict":   prefix + `"APPROVED"}`,
		"empty verdict":     prefix + `""}`,
		"duplicate verdict": prefix + `"PASS","verdict":"REJECT"}`,
		"short digest":      prefix + `"ACCEPT","request_sha256":"ab"}`,
		"uppercase digest":  prefix + `"ACCEPT","request_sha256":"` + strings.Repeat("A", 64) + `"}`,
		"nonhex digest":     prefix + `"ACCEPT","request_sha256":"` + strings.Repeat("z", 64) + `"}`,
	} {
		t.Run(name, func(t *testing.T) { requireBundleRejection(t, signedBundleFlags(t, report)...) })
	}
}

func TestBundleCLIStdinRejectionsAndHelp(t *testing.T) {
	if code, out, _ := captureRun(t, "help", "bundle"); code != 0 || !strings.Contains(out, "tongtou bundle") {
		t.Fatalf("help bundle failed: %d %q", code, out)
	}
	if code, out, _ := captureRun(t, "bundle", "export", "--help"); code != 0 || !strings.Contains(out, "bundle export") {
		t.Fatalf("bundle export --help failed: %d %q", code, out)
	}
	if code, out, _ := captureRun(t, "bundle", "verify", "--help"); code != 0 || !strings.Contains(out, "bundle verify") ||
		!strings.Contains(out, "Exit 0") || !strings.Contains(out, "REJECT") || !strings.Contains(out, "Exit 1") {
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
