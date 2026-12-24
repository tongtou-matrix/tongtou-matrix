package arch_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopBoundaryDrift(t *testing.T) {
	if indexProblem("120000", "packaging/desktop/package.json") != "symlink" {
		t.Fatal("symlink mode accepted")
	}
	if indexProblem("100644", "packaging/desktop/staging/tongtou") != "staging" {
		t.Fatal("staging payload accepted")
	}
	if indexProblem("100644", "packaging/desktop/staging/.gitignore") != "" {
		t.Fatal("staging gitignore rejected")
	}
	if indexProblem("100644", "packaging/desktop/.npm/cache") != "cache" || indexProblem("100644", "packaging/desktop/.cache/tsc") != "cache" {
		t.Fatal("cache directory accepted")
	}
	if indexProblem("100644", "packaging/desktop/package.json") != "" {
		t.Fatal("regular file rejected")
	}
	if diffList(desktopFiles()[:len(desktopFiles())-1], desktopFiles()) == "" {
		t.Fatal("short file list matched")
	}
	hosts := []string{"tongtoumatrix.com", "www.tongtoumatrix.com", "github.com", "gitee.com", "evil.example"}
	if diffList(hosts, []string{"tongtoumatrix.com", "www.tongtoumatrix.com", "github.com", "gitee.com"}) == "" {
		t.Fatal("extra host matched the frozen set")
	}
}

func splitIndexRecord(item []byte) (string, string, bool) {
	tab := bytes.IndexByte(item, '\t')
	if tab <= 0 {
		return "", "", false
	}
	fields := strings.Fields(string(item[:tab]))
	if len(fields) == 0 {
		return "", "", false
	}
	return fields[0], string(item[tab+1:]), true
}

func indexProblem(mode, slash string) string {
	if mode == "120000" {
		return "symlink"
	}
	for _, segment := range strings.Split(slash, "/") {
		if segment == ".npm" || segment == ".cache" {
			return "cache"
		}
	}
	const prefix = "packaging/desktop/staging/"
	if strings.HasPrefix(slash, prefix) && filepath.Base(slash) != ".gitignore" {
		return "staging"
	}
	return ""
}

func diffList(got, want []string) string {
	if len(got) != len(want) {
		return fmt.Sprintf("len %d want %d (%#v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			return fmt.Sprintf("[%d] %q want %q", i, got[i], want[i])
		}
	}
	return ""
}

func desktopFiles() []string {
	return []string{
		"package.json",
		"dist/main/index.js",
		"dist/main/allowlist.js",
		"dist/main/app_forward.js",
		"dist/main/bridge_host.js",
		"dist/main/bridge_policy.js",
		"dist/main/core_launch.js",
		"dist/main/env_sanitize.js",
		"dist/main/lifecycle.js",
		"dist/main/mtls_client.js",
		"dist/preload/index.js",
		"dist/allowlist.json",
		"!src/**",
		"!**/*.ts",
		"!**/*.d.ts",
		"!**/*.map",
		"!test/**",
		"!scripts/**",
		"!fuses.json",
		"!node_modules/**",
	}
}

func checkProjectInputs(t *testing.T, desk, name, extends string, include, files []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(desk, name))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Extends string   `json:"extends"`
		Include []string `json:"include"`
		Files   []string `json:"files"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(name, err)
	}
	if doc.Extends != extends {
		t.Errorf("%s extends = %q", name, doc.Extends)
	}
	if extends != "" {
		resolved := filepath.Clean(filepath.Join(desk, filepath.FromSlash(doc.Extends)))
		if resolved != filepath.Join(desk, "tsconfig.base.json") {
			t.Errorf("%s resolved extends = %s", name, resolved)
		}
		base, readErr := os.ReadFile(resolved)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !bytes.Contains(base, []byte(`"target": "ES2024"`)) {
			t.Errorf("%s extends did not resolve to the base compiler options", name)
		}
	}
	if diff := diffList(doc.Include, include); diff != "" {
		t.Errorf("%s include %s", name, diff)
	}
	if diff := diffList(doc.Files, files); diff != "" {
		t.Errorf("%s files %s", name, diff)
	}
}

func lineIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func unquoteYAML(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		var parsed string
		if err := json.Unmarshal([]byte(value), &parsed); err == nil {
			return parsed
		}
	}
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		return strings.ReplaceAll(value[1:len(value)-1], "''", "'")
	}
	return value
}

func collectList(lines []string, parentIndent int) []string {
	var items []string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if lineIndent(line) <= parentIndent {
			break
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "- ") {
			break
		}
		items = append(items, unquoteYAML(trimmed[2:]))
	}
	return items
}

func yamlList(text, key string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != key+":" {
			continue
		}
		return collectList(lines[i+1:], lineIndent(line))
	}
	return nil
}

func yamlScalar(text, key string) string {
	prefix := key + ":"
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			return unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)))
		}
	}
	return ""
}

func sectionList(text, section, key string) []string {
	lines := strings.Split(text, "\n")
	inSection := false
	sectionIndent := 0
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := lineIndent(line)
		trimmed := strings.TrimSpace(line)
		if !inSection {
			if indent == 0 && trimmed == section+":" {
				inSection = true
				sectionIndent = indent
			}
			continue
		}
		if indent <= sectionIndent {
			break
		}
		if trimmed == key+":" {
			return collectList(lines[i+1:], indent)
		}
	}
	return nil
}

func extraResourcePairs(text string) [][2]string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "extraResources:" {
			continue
		}
		indent := lineIndent(line)
		var pairs [][2]string
		from, to := "", ""
		flush := func() {
			if from == "" && to == "" {
				return
			}
			pairs = append(pairs, [2]string{from, to})
			from, to = "", ""
		}
		for _, next := range lines[i+1:] {
			if strings.TrimSpace(next) == "" {
				continue
			}
			if lineIndent(next) <= indent {
				break
			}
			trimmed := strings.TrimSpace(next)
			if strings.HasPrefix(trimmed, "- ") {
				flush()
				trimmed = strings.TrimSpace(trimmed[2:])
			}
			if strings.HasPrefix(trimmed, "from:") {
				from = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "from:")))
			} else if strings.HasPrefix(trimmed, "to:") {
				to = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "to:")))
			}
		}
		flush()
		return pairs
	}
	return nil
}
