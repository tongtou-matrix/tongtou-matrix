package arch_test

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestPackagingDesktopHygiene(t *testing.T) {
	root := repositoryRoot(t)
	desk := filepath.Join(root, "packaging", "desktop")
	err := filepath.WalkDir(desk, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := filepath.Rel(desk, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() && (entry.Name() == "node_modules" || rel == "node_modules") {
			t.Errorf("node_modules is not allowed under packaging/desktop: %s", rel)
		}
		if entry.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".go", ".node":
			t.Errorf("forbidden packaging artifact %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	pkgRaw, err := os.ReadFile(filepath.Join(desk, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Scripts      map[string]string `json:"scripts"`
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(pkgRaw, &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg.Scripts["test"] != "node --test test/*.test.js" {
		t.Fatalf("package test script = %q", pkg.Scripts["test"])
	}
	if len(pkg.Dependencies) != 1 {
		t.Fatalf("desktop dependencies = %#v", pkg.Dependencies)
	}
	electron := pkg.Dependencies["electron"]
	if electronMajor(electron) < 41 {
		t.Fatalf("electron %q is below 41", electron)
	}
	for name := range pkg.Dependencies {
		lower := strings.ToLower(name)
		for _, banned := range []string{"sqlite", "pty", "keytar", "node-gyp", "gyp"} {
			if strings.Contains(lower, banned) {
				t.Errorf("native dependency %s", name)
			}
		}
	}

	fuseRaw, err := os.ReadFile(filepath.Join(desk, "fuses.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fuses map[string]string
	if err := json.Unmarshal(fuseRaw, &fuses); err != nil {
		t.Fatal(err)
	}
	wantFuses := map[string]string{
		"RunAsNode":                             "off",
		"EnableNodeOptionsEnvironmentVariable":  "off",
		"EnableNodeCliInspectArguments":         "off",
		"EnableCookieEncryption":                "on",
		"EnableEmbeddedAsarIntegrityValidation": "on",
		"OnlyLoadAppFromAsar":                   "on",
		"LoadBrowserProcessSpecificV8Snapshot":  "on",
		"GrantFileProtocolExtraPrivileges":      "off",
	}
	if len(fuses) != len(wantFuses) {
		t.Fatalf("fuse count = %d", len(fuses))
	}
	for name, want := range wantFuses {
		if fuses[name] != want {
			t.Errorf("fuse %s = %q, want %q", name, fuses[name], want)
		}
	}

	allowRaw, err := os.ReadFile(filepath.Join(desk, "allowlist.json"))
	if err != nil {
		t.Fatal(err)
	}
	var allow struct {
		Scheme string   `json:"scheme"`
		Hosts  []string `json:"hosts"`
	}
	if err := json.Unmarshal(allowRaw, &allow); err != nil {
		t.Fatal(err)
	}
	if allow.Scheme != "https" || len(allow.Hosts) == 0 {
		t.Fatalf("allowlist scheme/hosts invalid: %#v", allow)
	}
	seen := map[string]bool{}
	for _, host := range allow.Hosts {
		if seen[host] {
			t.Errorf("duplicate host %s", host)
		}
		seen[host] = true
		if strings.ContainsAny(host, "*@:/ ") || net.ParseIP(host) != nil {
			t.Errorf("host is not an exact dns name: %s", host)
		}
		if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || !strings.Contains(host, ".") {
			t.Errorf("host is not a registrable name: %s", host)
		}
	}

	builder, err := os.ReadFile(filepath.Join(desk, "electron-builder.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"asarIntegrityDigest: true", "hardenedRuntime: true", "perMachine: false", "/opt/tongtou-matrix/"} {
		if !strings.Contains(string(builder), needle) {
			t.Errorf("electron-builder.yml missing %s", needle)
		}
	}
	appRun, err := os.ReadFile(filepath.Join(desk, "linux", "AppRun"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(appRun)
	if !strings.Contains(text, "unshare -Ur true") || strings.Contains(text, "--no-sandbox") || strings.Contains(text, "sysctl") {
		t.Fatalf("AppRun probe contract failed")
	}
}

func electronMajor(version string) int {
	digits := strings.Builder{}
	for _, r := range version {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
			continue
		}
		if digits.Len() > 0 {
			break
		}
	}
	n, err := strconv.Atoi(digits.String())
	if err != nil {
		return 0
	}
	return n
}
