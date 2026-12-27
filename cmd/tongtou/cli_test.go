package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

// captureRun exercises the same router and exit contract used by main.
func captureRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	// A full help page can exceed the Windows pipe buffer before run returns.
	dir := t.TempDir()
	capture := func(name string) *os.File {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	read := func(f *os.File) string {
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	os.Stdout, os.Stderr = capture("out"), capture("err")
	code := run(args)
	return code, read(os.Stdout), read(os.Stderr)
}

func TestCLIExitContract(t *testing.T) {
	if code, out, _ := captureRun(t, "--help"); code != 0 || !strings.Contains(out, "not a verification pass") {
		t.Fatalf("help: %d %q", code, out)
	}
	for _, sub := range []string{"web", "demo", "seats", "pack", "verify", "redact", "run", "review", "observe", "transcript", "mcp", "version"} {
		if code, out, _ := captureRun(t, "help", sub); code != 0 || !strings.Contains(out, "tongtou") {
			t.Fatalf("help %s: %d %q", sub, code, out)
		}
	}
	if code, _, _ := captureRun(t, "help", "nonexistent"); code != 1 {
		t.Fatalf("help unknown command should exit 1: %d", code)
	}
	if code, out, _ := captureRun(t, "--version"); code != 0 || out != "tongtou "+brand.DefaultEngineVersion+"\n" {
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

func TestRedactStdin(t *testing.T) {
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
}

func TestSeatsReadOnlyCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	marker := filepath.Join(dir, "executed")
	script := "#!/bin/sh\n: > \"" + marker + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	code, out, _ := captureRun(t, "seats", "--json")
	var report struct {
		Seats []SeatReadiness `json:"seats"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil {
		t.Fatal("invalid seats report")
	}
	want := map[string]string{
		"claude": "anthropic", "codex": "openai", "grok": "xai", "agy": "google", "gemini": "google",
	}
	for _, seat := range report.Seats {
		provider, ok := want[seat.Name]
		if !ok || seat.Provider != provider || seat.Installed != (seat.Name == "claude") {
			t.Fatalf("unexpected CLI discovery for %s", seat.Name)
		}
		if seat.Version != "unverified" || seat.AuthStatus != "unverified" ||
			seat.QuotaStatus != "unverified" || seat.UpstreamStatus != "unverified" {
			t.Fatalf("unexpected verification for %s", seat.Name)
		}
		delete(want, seat.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing CLIs: %v", want)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("default discovery executed candidate: %v", err)
	}
}

func TestSeatsPresetPresenceOnly(t *testing.T) {
	const sentinel = "synthetic-value-never-print"
	for _, p := range adapter.OpenAICompatPresets() {
		if p.APIKeyEnv != "" {
			t.Setenv(p.APIKeyEnv, sentinel)
		}
	}
	t.Setenv("TONGTOU_QWEN_API_KEY", "")
	if err := os.Unsetenv("TONGTOU_KIMI_API_KEY"); err != nil {
		t.Fatal(err)
	}
	code, out, diag := captureRun(t, "seats", "--json")
	if code != 0 || strings.Contains(out+diag, sentinel) {
		t.Fatal("seats JSON failed or exposed an environment value")
	}
	var report struct {
		Presets []map[string]any `json:"presets"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	presets := adapter.OpenAICompatPresets()
	if len(report.Presets) != 10 || len(report.Presets) != len(presets) {
		t.Fatalf("unexpected preset count: %d", len(report.Presets))
	}
	for i, row := range report.Presets {
		p := presets[i]
		set := p.Name != "kimi" && p.Name != "ollama"
		if len(row) != 6 || row["name"] != p.Name || row["provider"] != p.Provider ||
			row["model"] != p.DefaultModel || row["api_key_env"] != p.APIKeyEnv ||
			row["env_set"] != set || row["local_zero_key"] != (p.Name == "ollama") {
			t.Errorf("incorrect preset report for %s", p.Name)
		}
	}
	code, out, diag = captureRun(t, "seats")
	if code != 0 || strings.Contains(out+diag, sentinel) {
		t.Fatal("seats text failed or exposed an environment value")
	}
	for _, fragment := range []string{"Official CLI", "Built-in presets", "no API key required",
		"TONGTOU_QWEN_API_KEY; env_set=true", "TONGTOU_KIMI_API_KEY; env_set=false"} {
		if !strings.Contains(out, fragment) {
			t.Errorf("missing %q", fragment)
		}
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
