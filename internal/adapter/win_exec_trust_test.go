package adapter

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testPolicy(root string) *searchPolicy {
	return &searchPolicy{deadline: time.Now().Add(5 * time.Second), allowed: func(dir string) bool { return beneath(dir, root) }, resolve: filepath.EvalSymlinks, trusted: func(string) bool { return true }}
}

func TestWinExecContinueAndFingerprint(t *testing.T) {
	root := winTestDir(t)
	old := writeWinTest(t, root, "old/grok.cmd", []byte("unknown"))
	path := writeWinTest(t, root, "new/grok.exe", winTestImage(t))
	p := testPolicy(root)
	if got := p.scan([]string{old}); got.Reason != "source_unknown" {
		t.Fatal(got.Reason)
	}
	writeWinTest(t, root, "old/grok.cmd", []byte(`@"%~dp0\node.exe" "%~dp0\node_modules\other\bin.js" %*`))
	writeWinTest(t, root, "old/node_modules/other/package.json", []byte(`{"name":"other","bin":{"grok":"bin.js"}}`))
	if got := p.scan([]string{old}); got.Reason != "other_grok_package" {
		t.Fatal(got.Reason)
	}
	a := p.scan([]string{old, path, path})
	if a.cli.Path != path || a.Eligible() || a.Fingerprint == "" {
		t.Fatal(a.Reason)
	}
	writeWinTest(t, root, "new/grok.exe", append(winTestImage(t), 0))
	if b := p.scan([]string{path}); b.Fingerprint == a.Fingerprint {
		t.Fatal("stale image")
	}
	p.deadline = time.Now()
	if p.scan([]string{path}).Reason != "incomplete" {
		t.Fatal("deadline")
	}
}
func TestWinExecNodePolicy(t *testing.T) {
	root := winTestDir(t)
	p := testPolicy(root)
	npm := filepath.Join(root, "npm")
	shim := writeWinTest(t, npm, "codex.cmd", []byte(codexWrapper))
	writeWinTest(t, npm, codexDir+"package.json", []byte(codexManifest))
	writeWinTest(t, npm, codexDir+"bin/codex.js", []byte("first"))
	for _, tc := range []struct {
		rel                 string
		fixed, record, auto bool
	}{
		{"Program Files/nodejs", true, true, true}, {"Program Files/nodejs", true, false, false}, {"nodejs", false, true, false}, {"nvm/v22", false, true, false}, {"scoop/apps/nodejs/22", false, false, false}, {"npm", false, true, true},
	} {
		dir := filepath.Join(root, tc.rel)
		writeWinTest(t, dir, "node.exe", winTestImage(t))
		p.controlled = nil
		p.registered = ""
		if tc.fixed {
			p.controlled = []string{dir}
		}
		if tc.record {
			p.registered = dir
		}
		p.nodeDirs = []string{dir}
		c, e := resolveWindowsCLI(shim, scanOnly)
		if e != nil {
			t.Fatal(e)
		}
		hits, issue := p.interpreters(c)
		if len(hits) != 1 || hits[0].Eligible() != tc.auto {
			t.Fatalf("%s %s %+v", tc.rel, issue, hits)
		}
	}
	if !proxyRoot(filepath.Join(root, "Volta", "bin")) {
		t.Fatal("proxy")
	}
	if err := os.WriteFile(filepath.Join(npm, "node.exe"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	p.nodeDirs = []string{filepath.Join(root, "Program Files", "nodejs")}
	if p.scan([]string{shim}).Reason != "node_missing" {
		t.Fatal("bypassed broken same-root runtime")
	}
}
func TestWinExecCandidatePolicy(t *testing.T) {
	root := winTestDir(t)
	t.Setenv("USERPROFILE", root)
	t.Setenv("GROK_BIN_DIR", "relative")
	paths, ok := cliCandidates("grok", []string{"", ".", root})
	if !ok || len(paths) != 4 || paths[0] != filepath.Join(root, ".grok", "bin", "grok.exe") {
		t.Fatal(paths)
	}
	if _, ok = cliCandidates("other", []string{root}); ok {
		t.Fatal("unknown")
	}
	p := testPolicy(root)
	p.resolve = func(string) (string, error) { t.Fatal("probed denied location"); return "", nil }
	if _, e := p.candidate(filepath.Dir(root)); e == nil {
		t.Fatal("pre-check")
	}
	p.resolve = func(string) (string, error) { return filepath.Dir(root), nil }
	if _, e := p.candidate(root); e == nil {
		t.Fatal("post-check")
	}
}
