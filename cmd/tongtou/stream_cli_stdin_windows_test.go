//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

// pinDir uses the Windows known folder, regardless of USERPROFILE. Reserve a
// fresh leaf exclusively or fail without opening an existing user's bindings.
// These tests use Setenv and run serially. One test installs two different CLIs.
var wireFixture struct {
	owner *testing.T
	pins  windows.Handle
	dir   string
}

func wireInstallDir(t *testing.T) string {
	t.Helper()
	if wireFixture.owner == t {
		return wireFixture.dir
	}
	// Register removal before any long-lived child registers its shutdown.
	dir := filepath.Join(testStateDir(t), "中文 空格 &^%")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	profile, err := windows.KnownFolderPath(windows.FOLDERID_Profile, windows.KF_FLAG_DONT_VERIFY)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := brand.OpenLocalInput(profile, "", true)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	h, err := brand.StateChild(windows.Handle(parent.Fd()), ".tongtou-cli-bindings", true, true)
	if err != nil {
		t.Fatalf("wire tests require a clean Windows profile: %v", err)
	}
	wireFixture.owner, wireFixture.pins, wireFixture.dir = t, h, dir
	t.Cleanup(func() {
		wireFixture.owner, wireFixture.pins, wireFixture.dir = nil, 0, ""
		defer windows.CloseHandle(h)
		removeWirePin(t, h, "bindings.lock", "")
		if err := brand.DeleteState(h); err != nil {
			t.Error(err)
		}
	})
	// UpdateBinding re-discovers by bare name, including Grok's extra roots.
	t.Setenv("PATH", dir)
	t.Setenv("USERPROFILE", filepath.Dir(dir))
	t.Setenv("GROK_BIN_DIR", dir)
	return dir
}

func removeWirePin(t *testing.T, dir windows.Handle, name, digest string) {
	t.Helper()
	f, err := brand.StateFile(dir, name, windows.DELETE|windows.GENERIC_READ, windows.FILE_OPEN)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Error(err)
		return
	}
	defer f.Close()
	if digest != "" {
		var pin struct{ Digest string }
		if json.NewDecoder(f).Decode(&pin) != nil || pin.Digest != digest {
			t.Errorf("refusing to remove changed binding %s", name)
			return
		}
	}
	if err := brand.DeleteState(windows.Handle(f.Fd())); err != nil {
		t.Error(err)
	}
}

func resolveWireCLI(t *testing.T, path string) adapter.CLIExecutable {
	t.Helper()
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if wireFixture.owner != t || filepath.Dir(path) != wireFixture.dir {
		t.Fatal("unowned wire fixture")
	}
	d := adapter.DiscoverCLI(path, "")
	if d.Reason != "approval_required" || d.Fingerprint == "" || d.Eligible() {
		t.Fatalf("expected unapproved fixture %s, got %s", name, d.Reason)
	}
	pins := wireFixture.pins
	t.Cleanup(func() { removeWirePin(t, pins, name+".json", d.Fingerprint) })
	if err := d.UpdateBinding(""); err != nil {
		t.Fatalf("bind %s: %v", name, err)
	}
	cli, err := adapter.ResolveCLI(path)
	if err != nil || !strings.EqualFold(cli.Path, path) || !strings.HasPrefix(cli.Identity, d.Fingerprint+":") {
		t.Fatalf("resolve bound fixture %s: %v", name, err)
	}
	return cli
}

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
	for ext, wrapper := range map[string]string{
		".cmd": `@"%~dp0\node.exe" "%~dp0\node_modules\@openai\codex\bin\codex.js" %*`,
		".ps1": `& "$PSScriptRoot/node.exe" "$PSScriptRoot/node_modules/@openai/codex/bin/codex.js" $args`,
	} {
		t.Run(ext, func(t *testing.T) { checkWireShim(t, ext, wrapper) })
	}
}

func checkWireShim(t *testing.T, ext, wrapper string) {
	t.Helper()
	root := filepath.Dir(installWireBinary(t, "node"))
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
	path := filepath.Join(root, "codex"+ext)
	write(path, wrapper)
	cli := resolveWireCLI(t, path)
	want := []string{entry, "exec", "--skip-git-repo-check", "--color", "never", "--sandbox", "read-only", "--json",
		"-c", `approval_policy="never"`, "-c", `shell_environment_policy.inherit="all"`, "--", "-"}
	checkCLIWire(t, cli, seatExecSpec{Prompt: wireBody(65537)}, want)
}
