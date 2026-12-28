package adapter

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

// Both the package manifest and every invocation in the wrapper must agree
// with a known bin. Neither is allowed to supply arbitrary interpreter flags.
var npmCLIs = map[string]struct {
	pkg  string
	bins []string
}{
	"claude": {"@anthropic-ai/claude-code", []string{"cli.js", "bin/claude.exe"}},
	"codex":  {"@openai/codex", []string{"bin/codex.js"}},
	"gemini": {"@google/gemini-cli", []string{"dist/index.js", "bundle/gemini.js"}},
	"qwen":   {"@qwen-code/qwen-code", []string{"cli-entry.js", "cli.js", "dist/cli.js", "dist/index.js"}},
	"grok":   {"@xai-official/grok", []string{"bin/grok", "bin/grok.js"}},
}

var packageVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+][a-zA-Z0-9.+-]+)?$`)

func readCLIText(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	const limit = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(raw) == 0 || len(raw) > limit || !utf8.Valid(raw) || strings.IndexByte(string(raw), 0) >= 0 {
		return "", ErrAdapterUnavailable
	}
	return strings.TrimPrefix(string(raw), "\ufeff"), nil
}

func packageEntry(cli CLIExecutable) (string, string, error) {
	spec, ok := npmCLIs[cli.Name]
	if !ok {
		return "", "", ErrAdapterUnavailable
	}
	dir := "node_modules/" + spec.pkg + "/"
	manifest, err := installedFile(cli.InstallRoot, filepath.FromSlash(dir+"package.json"))
	if err != nil {
		return "", "", err
	}
	raw, err := readCLIText(manifest)
	if err != nil {
		return "", "", err
	}
	var meta struct {
		Name, Version string
		Bin           json.RawMessage
	}
	if redact.ValidateJSONStructure([]byte(raw)) != nil || json.Unmarshal([]byte(raw), &meta) != nil ||
		meta.Name != spec.pkg || !packageVersion.MatchString(meta.Version) {
		return "", "", ErrAdapterUnavailable
	}
	var bin string
	if json.Unmarshal(meta.Bin, &bin) != nil {
		var bins map[string]string
		if json.Unmarshal(meta.Bin, &bins) != nil {
			return "", "", ErrAdapterUnavailable
		}
		bin = bins[cli.Name]
	}
	bin = strings.TrimPrefix(bin, "./")
	if !slices.Contains(spec.bins, bin) {
		return "", "", ErrAdapterUnavailable
	}
	return dir + bin, meta.Version, nil
}

func resolvePackageCLI(cli CLIExecutable, programFiles string) (CLIExecutable, error) {
	var zero CLIExecutable
	raw, err := readCLIText(cli.Path)
	if err != nil {
		return zero, err
	}
	if cli.Name == "kimi" {
		return resolvePythonCLI(cli, raw)
	}
	rel, version, err := packageEntry(cli)
	if err != nil {
		return zero, err
	}
	entry, err := installedFile(cli.InstallRoot, filepath.FromSlash(rel))
	if err != nil {
		return zero, err
	}
	if st, err := os.Stat(entry); err != nil || st.Size() == 0 {
		return zero, ErrAdapterUnavailable
	}
	cli.Version = version
	cli.files = []string{filepath.Join(cli.InstallRoot, "node_modules", npmCLIs[cli.Name].pkg, "package.json"), entry}
	if filepath.Ext(entry) == ".exe" {
		if !knownNativeShim(raw, filepath.Ext(cli.Path), rel) || !nativeImage(entry) {
			return zero, ErrAdapterUnavailable
		}
		cli.binary = entry
		return cli, nil
	}
	if !knownNodeShim(raw, filepath.Ext(cli.Path), rel) {
		return zero, ErrAdapterUnavailable
	}
	cli.prefix = []string{entry}
	if programFiles == scanOnly {
		return cli, nil
	}
	cli.binary, err = nodeRuntime(cli.InstallRoot, programFiles)
	if err != nil {
		return zero, err
	}
	cli.prefix = []string{entry}
	return cli, nil
}

// npm's per-user global prefix often has no node.exe. Only allow the
// conventional machine install as a fallback, never an arbitrary PATH hit.
func nodeRuntime(root, programFiles string) (string, error) {
	if _, err := os.Lstat(filepath.Join(root, "node.exe")); os.IsNotExist(err) && filepath.IsAbs(programFiles) {
		root = filepath.Join(programFiles, "nodejs")
	}
	file, err := installedFile(root, "node.exe")
	if err != nil || !nativeImage(file) {
		return "", ErrAdapterUnavailable
	}
	return file, nil
}

func resolvePythonCLI(cli CLIExecutable, raw string) (CLIExecutable, error) {
	var zero CLIExecutable
	cmd := strings.EqualFold(filepath.Ext(cli.Path), ".cmd")
	if !knownPythonShim(raw, cmd) {
		return zero, ErrAdapterUnavailable
	}
	python, err := installedFile(cli.InstallRoot, "python.exe")
	if err != nil || !nativeImage(python) {
		return zero, ErrAdapterUnavailable
	}
	main, err := installedFile(cli.InstallRoot, filepath.FromSlash("Lib/site-packages/kimi_cli/__main__.py"))
	if err != nil {
		return zero, err
	}
	if _, err := installedFile(filepath.Dir(main), "__init__.py"); err != nil {
		return zero, err
	}
	// Isolated mode excludes the workspace and PYTHONPATH from module lookup.
	cli.files = []string{main, filepath.Join(filepath.Dir(main), "__init__.py")}
	cli.binary = python
	cli.prefix = []string{"-I", "-X", "utf8", "-m", "kimi_cli"}
	return cli, nil
}
