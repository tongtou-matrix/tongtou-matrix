package arch_test

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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
		info, infoErr := os.Lstat(path)
		if infoErr != nil {
			return infoErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("symlink is not allowed under packaging/desktop: %s", rel)
		}
		name := entry.Name()
		if entry.IsDir() && (name == "node_modules" || name == "dist" || name == "release") {
			t.Errorf("forbidden directory %s", rel)
		}
		if !entry.IsDir() {
			switch strings.ToLower(filepath.Ext(path)) {
			case ".go", ".node", ".map":
				t.Errorf("forbidden packaging artifact %s", rel)
			}
			if strings.HasPrefix(rel, "staging/") && filepath.Base(rel) != ".gitignore" {
				t.Errorf("staging binary is not allowed: %s", rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tracked := exec.Command("git", "ls-files", "-z", "--", "packaging/desktop")
	tracked.Dir = root
	out, err := tracked.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range bytes.Split(out, []byte{0}) {
		if len(item) == 0 {
			continue
		}
		rel := string(item)
		slash := filepath.ToSlash(rel)
		base := filepath.Base(slash)
		if base == "node_modules" || strings.Contains(slash, "/node_modules/") || strings.Contains(slash, "/dist/") || strings.Contains(slash, "/release/") || strings.HasPrefix(slash, "packaging/desktop/dist/") || strings.HasPrefix(slash, "packaging/desktop/node_modules/") || strings.HasPrefix(slash, "packaging/desktop/release/") {
			t.Errorf("git tracks a forbidden desktop path %s", slash)
		}
		switch strings.ToLower(filepath.Ext(slash)) {
		case ".go", ".node", ".map":
			t.Errorf("git tracks a forbidden desktop artifact %s", slash)
		}
		info, statErr := os.Lstat(filepath.Join(root, rel))
		if statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("git tracks a desktop symlink %s", slash)
		}
	}

	pkgRaw, err := os.ReadFile(filepath.Join(desk, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(pkgRaw, &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["dependencies"]) != "{}" {
		t.Fatalf("dependencies = %s", raw["dependencies"])
	}
	for _, key := range []string{"optionalDependencies", "peerDependencies", "bundledDependencies"} {
		if len(raw[key]) > 0 && string(raw[key]) != "{}" && string(raw[key]) != "null" {
			t.Errorf("dependency bypass %s", key)
		}
	}
	var pkg struct {
		Type            string            `json:"type"`
		Main            string            `json:"main"`
		Scripts         map[string]string `json:"scripts"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(pkgRaw, &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg.Type != "commonjs" {
		t.Fatalf("type = %s", pkg.Type)
	}
	if pkg.Main != "dist/main/index.js" {
		t.Fatalf("main = %s", pkg.Main)
	}
	wantScripts := map[string]string{
		"typecheck": "tsc -p tsconfig.main.json --noEmit && tsc -p tsconfig.preload.json --noEmit && tsc -p tsconfig.contracts.json --noEmit",
		"build":     "node scripts/build-desktop.js",
		"test":      "node scripts/run-desktop-tests.js",
		"ci":        "npm run typecheck && npm run build && npm test",
	}
	if len(pkg.Scripts) != len(wantScripts) {
		t.Fatalf("script count = %d", len(pkg.Scripts))
	}
	for name, want := range wantScripts {
		if pkg.Scripts[name] != want {
			t.Errorf("script %s = %q", name, pkg.Scripts[name])
		}
	}
	wantDev := map[string]string{
		"electron":    "45.8.2",
		"typescript":  "7.1.2",
		"@types/node": "24.19.5",
	}
	if len(pkg.DevDependencies) != len(wantDev) {
		t.Fatalf("devDependencies = %#v", pkg.DevDependencies)
	}
	for name, want := range wantDev {
		if pkg.DevDependencies[name] != want {
			t.Errorf("devDependency %s = %q", name, pkg.DevDependencies[name])
		}
		lower := strings.ToLower(name)
		for _, banned := range []string{"sqlite", "pty", "keytar", "node-gyp", "gyp"} {
			if strings.Contains(lower, banned) {
				t.Errorf("native dependency %s", name)
			}
		}
	}
	lockRaw, err := os.ReadFile(filepath.Join(desk, "package-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		LockfileVersion int `json:"lockfileVersion"`
		Packages        map[string]struct {
			Version string `json:"version"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(lockRaw, &lock); err != nil {
		t.Fatal(err)
	}
	if lock.LockfileVersion != 3 {
		t.Fatalf("lockfileVersion = %d", lock.LockfileVersion)
	}
	for name, want := range wantDev {
		got := lock.Packages["node_modules/"+name].Version
		if got != want {
			t.Errorf("lock %s = %q", name, got)
		}
	}

	buildRaw, err := os.ReadFile(filepath.Join(desk, "scripts", "build-desktop.js"))
	if err != nil {
		t.Fatal(err)
	}
	buildText := string(buildRaw)
	for _, needle := range []string{"assert-preload.js", "check-no-escape-hatches.js", "run-negative-gates.js", "node_modules/.bin/tsc"} {
		if !strings.Contains(buildText, needle) {
			t.Errorf("build-desktop.js missing %s", needle)
		}
	}
	if strings.Contains(buildText, "npx") {
		t.Errorf("build-desktop.js invokes npx")
	}

	checkConfig := func(name string, want map[string]string) {
		t.Helper()
		raw, readErr := os.ReadFile(filepath.Join(desk, name))
		if readErr != nil {
			t.Fatal(readErr)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(name, err)
		}
		options, _ := doc["compilerOptions"].(map[string]any)
		for key, wantValue := range want {
			got, ok := options[key]
			if !ok {
				t.Errorf("%s missing %s", name, key)
				continue
			}
			encoded, _ := json.Marshal(got)
			if string(encoded) != wantValue {
				t.Errorf("%s %s = %s", name, key, encoded)
			}
		}
	}
	checkConfig("tsconfig.base.json", map[string]string{
		"target": "\"ES2024\"", "strict": "true", "noUncheckedIndexedAccess": "true",
		"exactOptionalPropertyTypes": "true", "noImplicitReturns": "true", "noImplicitOverride": "true",
		"noFallthroughCasesInSwitch": "true", "isolatedModules": "true", "erasableSyntaxOnly": "true",
		"noEmitOnError": "true", "skipLibCheck": "true", "sourceMap": "false", "inlineSourceMap": "false",
		"declaration": "false",
	})
	checkConfig("tsconfig.main.json", map[string]string{
		"rootDir": "\"src/main\"", "outDir": "\"dist/main\"", "module": "\"NodeNext\"",
		"moduleResolution": "\"NodeNext\"", "verbatimModuleSyntax": "false",
	})
	checkConfig("tsconfig.preload.json", map[string]string{
		"rootDir": "\"src/preload\"", "outDir": "\"dist/preload\"", "module": "\"ESNext\"",
		"moduleResolution": "\"Bundler\"", "moduleDetection": "\"auto\"", "verbatimModuleSyntax": "true",
		"types": "[]",
	})
	checkConfig("tsconfig.main.json", map[string]string{
		"types": "[\"node\"]",
	})
	checkConfig("tsconfig.contracts.json", map[string]string{
		"noEmit": "true", "skipLibCheck": "false",
	})
	for _, name := range []string{"tsconfig.main.json", "tsconfig.preload.json", "tsconfig.contracts.json"} {
		raw, readErr := os.ReadFile(filepath.Join(desk, name))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !bytes.Contains(raw, []byte(`"./tsconfig.base.json"`)) {
			t.Errorf("%s does not extend the base config", name)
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
	if allow.Scheme != "https" || len(allow.Hosts) != 4 {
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
	builderText := string(builder)
	for _, needle := range []string{
		"asarIntegrityDigest: true", "hardenedRuntime: true", "perMachine: false", "/opt/tongtou-matrix/",
		"extraResources:", "staging/tongtou", "afterPack: scripts/after-pack.js", "afterInstall: linux/deb-postinst",
		"dist/main/index.js", "dist/preload/index.js", "dist/allowlist.json",
		"\"!src/**\"", "\"!**/*.ts\"", "\"!**/*.d.ts\"", "\"!**/*.map\"", "\"!test/**\"", "\"!scripts/**\"", "\"!fuses.json\"", "\"!node_modules/**\"",
	} {
		if !strings.Contains(builderText, needle) {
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
