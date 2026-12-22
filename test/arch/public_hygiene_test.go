package arch_test

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

const defaultMaxGoLines = 500
const maxGoLineException = 650

type goLineException struct {
	MaxLines int
	Reason   string
}

// Keys are slash-separated Go file paths relative to the repository root.
var goLineExceptions = map[string]goLineException{}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate architecture test")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))
}

func TestPublicTreeHygiene(t *testing.T) {
	root := repositoryRoot(t)
	license, err := os.ReadFile(filepath.Join(root, "LICENSE"))
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"FSL-1.1-Apache-2.0", "Tongtou Matrix Contributors"} {
		if !bytes.Contains(license, []byte(required)) {
			t.Errorf("LICENSE missing %q", required)
		}
	}

	join := func(parts ...string) string { return strings.Join(parts, "") }
	forbidden := []string{
		join("Nexa", "Matrix"), join("nexa", "matrix"),
		join("NEXA", "MATRIX"),
		join("NM", "X_"), join("nm", "x_"),
		join("wan", "shan"), join("trio", "-trial"),
		join("tt-", "GROK"), join("pair", "-auto"),
		join("open", ".py"), join("cross", "fire"),
		join("grok", "-300k"),
	}
	closed := []string{
		join("ad", "mission"),
		join("internal/", "store"), join("internal/", "safety"),
		join("internal/", "gate"), join("internal/", "kernel"),
		join("internal/", "council"), join("internal/", "blades"),
		join("internal/", "workflow"), join("internal/", "lease"),
		join("internal/", "cockpit"),
	}
	forbidden = append(forbidden, closed...)
	bareCommand := join("n", "mx")
	bareUpperCommand := join("NM", "X")
	legacyDesign := join("DES", "IGN.md")
	forbidden = append(forbidden, legacyDesign)

	goFileLines := make(map[string]int)
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() && entry.Name() == ".git" {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.Type()&os.ModeSymlink != 0 {
			t.Errorf("symlink in public tree: %s", rel)
			return nil
		}
		for _, marker := range forbidden {
			if strings.Contains(rel, marker) {
				t.Errorf("forbidden marker %q in path %s", marker, rel)
			}
		}
		if containsWord(rel, bareCommand) || containsWord(rel, bareUpperCommand) {
			t.Errorf("legacy command in path %s", rel)
		}
		if rel == legacyDesign || strings.HasSuffix(rel, "/"+legacyDesign) {
			t.Errorf("forbidden design artifact: %s", rel)
		}
		for _, marker := range closed {
			if rel == marker || strings.HasPrefix(rel, marker+"/") || marker == closed[0] && (strings.HasPrefix(rel, "internal/"+marker+"/") || rel == "internal/"+marker) {
				t.Errorf("closed component path: %s", rel)
			}
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// A linked checkout has a local gitdir pointer in place of the
		// repository's .git directory. Neither is public source material.
		if rel == ".git" && bytes.HasPrefix(data, []byte("gitdir: ")) &&
			!bytes.ContainsAny(bytes.TrimSuffix(data, []byte("\n")), "\r\n") {
			return nil
		}
		if filepath.Ext(rel) == ".go" {
			goFileLines[rel] = countGoLines(data)
		}
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return nil
		}
		for _, marker := range forbidden {
			if bytes.Contains(data, []byte(marker)) {
				t.Errorf("forbidden marker %q in %s", marker, rel)
			}
		}
		if containsWord(string(data), bareCommand) || containsWord(string(data), bareUpperCommand) {
			t.Errorf("legacy command in %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, violation := range validateGoLineLimits(goFileLines, goLineExceptions) {
		t.Error(violation)
	}
}

func TestPublicWebBoundaries(t *testing.T) {
	root := repositoryRoot(t)
	for _, path := range []string{"SECURITY.md", "README.md", "README.zh-CN.md", "README.zh-TW.md", "packaging/npm/README.md", "cmd/tongtou/main.go"} {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		for _, term := range []string{
			"Windows Preview", "GOOS=windows", "go test -c", "windows-latest", "--pair-fd",
			"git worktree remove", ".gitignore", "reap_confirmed", "PGID", "setsid", "setpgid",
			"ErrUnsupportedPlatformIsolation", "ErrUnsupportedWindowsStepwiseSeal", "cleanup_unconfirmed",
			"OllamaOutputReserve = 1024 tokens", "UTF-8", "tokenizer", "digest", "gitOneShot", "UID",
		} {
			if !bytes.Contains(data, []byte(term)) {
				t.Errorf("%s missing Web boundary %q", path, term)
			}
		}
	}
}

func countGoLines(data []byte) int {
	lines := bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		lines++
	}
	return lines
}

func validateGoLineLimits(fileLines map[string]int, exceptions map[string]goLineException) []string {
	var violations []string
	for path, exception := range exceptions {
		if strings.TrimSpace(exception.Reason) == "" {
			violations = append(violations, fmt.Sprintf("Go line exception requires a reason: %s", path))
		}
		if exception.MaxLines <= defaultMaxGoLines || exception.MaxLines > maxGoLineException {
			violations = append(violations, fmt.Sprintf("Go line exception limit must be between %d and %d: %s (%d)",
				defaultMaxGoLines+1, maxGoLineException, path, exception.MaxLines))
		}
		if lines, exists := fileLines[path]; !exists || lines <= defaultMaxGoLines {
			violations = append(violations, fmt.Sprintf("stale Go line exception: %s is missing or within %d lines",
				path, defaultMaxGoLines))
		}
	}
	for path, lines := range fileLines {
		limit := defaultMaxGoLines
		if exception, exists := exceptions[path]; exists {
			limit = exception.MaxLines
		}
		if lines > limit {
			violations = append(violations, fmt.Sprintf("Go file exceeds %d lines: %s (%d)", limit, path, lines))
		}
	}
	sort.Strings(violations)
	return violations
}

func TestPublicGoLineLimitExceptionsValidation(t *testing.T) {
	const path = "fixture.go"
	validException := goLineException{MaxLines: 600, Reason: "Keep the related fixtures together."}
	for _, tc := range []struct {
		name      string
		lines     int
		exception goLineException
		want      string
	}{
		{"default boundary", 500, goLineException{}, ""},
		{"valid exception", 540, validException, ""},
		{"unexempt file", 501, goLineException{}, "exceeds 500 lines"},
		{"exception exceeded", 601, validException, "exceeds 600 lines"},
		{"blank reason", 540, goLineException{600, " \t"}, "requires a reason"},
		{"default as exception", 540, goLineException{500, validException.Reason}, "between 501 and 650"},
		{"upper boundary", 650, goLineException{650, validException.Reason}, ""},
		{"oversized exception", 540, goLineException{651, validException.Reason}, "between 501 and 650"},
		{"redundant exception", 500, validException, "stale Go line exception"},
		{"missing file", 0, validException, "stale Go line exception"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fileLines := make(map[string]int)
			if tc.lines > 0 {
				content := strings.Repeat("// fixture\n", tc.lines-1) + "// last line"
				fileLines[path] = countGoLines([]byte(content))
			}
			exceptions := make(map[string]goLineException)
			if tc.exception != (goLineException{}) {
				exceptions[path] = tc.exception
			}
			got := validateGoLineLimits(fileLines, exceptions)
			if tc.want == "" && len(got) > 0 {
				t.Fatalf("unexpected violations: %v", got)
			}
			if tc.want != "" && !strings.Contains(strings.Join(got, "\n"), tc.want) {
				t.Fatalf("violations = %v, want %q", got, tc.want)
			}
		})
	}
}

func containsWord(content, word string) bool {
	for start := 0; start < len(content); {
		index := strings.Index(content[start:], word)
		if index < 0 {
			return false
		}
		index += start
		end := index + len(word)
		before := index == 0 || !wordByte(content[index-1])
		after := end == len(content) || !wordByte(content[end])
		if before && after {
			return true
		}
		start = end
	}
	return false
}

func wordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

func TestModuleDependencies(t *testing.T) {
	file, err := os.Open(filepath.Join(repositoryRoot(t), "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	inRequire := false
	count := 0
	for scanner.Scan() {
		fields := strings.Fields(strings.SplitN(scanner.Text(), "//", 2)[0])
		if len(fields) == 0 {
			continue
		}
		if inRequire {
			if len(fields) == 1 && fields[0] == ")" {
				inRequire = false
				continue
			}
			if len(fields) != 2 || fields[0] != "golang.org/x/sys" {
				t.Errorf("unexpected dependency: %v", fields)
			}
			count++
			continue
		}
		switch fields[0] {
		case "module":
			if len(fields) != 2 || fields[1] != "github.com/tongtou-matrix/tongtou-matrix" {
				t.Errorf("unexpected module: %v", fields)
			}
		case "go", "toolchain":
			if len(fields) != 2 {
				t.Errorf("invalid module directive: %v", fields)
			}
		case "require":
			if len(fields) == 2 && fields[1] == "(" {
				inRequire = true
			} else if len(fields) == 3 && fields[1] == "golang.org/x/sys" {
				count++
			} else {
				t.Errorf("unexpected dependency: %v", fields)
			}
		default:
			t.Errorf("unexpected module directive: %v", fields)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if inRequire {
		t.Error("unterminated require block")
	}
	if count != 1 {
		t.Errorf("want exactly one dependency, got %d", count)
	}
}
