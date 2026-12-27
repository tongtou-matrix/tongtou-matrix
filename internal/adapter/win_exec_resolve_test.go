package adapter

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The resolver runs on every host. Windows also exercises real test images.
func winTestImage(t *testing.T) []byte {
	t.Helper()
	if runtime.GOOS == "windows" {
		path, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	data := make([]byte, 512)
	copy(data, "MZ")
	data[60] = 64
	pe := data[64:]
	copy(pe, "PE")
	for i, v := range map[int]uint16{4: 0x8664, 6: 1, 20: 240, 22: 2, 24: 0x20b, 92: 3} {
		binary.LittleEndian.PutUint16(pe[i:], v)
	}
	return data
}

func writeWinTest(t *testing.T, dir, rel string, b []byte) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func winTestDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "中文 目录 & % test")
}

func TestWinExecNative(t *testing.T) {
	root := winTestDir(t)
	image := winTestImage(t)
	path := writeWinTest(t, root, "agy.exe", image)
	cli, err := resolveWindowsCLI(path, "")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--model", "a b", "quote\"", "& | ^ %"}
	cmd := cli.CommandContext(t.Context(), args...)
	if cli.Name != "agy" || cli.InstallRoot != root || cli.Version == "" || cmd.Path != path || !slices.Equal(cmd.Args[1:], args) {
		t.Fatalf("wrong native command %+v %q", cli, cmd.Args)
	}
	for _, name := range []string{"cmd.exe", "powershell.exe", "pwsh.exe", "unknown.exe", "agy.bat", "agy.js"} {
		invalid := writeWinTest(t, root, name, image)
		if _, err := resolveWindowsCLI(invalid, ""); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	writeWinTest(t, root, "agy.exe", []byte("MZ not an image"))
	for _, invalid := range []string{path, "agy.exe", root + string(filepath.Separator) + ".." + string(filepath.Separator) + "agy.exe", root} {
		if _, err := resolveWindowsCLI(invalid, ""); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
}

const codexDir = "node_modules/@openai/codex/"
const codexManifest = `{"name":"@openai/codex","version":"1.2.3","bin":{"codex":"./bin/codex.js"}}`
const codexWrapper = `@"%~dp0\node.exe" "%~dp0\node_modules\@openai\codex\bin\codex.js" %*`

func TestWinExecNPM(t *testing.T) {
	root := winTestDir(t)
	node := writeWinTest(t, root, "node.exe", winTestImage(t))
	for _, tc := range []struct{ name, pkg, bin string }{
		{"codex", "@openai/codex", "bin/codex.js"}, {"claude", "@anthropic-ai/claude-code", "cli.js"},
		{"grok", "@xai-official/grok", "bin/grok"}, {"qwen", "@qwen-code/qwen-code", "cli-entry.js"},
		{"gemini", "@google/gemini-cli", "bundle/gemini.js"},
	} {
		dir := "node_modules/" + tc.pkg + "/"
		rel := dir + tc.bin
		manifest := `{"name":"` + tc.pkg + `","version":"1.0.91","bin":{"` + tc.name + `":"` + tc.bin + `"}}`
		writeWinTest(t, root, dir+"package.json", []byte(manifest))
		entry := writeWinTest(t, root, rel, []byte("#!/usr/bin/env node\n"))
		for _, ext := range []string{".ps1", ".cmd"} {
			raw := strings.ReplaceAll(npmPS, "<entry>", rel)
			if ext == ".cmd" {
				raw = strings.ReplaceAll(npmCMD, "<entry>", strings.ReplaceAll(rel, "/", "\\"))
			}
			path := writeWinTest(t, root, tc.name+ext, []byte("\ufeff"+strings.ReplaceAll(raw, "\n", "\r\n")+"\r\n"))
			found, err := windowsCandidate(tc.name, root)
			if err != nil || found != path {
				t.Fatalf("%q not discovered: %q %v", path, found, err)
			}
			cli, err := resolveWindowsCLI(path, "")
			if err != nil {
				t.Fatal(tc.name, ext, err)
			}
			cmd := cli.CommandContext(t.Context(), "--output-format", "stream-json")
			want := []string{node, entry, "--output-format", "stream-json"}
			if cli.Name != tc.name || cli.Version != "1.0.91" || cli.InstallRoot != root || cmd.Path != node || !slices.Equal(cmd.Args, want) {
				t.Fatalf("%+v %q", cli, cmd.Args)
			}
		}
	}
}

func TestWinExecRejectUnknownOrEscaping(t *testing.T) {
	root := winTestDir(t)
	image := winTestImage(t)
	writeWinTest(t, root, "node.exe", image)
	writeWinTest(t, root, codexDir+"bin/codex.js", []byte("ok"))
	for _, tc := range []struct{ shim, manifest string }{
		{"echo unknown", codexManifest},
		{codexWrapper + "\r", codexManifest},
		{codexWrapper, strings.Replace(codexManifest, "{", "{\"name\":\"other\",", 1)},
		{codexWrapper + " & echo extra", codexManifest},
		{strings.Replace(codexWrapper, "bin", "..", 1), codexManifest},
		{strings.Replace(codexWrapper, "node.exe", "other.exe", 1), codexManifest},
		{codexWrapper, strings.Replace(codexManifest, "@openai", "@other", 1)},
		{codexWrapper, strings.Replace(codexManifest, "./bin", "../bin", 1)},
		{codexWrapper, strings.Replace(codexManifest, "./bin", "C:/other", 1)},
		{codexWrapper, "{}"},
	} {
		writeWinTest(t, root, codexDir+"package.json", []byte(tc.manifest))
		path := writeWinTest(t, root, "codex.cmd", []byte(tc.shim))
		if _, err := resolveWindowsCLI(path, ""); err == nil {
			t.Fatal("accepted invalid shim or manifest", tc)
		}
	}
	writeWinTest(t, root, codexDir+"package.json", []byte(codexManifest))
	path := writeWinTest(t, root, "codex.cmd", []byte(codexWrapper))
	if _, err := resolveWindowsCLI(path, ""); err != nil {
		t.Fatal(err)
	}
	writeWinTest(t, root, "node.exe", []byte("invalid"))
	if _, err := resolveWindowsCLI(path, ""); err == nil {
		t.Fatal("accepted invalid node.exe")
	}
}

func TestWinExecRejectLinks(t *testing.T) {
	image := winTestImage(t)
	for _, link := range []string{"node.exe", codexDir + "bin/codex.js", codexDir + "package.json", "codex.cmd"} {
		t.Run(link, func(t *testing.T) {
			root := winTestDir(t)
			for name, b := range map[string][]byte{"node.exe": image, codexDir + "bin/codex.js": []byte("ok"), codexDir + "package.json": []byte(codexManifest), "codex.cmd": []byte(codexWrapper)} {
				if name != link {
					writeWinTest(t, root, name, b)
					continue
				}
				outside := writeWinTest(t, t.TempDir(), filepath.Base(name), b)
				dest := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, dest); err != nil {
					if runtime.GOOS == "windows" {
						t.Skip(err)
					}
					t.Fatal(err)
				}
			}
			if _, err := resolveWindowsCLI(filepath.Join(root, "codex.cmd"), ""); err == nil {
				t.Fatal("followed link")
			}
		})
	}
}

func TestWinExecLegacyPython(t *testing.T) {
	root := winTestDir(t)
	python := writeWinTest(t, root, "python.exe", winTestImage(t))
	path := writeWinTest(t, root, "kimi.cmd", []byte(`@"%~dp0\python.exe" -m kimi_cli %*`))
	if _, err := resolveWindowsCLI(path, ""); err == nil {
		t.Fatal("missing package")
	}
	for _, name := range []string{"__init__.py", "__main__.py"} {
		writeWinTest(t, root, "Lib/site-packages/kimi_cli/"+name, []byte("# package"))
	}
	cli, err := resolveWindowsCLI(path, "")
	if err != nil {
		t.Fatal(err)
	}
	cmd := cli.CommandContext(t.Context(), "--version")
	if !slices.Equal(cmd.Args, []string{python, "-I", "-X", "utf8", "-m", "kimi_cli", "--version"}) {
		t.Fatal(cmd.Args)
	}
}

func TestWinExecNativePackage(t *testing.T) {
	root := winTestDir(t)
	const dir = "node_modules/@anthropic-ai/claude-code/"
	manifest := `{"name":"@anthropic-ai/claude-code","version":"2.1.358","bin":{"claude":"bin/claude.exe"}}`
	writeWinTest(t, root, dir+"package.json", []byte(manifest))
	path := writeWinTest(t, root, "claude.cmd", []byte(npmCMDHead+`"%dp0%\node_modules\@anthropic-ai\claude-code\bin\claude.exe" %*`))
	entry := writeWinTest(t, root, dir+"bin/claude.exe", winTestImage(t))
	cli, err := resolveWindowsCLI(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := cli.CommandContext(t.Context(), "-p").Args; !slices.Equal(got, []string{entry, "-p"}) || cli.Version != "2.1.358" {
		t.Fatal(got, cli.Version)
	}
	writeWinTest(t, root, dir+"bin/claude.exe", []byte("not native"))
	if _, err := resolveWindowsCLI(path, ""); err == nil {
		t.Fatal("non-native package bin")
	}
}

func TestWinExecMachineNode(t *testing.T) {
	root, pf := winTestDir(t), winTestDir(t)
	node := writeWinTest(t, pf, "nodejs/node.exe", winTestImage(t))
	writeWinTest(t, root, codexDir+"package.json", []byte(codexManifest))
	writeWinTest(t, root, codexDir+"bin/codex.js", []byte("ok"))
	path := writeWinTest(t, root, "codex.cmd", []byte(codexWrapper))
	t.Setenv("PATH", filepath.Dir(node))
	if _, err := resolveWindowsCLI(path, ""); err == nil {
		t.Fatal("unbound PATH interpreter")
	}
	cli, err := resolveWindowsCLI(path, pf)
	if err != nil || cli.binary != node {
		t.Fatal(err, cli.binary)
	}
	writeWinTest(t, root, "node.exe", []byte("invalid"))
	if _, err := resolveWindowsCLI(path, pf); err == nil {
		t.Fatal("bypassed invalid local interpreter")
	}
}
