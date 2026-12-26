package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestGrokCLIEnvironmentIsolation(t *testing.T) {
	keep := []string{"GROK_HOME", "GROK_CONFIG_DIR", "GROK_XDG_CONFIG_HOME"}
	remove := []string{"GROK_WINDOW_TASK", "GROK_LAYOUT_INNER", "GROK_TRIO_ROLE", "GROK_TMUX_ID", "GROK_PANE_ID", "GROK_SESSION_ID", "TONGTOU_PEER_CAP"}
	keys := []string{"GROK_API_KEY", "XAI_API_KEY", "GROK_ACCESS_TOKEN", "GROK_CLIENT_SECRET"}
	for _, set := range [][]string{keep, remove, keys} {
		for _, k := range set {
			t.Setenv(k, "fixture")
		}
	}
	for _, cli := range []string{"grok", "agy", "claude", "gemini", "kimi", "qwen", "codex"} {
		env := filteredCLIEnv(cli, "TONGTOU_PEER_CAP=explicit", "GROK_WINDOW_TASK=extra", "gRoK_Api_Key=extra", "XAI_API_KEY=extra")
		for _, k := range remove {
			if slices.Contains(env, k+"=fixture") || slices.Contains(env, k+"=extra") {
				t.Fatalf("%s inherited %s", cli, k)
			}
		}
		if !slices.Contains(env, "TONGTOU_PEER_CAP=explicit") {
			t.Fatalf("%s lost its explicit peer bridge", cli)
		}
		if cli == "grok" {
			for _, k := range append(keep, keys...) {
				if !slices.Contains(env, k+"=fixture") {
					t.Fatalf("grok lost %s", k)
				}
			}
			if !slices.Contains(env, "GROK_LAYOUT_INNER=1") {
				t.Fatal("missing controlled inner layout")
			}
			continue
		}
		for _, kv := range env {
			key, _, _ := strings.Cut(kv, "=")
			if slices.Contains(keys, strings.ToUpper(key)) {
				t.Fatalf("%s inherited %s", cli, key)
			}
		}
	}
}

func fixtureOAuthURL() string {
	return "https://accounts.google.com/o/oauth2/v2/auth?client_id=fixture&scope=" +
		strings.Repeat("example%20", 95) + "&redirect_uri=http%3A%2F%2F127.0.0.1%3A8765%2Fcallback"
}

func TestCLIDiagnosticBounds(t *testing.T) {
	link := fixtureOAuthURL()
	var d cliDiagnostics
	d.notePlain(strings.Repeat("界", 4096))
	if len(d.plain) > maxCLIPlain || !utf8.ValidString(d.plain) {
		t.Fatal("stdout diagnostic is unbounded or invalid UTF-8")
	}
	if got := d.detail(""); len(got) > maxCLIDetail || !utf8.ValidString(got) {
		t.Fatal("invalid error detail")
	}
	d.notePlain("Open " + link)
	if got := d.detail(""); !strings.Contains(got, link) {
		t.Fatal("a long preamble truncated the login link")
	}
	if got := d.detail(link + strings.Repeat("x", maxCLIDetail)); strings.Contains(got, "https://") || !strings.Contains(got, "too long") {
		t.Fatal("oversized URL must not be displayed as a partial link")
	}
	cut := (strings.Repeat("x", 7900) + " " + link)[:8192]
	if got := d.detail(cut); strings.Contains(got, "https://") || !strings.Contains(got, "Incomplete URL") {
		t.Fatal("displayed partial URL at the stderr capture boundary")
	}
}

// A copy of this test executable stands in for each CLI. Use real process
// pipes on Windows too, without a shell, a browser or any provider login.
func init() {
	if len(os.Args) < 2 || (os.Args[1] != "--input-format" && os.Args[1] != "--prompt-file" && os.Args[1] != "-p") || os.Getenv("TONGTOU_TEST_DIAGNOSTIC") != "fixture" {
		return
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		os.Exit(2)
	}
	os.Stdout.WriteString(os.Getenv("TONGTOU_TEST_STDOUT"))
	os.Stderr.WriteString(os.Getenv("TONGTOU_TEST_STDERR"))
	if os.Getenv("TONGTOU_TEST_FAIL") == "yes" {
		os.Exit(1)
	}
	os.Exit(0)
}

func fixtureDiagnosticCLIs(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"grok", "agy"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		target := filepath.Join(dir, name)
		if err := os.Link(exe, target); err != nil {
			data, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, data, 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("TONGTOU_TEST_DIAGNOSTIC", "fixture")
}

func TestCLIStreamDiagnosticPriority(t *testing.T) {
	fixtureDiagnosticCLIs(t)
	link := fixtureOAuthURL()
	for _, tc := range []struct {
		name, cli, stdout, stderr, fail, want string
	}{
		{"login-stderr", "agy", "", "Login " + link, "yes", link},
		{"login-stdout", "agy", "Open " + link, "", "", link},
		{"plain", "grok", "\x1b[31mPlease sign in\x1b[0m\nGROK_API_KEY=hide-me", "", "", "Please sign in"},
		{"stderr", "grok", "ignored plain", "stderr wins", "", "stderr wins"},
		{"error", "grok", "ignored plain\n" + `{"type":"error","error":"login needed"}`, "ignored stderr", "", "login needed"},
		{"failed", "grok", `{"type":"failed","error":{"message":"no access token=hide-me"}}`, "ignored stderr", "yes", "no access"},
		{"message", "grok", `{"type":"error","message":"bad request","data":{}}`, "", "", "bad request"},
		{"detail", "grok", `{"type":"failed","detail":"auth required"}`, "", "", "auth required"},
		{"no-output", "grok", "", "", "", "returned empty output"},
		{"answer", "grok", "diagnostic\n" + `{"type":"text","data":"ok"}`, "warning", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TONGTOU_TEST_STDOUT", tc.stdout)
			t.Setenv("TONGTOU_TEST_STDERR", tc.stderr)
			t.Setenv("TONGTOU_TEST_FAIL", tc.fail)
			var output strings.Builder
			err := runStreamCLIOnce(t.Context(), tc.cli, seatExecSpec{stateDir: testStateDir(t), Route: "cli:" + tc.cli, Prompt: "hello", Permission: "read_only"}, func(v string, _ bool) { output.WriteString(v) })
			if tc.want == "" {
				if err != nil || output.String() != "ok" {
					t.Fatalf("successful text misclassified: %v, %q", err, output.String())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || output.Len() != 0 {
				t.Fatalf("unexpected diagnostic or model output: %v, %q", err, output.String())
			}
			for _, banned := range []string{"hide-me", "ignored", "\x1b"} {
				if strings.Contains(err.Error(), banned) {
					t.Fatal("diagnostic leaked sensitive or lower priority data")
				}
			}
		})
	}
}
