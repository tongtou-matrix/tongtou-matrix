package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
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

func TestGitOneShotAllowlistAndDiffOptions(t *testing.T) {
	for _, args := range [][]string{
		{"rm", "-f", "--", "foo"}, {"checkout", "HEAD", "--", "foo"},
	} {
		got, err := gitOptions(nil, args)
		if err != nil || len(got) < len(args) || !slices.Equal(got[len(got)-len(args):], args) {
			t.Errorf("expected exact revert argv %v, got %v: %v", args, got, err)
		}
	}
	for _, args := range [][]string{
		nil, {"commit"}, {"checkout"}, {"apply"}, {"custom-alias"}, {"reset"}, {"push"},
		{"checkout", "-b", "foo"}, {"checkout", "--detach", "HEAD"},
		{"checkout", "HEAD", "foo"}, {"checkout", "HEAD", "--", "foo", "bar"},
		{"checkout", "HEAD", "--", ""}, {"checkout", "HEAD", "--", "-foo"},
		{"rm", "-rf", "--", "foo"}, {"rm", "-f", "foo"}, {"rm", "-f", "--", "foo", "bar"},
		{"rm", "-f", "--", ""}, {"rm", "-f", "--", "-foo"},
		{"symbolic-ref", "HEAD", "refs/heads/other"}, {"cat-file", "--textconv", "HEAD:file"},
		{"diff", "--ext-diff"}, {"show", "--textconv"}, {"log", "--output=result"},
	} {
		if _, err := gitOptions(nil, args); err == nil || err.Error() != "git_command_forbidden" {
			t.Errorf("expected git_command_forbidden for %v, got %v", args, err)
		}
	}
	for _, sub := range []string{"diff", "show", "log"} {
		args := []string{sub, "HEAD", "--", "--textconv"}
		got, err := gitOptions(nil, args)
		idx := slices.Index(got, sub)
		if err != nil || idx < 0 || !slices.Equal(got[idx:], []string{sub, "--no-ext-diff", "--no-textconv", "HEAD", "--", "--textconv"}) {
			t.Fatalf("incorrect argv for %s: %v %v", sub, got, err)
		}
	}
}

func TestGitOneShotPlainDiff(t *testing.T) {
	dir := hunkTestRepo(t, "before\n")
	hunkTestWrite(t, dir, "notes.txt", "after\n")
	hunkTestWrite(t, dir, ".gitattributes", "notes.txt diff=notes\n")
	hunkTestGit(t, dir, "config", "diff.external", "missing-external-driver")
	hunkTestGit(t, dir, "config", "diff.notes.textconv", "missing-text-converter")
	for _, args := range [][]string{{"diff"}, {"show", "HEAD"}, {"log", "-1", "-p"}} {
		out, err := gitOneShot(t.Context(), dir, nil, args...)
		if err != nil || !strings.Contains(string(out), "before") {
			t.Fatalf("expected built-in diff for %s: %v", args[0], err)
		}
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
