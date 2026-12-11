package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// captureRun exercises the same router and exit contract used by main.
func captureRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	code := run(args)
	outW.Close()
	errW.Close()
	var out, diag strings.Builder
	buf := make([]byte, 4096)
	for {
		n, e := outR.Read(buf)
		out.Write(buf[:n])
		if e != nil {
			break
		}
	}
	for {
		n, e := errR.Read(buf)
		diag.Write(buf[:n])
		if e != nil {
			break
		}
	}
	outR.Close()
	errR.Close()
	return code, out.String(), diag.String()
}

func TestCLIExitContract(t *testing.T) {
	if code, out, _ := captureRun(t, "--help"); code != 0 || !strings.Contains(out, "not a verification pass") {
		t.Fatalf("help: %d %q", code, out)
	}
	if code, out, _ := captureRun(t, "--version"); code != 0 || !strings.Contains(out, "tongtou ") {
		t.Fatalf("version: %d %q", code, out)
	}
	if code, _, diag := captureRun(t); code != 1 || !strings.Contains(diag, "missing command") {
		t.Fatalf("empty: %d %q", code, diag)
	}
	if code, _, _ := captureRun(t, "redact"); code != 1 {
		t.Fatalf("redact without input: %d", code)
	}
	if code, _, _ := captureRun(t, "verify"); code != 1 {
		t.Fatalf("verify without dir: %d", code)
	}
	if code, _, _ := captureRun(t, "verify", "--dir", "relative"); code != 1 {
		t.Fatalf("relative verify dir: %d", code)
	}
}

func TestDemoFourChecks(t *testing.T) {
	if code, out, diag := captureRun(t, "demo"); code != 0 || !strings.Contains(out, "REJECT") || !strings.Contains(out, "PASS") {
		t.Fatalf("demo: %d %q %q", code, out, diag)
	}
	code, out, diag := captureRun(t, "demo", "--json")
	if code != 0 {
		t.Fatalf("demo JSON: %d %q", code, diag)
	}
	var result demoOutput
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Checks) != 4 || result.Checks[0].Result != "PASS" || result.Checks[1].Result != "PASS" || result.Checks[2].Result != "REJECT" || result.Checks[3].Result != "PASS" {
		t.Fatalf("checks: %+v", result.Checks)
	}
	if !strings.Contains(result.Boundary, "does not grant external human approval") {
		t.Fatal("missing boundary")
	}
}

func TestVerifySignedAndTamperedPack(t *testing.T) {
	root, err := os.MkdirTemp("", "tongtou-cli-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	pack, restore, err := makeDemoPack(root)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	anchor, sha := filepath.Join(root, "anchor.json"), ""
	raw, err := os.ReadFile(anchor)
	if err != nil {
		t.Fatal(err)
	}
	sha = digestHex(raw)
	if code, out, diag := captureRun(t, "verify", "--dir", pack, "--anchor", anchor, "--anchor-sha256", sha, "--json"); code != 0 || !strings.Contains(out, `"status":"PASS"`) {
		t.Fatalf("valid: %d %q %q", code, out, diag)
	}
	manifest := filepath.Join(pack, "manifest.json")
	raw, err = os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)/2] ^= 1
	if err := os.WriteFile(manifest, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := captureRun(t, "verify", "--dir", pack, "--anchor", anchor, "--anchor-sha256", sha, "--json"); code != 1 || !strings.Contains(out, `"status":"REJECT"`) {
		t.Fatalf("tamper: %d %q", code, out)
	}
}

func TestRedactStdinAndReadOnlySeats(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old; r.Close() }()
	_, _ = w.WriteString("sk-demo-SYNTHETIC123456789 /Users/example/private.txt")
	w.Close()
	if code, out, diag := captureRun(t, "redact", "--stdin"); code != 0 || !strings.Contains(out, "[REDACTED]") || !strings.Contains(out, "[PATH]") {
		t.Fatalf("redact: %d %q %q", code, out, diag)
	}
	code, out, diag := captureRun(t, "seats", "--json")
	if code != 0 {
		t.Fatalf("seats: %d %q", code, diag)
	}
	if !json.Valid([]byte(out)) || !strings.Contains(out, `"auth_status":"unverified"`) {
		t.Fatalf("seats status: %q", out)
	}
}

func TestVersionCandidateRejectsWritablePath(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "executed")
	candidate := filepath.Join(dir, "claude")
	if err := os.WriteFile(candidate, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if got := candidateVersion(candidate); got != "unverified" {
		t.Fatalf("unsafe candidate: %q", got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("candidate executed: %v", err)
	}
}
