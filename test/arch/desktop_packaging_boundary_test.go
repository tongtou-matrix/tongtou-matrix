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
	frozen := []string{"tongtoumatrix.com", "www.tongtoumatrix.com", "github.com", "gitee.com"}
	if diffList(hosts, frozen) == "" || hostSetEqual(hosts, frozen) {
		t.Fatal("extra host matched the frozen set")
	}
	left := []string{"tongtoumatrix.com,www.tongtoumatrix.com", "github.com", "gitee.com"}
	right := []string{"tongtoumatrix.com", "www.tongtoumatrix.com,github.com", "gitee.com"}
	if strings.Join(left, ",") != strings.Join(right, ",") || hostSetEqual(left, right) || diffList(left, right) == "" {
		t.Fatal("host comparison collapsed distinct names")
	}
	commented := "files:\n  - package.json\n  # still listed\n  - dist/main/sneak.js\n"
	parsed := yamlList(commented, "files")
	if !containsItem(parsed, "package.json") || !containsItem(parsed, "dist/main/sneak.js") {
		t.Fatalf("comment stopped the files list: %#v", parsed)
	}
	resources := extraResourceList("extraResources:\n  - from: staging/tongtou\n    to: tongtou\n  # plain entry\n  - linux/plain-sidecar\n")
	if len(resources) != 2 || resources[0].From != "staging/tongtou" || resources[0].To != "tongtou" || !containsResourcePath(resources, "linux/plain-sidecar") {
		t.Fatalf("resource variant was not parsed: %#v", resources)
	}
	sample := "mac:\n  extraResources:\n    - from: staging/tongtou\n      to: tongtou\nlinux:\n  extraResources:\n    - from: staging/tongtou\n      to: tongtou\n    - from: linux/tongtou-matrix-deb.apparmor\n      to: apparmor/tongtou-matrix-deb\nwin:\n  extraResources:\n    - from: staging/tongtou.exe\n      to: tongtou.exe\n"
	mac := sectionExtraResources(sample, "mac")
	linux := sectionExtraResources(sample, "linux")
	win := sectionExtraResources(sample, "win")
	if len(mac) != 1 || mac[0].From != "staging/tongtou" || mac[0].To != "tongtou" || len(win) != 1 || win[0].From != "staging/tongtou.exe" || win[0].To != "tongtou.exe" {
		t.Fatalf("platform sidecar sample mac %#v win %#v", mac, win)
	}
	if len(linux) != 2 || linux[0].To != "tongtou" || linux[1].To != "apparmor/tongtou-matrix-deb" {
		t.Fatalf("platform sidecar sample linux %#v", linux)
	}
	hashList := yamlList("files:\n  - dist/main/index.js#alt\n", "files")
	if containsItem(hashList, "dist/main/index.js") || !containsItem(hashList, "dist/main/index.js#alt") {
		t.Fatalf("hash suffix parsed as a comment: %#v", hashList)
	}
	crlf := "files:\r\n  - package.json\r\n  - dist/main/index.js\r\n"
	replaced := mustReplaceYAML(t, crlf, "  - dist/main/index.js\n", "")
	crlfList := yamlList(replaced, "files")
	if strings.Contains(replaced, "\r") || containsItem(crlfList, "dist/main/index.js") || !containsItem(crlfList, "package.json") {
		t.Fatalf("crlf replacement did not apply: %#v %q", crlfList, replaced)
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

func yamlCode(line string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if inSingle || inDouble {
				continue
			}
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
				return strings.TrimRight(line[:i], " \t")
			}
		}
	}
	return line
}

func normalizeYAML(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

func mustReplaceYAML(t *testing.T, text, old, next string) string {
	t.Helper()
	text = normalizeYAML(text)
	if !strings.Contains(text, old) {
		t.Fatalf("yaml replacement anchor missing: %q", old)
	}
	replaced := strings.Replace(text, old, next, 1)
	if replaced == text {
		t.Fatal("yaml replacement did not apply")
	}
	return replaced
}

func collectList(lines []string, parentIndent int) []string {
	var items []string
	for _, line := range lines {
		code := yamlCode(line)
		if strings.TrimSpace(code) == "" {
			continue
		}
		if lineIndent(code) <= parentIndent {
			break
		}
		trimmed := strings.TrimSpace(code)
		if !strings.HasPrefix(trimmed, "- ") {
			break
		}
		items = append(items, unquoteYAML(trimmed[2:]))
	}
	return items
}

func hostSetEqual(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[string]int{}
	for _, host := range got {
		seen[host]++
	}
	for _, host := range want {
		if seen[host] == 0 {
			return false
		}
		seen[host]--
	}
	for _, count := range seen {
		if count != 0 {
			return false
		}
	}
	return true
}

func containsItem(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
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

type desktopResource struct {
	From string
	To   string
	Path string
}

func extraResourceList(text string) []desktopResource {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(yamlCode(line)) == "extraResources:" {
			return readExtraResourceItems(lines, i)
		}
	}
	return nil
}

func sectionExtraResources(text, section string) []desktopResource {
	lines := strings.Split(text, "\n")
	inSection := false
	sectionIndent := 0
	for i, line := range lines {
		code := yamlCode(line)
		if strings.TrimSpace(code) == "" {
			continue
		}
		indent := lineIndent(code)
		trimmed := strings.TrimSpace(code)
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
		if trimmed == "extraResources:" {
			return readExtraResourceItems(lines, i)
		}
	}
	return nil
}

func readExtraResourceItems(lines []string, at int) []desktopResource {
	content := yamlCode(lines[at])
	indent := lineIndent(content)
	var items []desktopResource
	var current *desktopResource
	flush := func() {
		if current == nil {
			return
		}
		items = append(items, *current)
		current = nil
	}
	for _, next := range lines[at+1:] {
		code := yamlCode(next)
		if strings.TrimSpace(code) == "" {
			continue
		}
		if lineIndent(code) <= indent {
			break
		}
		trimmed := strings.TrimSpace(code)
		if strings.HasPrefix(trimmed, "- ") {
			flush()
			rest := strings.TrimSpace(trimmed[2:])
			if strings.HasPrefix(rest, "from:") {
				current = &desktopResource{From: unquoteYAML(strings.TrimSpace(strings.TrimPrefix(rest, "from:")))}
			} else if strings.HasPrefix(rest, "to:") {
				current = &desktopResource{To: unquoteYAML(strings.TrimSpace(strings.TrimPrefix(rest, "to:")))}
			} else {
				items = append(items, desktopResource{Path: unquoteYAML(rest)})
			}
			continue
		}
		if current == nil {
			current = &desktopResource{}
		}
		if strings.HasPrefix(trimmed, "from:") {
			current.From = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "from:")))
		} else if strings.HasPrefix(trimmed, "to:") {
			current.To = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "to:")))
		}
	}
	flush()
	return items
}

func containsResourcePath(items []desktopResource, want string) bool {
	for _, item := range items {
		if item.Path == want {
			return true
		}
	}
	return false
}
