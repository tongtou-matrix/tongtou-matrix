package arch_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestGoReleaseFlags(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(repositoryRoot(t), path))
		if err != nil {
			t.Fatal(err)
		}
		return normalizeYAML(string(data))
	}

	// The npm archives consume the single GoReleaser build for all six targets.
	release := read(".goreleaser.yaml")
	for key, want := range map[string]string{
		"env":     "CGO_ENABLED=0",
		"flags":   "-trimpath",
		"ldflags": "-s -w -X main.Version={{.Version}} -X main.Commit={{.Commit}}",
	} {
		if diff := diffList(sectionList(release, "builds", key), []string{want}); diff != "" {
			t.Errorf("GoReleaser builds.%s drift: %s", key, diff)
		}
	}

	// Keep CGO disabled only on build steps. The race tests still need it.
	workflow := read(".github/workflows/ci.yml")
	build := regexp.MustCompile(`^go build -trimpath -ldflags="-s -w" -o ("[^"]+"|\S+) \./cmd/tongtou$`)
	count := 0
	for _, step := range strings.Split(workflow, "\n      - ") {
		for _, line := range strings.Split(step, "\n") {
			cmd := strings.TrimPrefix(strings.TrimSpace(yamlCode(line)), "run: ")
			if !strings.HasPrefix(cmd, "go build ") {
				continue
			}
			count++
			if yamlScalar(step, "CGO_ENABLED") != "0" || !build.MatchString(cmd) {
				t.Errorf("CI build must disable CGO, trim paths and strip symbols: %s", cmd)
			}
		}
	}
	if count != 3 {
		t.Errorf("expected Linux, Windows and cross builds, found %d", count)
	}
}
