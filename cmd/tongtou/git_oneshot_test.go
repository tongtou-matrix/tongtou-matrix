package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Keep the subprocess boundary singular, including platform-specific files.
func TestGitOneShotProductionCalls(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			ast.Inspect(decl, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				v, _ := strconv.Unquote(lit.Value)
				if v == "git" || v == "git.exe" {
					calls++
					if file != "git_oneshot.go" || fn == nil || fn.Name.Name != "gitOneShotTo" {
						t.Errorf("direct git at %v", fset.Position(lit.Pos()))
					}
				}
				return true
			})
		}
	}
	if calls != 1 {
		t.Fatalf("got %d Git boundaries", calls)
	}
}

func TestGitOneShot(t *testing.T) {
	dir := briefTestDir(t)
	for _, k := range []string{"GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0", "GIT_CONFIG_GLOBAL", "GIT_DIR", "GIT_WORK_TREE"} {
		t.Setenv(k, "bad")
	}
	raw, err := gitOneShot(t.Context(), dir, nil, "--global")
	if err == nil || raw != nil {
		t.Fatal("allowed options as command")
	}
	for _, args := range [][]string{{"config", "--global", "a.b", "x"}, {"config", "--local", "a.b", "x"}, {"stash", "pop"}, {"clean", "-df"}} {
		if _, err := gitOneShot(t.Context(), dir, nil, args...); err == nil {
			t.Fatal(args)
		}
	}
	if _, err := gitOneShot(t.Context(), dir, []string{"user.name=x"}, "status"); err == nil {
		t.Fatal("unexpected config key")
	}
	fake := "#!/bin/sh\nprintf '%s\\n' \"$@\"\nenv\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	raw, err = worktreeGitBytes(t.Context(), dir, "status", "-z")
	got := string(raw)
	if err != nil || strings.Count(got, "-c\nmaintenance.auto=false\n") != 1 || strings.Contains(got, "GIT_CONFIG_") || strings.Contains(got, "GIT_DIR=") ||
		!strings.Contains(got, "GIT_NO_LAZY_FETCH=1") || !strings.Contains(got, "GIT_TERMINAL_PROMPT=0") {
		t.Fatal("unexpected Git argv or environment", err)
	}
}
