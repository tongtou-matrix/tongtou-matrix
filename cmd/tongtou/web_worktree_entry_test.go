//go:build unix

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mutationFixture(t *testing.T, op string) (*wtPin, []string) {
	t.Helper()
	f := newWTFixture(t)
	dir := f.repo
	if op != "add" {
		dir = f.create(t, "leaf")
	}
	p, err := f.app.studio.pinWorkspace(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	if op == "add" {
		target := filepath.Join(f.root, "leaf")
		if !p.prepare(target) {
			t.Fatal("prepare")
		}
		return p, []string{"worktree", "add", "-b", "tongtou/leaf", "--", target, p.main.Head}
	}
	if op == "remove" {
		return p, []string{"worktree", "remove", "--", dir}
	}
	hunkTestGit(t, f.repo, "worktree", "remove", "--", dir)
	if op == "packed" {
		hunkTestGit(t, f.repo, "pack-refs", "--all")
	}
	return p, []string{"update-ref", "--no-deref", "-d", "refs/heads/" + p.tree.Branch, p.tree.Head}
}

func swapMutationInput(t *testing.T, p *wtPin, which string) {
	t.Helper()
	common := filepath.Join(p.main.Path, ".git")
	switch which {
	case "leaf":
		if err := os.Symlink(p.prepared+".missing", p.prepared); err != nil {
			t.Fatal(err)
		}
	case "head", "base", "tip":
		name := map[string]string{"head": "HEAD", "base": "refs/heads/trunk", "tip": "refs/heads/tongtou/leaf"}[which]
		// pack-refs can prune the now-empty loose ref directory.
		if err := os.MkdirAll(filepath.Dir(filepath.Join(common, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(common, name), []byte(strings.Repeat("a", 40)+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	default:
		name := map[string]string{"root": managedRoot(p.main.Path), "main": p.main.Path, "common": common, "target": p.tree.Path, "metadata": filepath.Join(p.tree.Path, ".git")}[which]
		if err := os.Rename(name, name+".saved"); err != nil {
			t.Fatal(err)
		}
		if which == "metadata" {
			data, err := os.ReadFile(name + ".saved")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, data, 0600); err != nil {
				t.Fatal(err)
			}
		} else if which == "target" {
			if err := os.Symlink(name+".saved", name); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGitOneShotMutationEntry(t *testing.T) {
	for _, tc := range []struct{ op, change string }{
		{"add", "leaf"}, {"add", "root"}, {"add", "main"},
		{"remove", "target"}, {"remove", "metadata"}, {"remove", "common"},
		{"update-ref", "common"}, {"update-ref", "main"}, {"update-ref", "head"},
		{"update-ref", "base"}, {"update-ref", "tip"}, {"packed", "tip"},
	} {
		t.Run(tc.op+"/"+tc.change, func(t *testing.T) {
			p, args := mutationFixture(t, tc.op)
			bin := briefTestDir(t)
			fake := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$0.calls\"\n"
			git := filepath.Join(bin, "git")
			log := git + ".calls"
			if err := os.WriteFile(git, []byte(fake), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			// A good pin must reach the fake Git, and an unpinned one must not.
			if err := p.runMutation(t.Context(), args...); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(log)
			if err != nil || !strings.Contains(string(data), strings.Join(args, " ")) {
				t.Fatal("missing control invocation", err)
			}
			if err := os.Truncate(log, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := worktreeGit(t.Context(), p.main.Path, args...); !errors.Is(err, errWTChanged) {
				t.Fatal("unpinned mutation", err)
			}
			swapMutationInput(t, p, tc.change)
			if err := p.runMutation(t.Context(), args...); !errors.Is(err, errWTChanged) {
				t.Fatal("replacement accepted", err)
			}
			if data, err := os.ReadFile(log); err != nil || len(data) != 0 {
				t.Fatalf("unexpected Git execution: %q %v", data, err)
			}
		})
	}
}
