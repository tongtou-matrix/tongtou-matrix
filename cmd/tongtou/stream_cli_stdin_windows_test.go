//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func TestWinExecEnvironmentBlock(t *testing.T) {
	for _, kv := range filteredCLIEnv("codex", "Node_Options=override", "node_path=other") {
		k, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, "NODE_OPTIONS") || strings.EqualFold(k, "NODE_PATH") {
			t.Fatal("unexpected node override")
		}
	}
	env := []string{"Path=first", "PATH=second", "X=1", "x=2"}
	block, err := createEnvBlock(env)
	if err != nil || string(utf16.Decode(block)) != "Path=second\x00X=2\x00\x00" {
		t.Fatal(err, block)
	}
	dir := t.TempDir()
	safe := SanitizeDesktopChildEnv(env, []string{dir})
	value := envValue(safe, "PATH")
	if value == "" || !strings.Contains(strings.Join(safe, "\n"), "Path="+value) || strings.Contains(value, "second") {
		t.Fatal("lost Path spelling or inherited untrusted path")
	}
}

// The existing Windows CI filter runs TestWin*. Use the test PE as node.exe
// so real Windows quoting, script prefix and stdin cross the same boundary.
func TestWinExecShimChild(t *testing.T) {
	base := installWireCLI(t, "agy")
	root := base.InstallRoot
	if err := os.Rename(base.Path, filepath.Join(root, "node.exe")); err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(root, "node_modules", "@openai", "codex")
	if err := os.MkdirAll(filepath.Join(pkg, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(pkg, "bin", "codex.js")
	write := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(entry, "#!/usr/bin/env node\n")
	write(filepath.Join(pkg, "package.json"), `{"name":"@openai/codex","version":"1.2.3","bin":{"codex":"bin/codex.js"}}`)
	for ext, wrapper := range map[string]string{
		".cmd": `@"%~dp0\node.exe" "%~dp0\node_modules\@openai\codex\bin\codex.js" %*`,
		".ps1": `& "$PSScriptRoot/node.exe" "$PSScriptRoot/node_modules/@openai/codex/bin/codex.js" $args`,
	} {
		path := filepath.Join(root, "codex"+ext)
		write(path, wrapper)
		cli, err := adapter.ResolveCLI(path)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{entry, "exec", "--skip-git-repo-check", "--color", "never", "--sandbox", "read-only", "--json",
			"-c", `approval_policy="never"`, "-c", `shell_environment_policy.inherit="all"`, "--", "-"}
		checkCLIWire(t, cli, seatExecSpec{Prompt: wireBody(65537)}, want)
	}
}
