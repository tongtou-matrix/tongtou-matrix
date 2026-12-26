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
		if entry.IsDir() && (name == "node_modules" || name == "dist" || name == "release" || name == ".npm" || name == ".cache") {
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
	tracked := exec.Command("git", "ls-files", "-s", "-z", "--", "packaging/desktop")
	tracked.Dir = root
	out, err := tracked.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range bytes.Split(out, []byte{0}) {
		if len(item) == 0 {
			continue
		}
		mode, rel, splitOK := splitIndexRecord(item)
		if !splitOK {
			t.Fatalf("unparsed index record %q", item)
		}
		slash := filepath.ToSlash(rel)
		if reason := indexProblem(mode, slash); reason != "" {
			t.Errorf("git index %s: %s", reason, slash)
		}
		if strings.Contains(slash, "/node_modules/") || strings.Contains(slash, "/dist/") || strings.Contains(slash, "/release/") || strings.HasPrefix(slash, "packaging/desktop/dist/") || strings.HasPrefix(slash, "packaging/desktop/node_modules/") || strings.HasPrefix(slash, "packaging/desktop/release/") {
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
		Engines         map[string]string `json:"engines"`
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
	if len(pkg.Engines) != 2 || pkg.Engines["node"] != "24.14.1" || pkg.Engines["npm"] != "11.11.0" {
		t.Fatalf("engines = %#v", pkg.Engines)
	}
	wantScripts := map[string]string{
		"typecheck":    "tsc -p tsconfig.main.json --noEmit && tsc -p tsconfig.preload.json --noEmit && tsc -p tsconfig.contracts.json --noEmit",
		"build":        "node scripts/build-desktop.js",
		"test":         "node scripts/run-desktop-tests.js",
		"verify:fuses": "node scripts/verify-fuses.js",
		"ci":           "npm run typecheck && npm run build && npm test && npm run verify:fuses -- --ci",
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
		"@electron/asar":  "4.3.4",
		"@electron/fuses": "2.1.3",
		"electron":        "45.8.2",
		"typescript":      "7.1.2",
		"@types/node":     "24.19.5",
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
			Version         string            `json:"version"`
			DevDependencies map[string]string `json:"devDependencies"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(lockRaw, &lock); err != nil {
		t.Fatal(err)
	}
	if lock.LockfileVersion != 3 {
		t.Fatalf("lockfileVersion = %d", lock.LockfileVersion)
	}
	rootPkg := lock.Packages[""]
	if len(rootPkg.DevDependencies) != len(wantDev) {
		t.Fatalf("lock root devDependencies = %#v", rootPkg.DevDependencies)
	}
	for name, want := range wantDev {
		if rootPkg.DevDependencies[name] != want {
			t.Errorf("lock root %s = %q", name, rootPkg.DevDependencies[name])
		}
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
	for _, needle := range []string{"assert-preload.js", "check-no-escape-hatches.js", "run-negative-gates.js", "path.join(root, 'node_modules', 'typescript', 'bin', 'tsc')", "process.execPath", "npm_execpath"} {
		if !strings.Contains(buildText, needle) {
			t.Errorf("build-desktop.js missing %s", needle)
		}
	}
	if strings.Contains(buildText, "npx") || strings.Contains(buildText, "node_modules/.bin/tsc") || strings.Contains(buildText, "npm.cmd") {
		t.Errorf("build-desktop.js invokes a non-portable toolchain")
	}
	negRaw, err := os.ReadFile(filepath.Join(desk, "scripts", "run-negative-gates.js"))
	if err != nil {
		t.Fatal(err)
	}
	negText := string(negRaw)
	for _, needle := range []string{"extends:", "compilerOptions: { noEmit: true }", "include: []", "fs.mkdtempSync", "fs.rmSync(gateDir, { recursive: true, force: true })", "path.join(root, 'node_modules', 'typescript', 'bin', 'tsc')", "process.execPath"} {
		if !strings.Contains(negText, needle) {
			t.Errorf("run-negative-gates.js missing %s", needle)
		}
	}
	if strings.Contains(negText, "typeRoots") || strings.Contains(negText, ".bin/tsc") || strings.Contains(negText, "npx") || strings.Contains(negText, "new Set") {
		t.Errorf("run-negative-gates.js carries a parallel compiler, a deduped diagnostic set, or a non-portable tsc")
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
	checkProjectInputs(t, desk, "tsconfig.base.json", "", nil, nil)
	checkProjectInputs(t, desk, "tsconfig.main.json", "./tsconfig.base.json", []string{"src/main/**/*.ts", "src/shared/**/*.d.ts"}, nil)
	checkProjectInputs(t, desk, "tsconfig.preload.json", "./tsconfig.base.json", nil, []string{"src/preload/index.ts"})
	checkProjectInputs(t, desk, "tsconfig.contracts.json", "./tsconfig.base.json", []string{"src/main/**/*.ts", "src/shared/**/*.d.ts", "src/contracts/**/*.ts"}, nil)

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
		"LoadBrowserProcessSpecificV8Snapshot":  "off",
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
	wantHosts := []string{"tongtoumatrix.com", "www.tongtoumatrix.com", "github.com", "gitee.com"}
	if allow.Scheme != "https" || diffList(allow.Hosts, wantHosts) != "" || !hostSetEqual(allow.Hosts, wantHosts) {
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
	if diffList(allow.Hosts, []string{"tongtoumatrix.com", "www.tongtoumatrix.com", "github.com"}) == "" {
		t.Fatal("short host set was accepted")
	}

	builder, err := os.ReadFile(filepath.Join(desk, "electron-builder.yml"))
	if err != nil {
		t.Fatal(err)
	}
	builderText := normalizeYAML(string(builder))
	for _, needle := range []string{
		"disableAsarIntegrity: false", "hardenedRuntime: true", "perMachine: false",
		"extraResources:", "staging/tongtou", "staging/tongtou.exe", "afterPack: scripts/after-pack.js", "afterInstall: linux/deb-postinst",
	} {
		if !strings.Contains(builderText, needle) {
			t.Errorf("electron-builder.yml missing %s", needle)
		}
	}
	files := yamlList(builderText, "files")
	if diff := diffList(files, desktopFiles()); diff != "" {
		t.Fatalf("builder files whitelist drift: %s", diff)
	}
	shortYAML := mustReplaceYAML(t, builderText, "  - dist/main/index.js\n", "")
	if diffList(yamlList(shortYAML, "files"), desktopFiles()) == "" {
		t.Fatal("yaml missing the main module was accepted")
	}
	extraYAML := mustReplaceYAML(t, builderText, "  - package.json\n", "  - package.json\n  # still listed\n  - dist/main/extra.js\n")
	if diffList(yamlList(extraYAML, "files"), desktopFiles()) == "" || !containsItem(yamlList(extraYAML, "files"), "dist/main/extra.js") {
		t.Fatal("yaml extra file after a comment was accepted")
	}
	hashYAML := mustReplaceYAML(t, builderText, "  - dist/main/index.js\n", "  - dist/main/index.js#alt\n")
	hashFiles := yamlList(hashYAML, "files")
	if containsItem(hashFiles, "dist/main/index.js") || !containsItem(hashFiles, "dist/main/index.js#alt") || diffList(hashFiles, desktopFiles()) == "" {
		t.Fatalf("hash suffix was treated as a comment: %#v", hashFiles)
	}
	crlfShort := mustReplaceYAML(t, strings.ReplaceAll(builderText, "\n", "\r\n"), "  - dist/main/index.js\n", "")
	if strings.Contains(crlfShort, "\r") || diffList(yamlList(crlfShort, "files"), desktopFiles()) == "" {
		t.Fatal("crlf yaml missing the main module was accepted")
	}
	if diff := diffList(yamlList(builderText, "target"), []string{"nsis"}); diff != "" {
		t.Fatalf("win target = %s", diff)
	}
	linuxTargets := sectionList(builderText, "linux", "target")
	if diff := diffList(linuxTargets, []string{"deb", "AppImage"}); diff != "" {
		t.Fatalf("linux targets = %s", diff)
	}
	if yamlScalar(builderText, "executableName") != "tongtou-matrix" {
		t.Fatalf("executableName = %q", yamlScalar(builderText, "executableName"))
	}
	linuxConfig, err := os.ReadFile(filepath.Join(desk, "linux", "electron-builder.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if yamlScalar(string(linuxConfig), "extends") != "./electron-builder.yml" ||
		yamlScalar(string(linuxConfig), "productName") != "tongtou-matrix" ||
		yamlScalar(builderText, "packageName") != "tongtou-matrix" || yamlScalar(builderText, "afterInstall") != "linux/deb-postinst" {
		t.Fatal("deb mapping drifted")
	}
	for _, line := range strings.Split(builderText, "\n") {
		if lineIndent(line) == 0 && strings.TrimSpace(line) == "extraResources:" {
			t.Fatal("top-level extraResources")
		}
	}
	macResources := sectionExtraResources(builderText, "mac")
	linuxResources := sectionExtraResources(builderText, "linux")
	winResources := sectionExtraResources(builderText, "win")
	if len(macResources) != 1 || macResources[0].From != "staging/tongtou" || macResources[0].To != "tongtou" {
		t.Fatalf("mac sidecar = %#v", macResources)
	}
	if len(linuxResources) != 2 || linuxResources[0].From != "staging/tongtou" || linuxResources[0].To != "tongtou" || linuxResources[1].From != "linux/tongtou-matrix-deb.apparmor" || linuxResources[1].To != "apparmor/tongtou-matrix-deb" {
		t.Fatalf("linux sidecar = %#v", linuxResources)
	}
	if len(winResources) != 1 || winResources[0].From != "staging/tongtou.exe" || winResources[0].To != "tongtou.exe" {
		t.Fatalf("win sidecar = %#v", winResources)
	}
	stringYAML := mustReplaceYAML(t, builderText, "extraResources:\n", "extraResources:\n    - linux/plain-sidecar\n")
	stringResources := extraResourceList(stringYAML)
	if !containsResourcePath(stringResources, "linux/plain-sidecar") {
		t.Fatalf("string extraResource was dropped: %#v", stringResources)
	}
	ignore, err := os.ReadFile(filepath.Join(desk, "staging", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if string(ignore) != "tongtou\n" && string(ignore) != "tongtou" {
		t.Fatalf("staging gitignore = %q", ignore)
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
