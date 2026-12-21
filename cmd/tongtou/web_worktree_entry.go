package main

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// This is the last check before Run. Never invoke Git to validate the pin
// here: even probing Git would execute a subprocess on a rejected request.
func (p *wtPin) mutationOK(dir string, args []string) bool {
	common := filepath.Join(dir, ".git")
	root := managedRoot(dir)
	if dir != p.main.Path || p.files[dir] == nil || p.files[common] == nil || p.files[root] == nil {
		return false
	}
	switch {
	case len(args) == 7 && slices.Equal(args[:3], []string{"worktree", "add", "-b"}):
		target := p.prepared
		return managedTarget(dir, target) && args[3] == "tongtou/"+filepath.Base(target) &&
			args[4] == "--" && args[5] == target && wtOID.MatchString(args[6]) &&
			p.stable() && wtLeafAbsent(p.files[root], filepath.Base(target))
	case slices.Equal(args, []string{"worktree", "remove", "--", p.tree.Path}):
		return p.pinnedTarget() && p.stable()
	case slices.Equal(args, []string{"update-ref", "--no-deref", "-d", "refs/heads/" + p.tree.Branch, p.tree.Head}):
		return p.pinnedTarget() && p.tree.Branch != p.main.Branch &&
			p.parentsStable() && matchesHead(common, p.main) &&
			matchesBranch(common, p.tree) && p.parentsStable() &&
			wtLeafAbsent(p.files[root], filepath.Base(p.tree.Path))
	}
	return false
}

func (p *wtPin) pinnedTarget() bool {
	return !p.tree.Main && managedTarget(p.main.Path, p.tree.Path) &&
		p.tree.Branch == "tongtou/"+filepath.Base(p.tree.Path) && p.files[p.tree.Path] != nil
}

func matchesHead(common string, main worktreeInfo) bool {
	data, err := readEvidenceInput(filepath.Join(common, "HEAD"), "", 4096)
	return err == nil && strings.TrimSuffix(string(data), "\n") == "ref: refs/heads/"+main.Branch &&
		matchesBranch(common, main)
}

// Loose refs take precedence. Only a missing ref permits looking in
// packed-refs. Reject unsupported storage formats and ambiguous entries.
func matchesBranch(common string, tree worktreeInfo) bool {
	ref := "refs/heads/" + tree.Branch
	path := filepath.Join(common, ref)
	if !wtOID.MatchString(tree.Head) || !filepath.IsLocal(tree.Branch) || filepath.ToSlash(filepath.Clean(ref)) != ref {
		return false
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		data, err := readEvidenceInput(path, "", 128)
		return err == nil && strings.TrimSuffix(string(data), "\n") == tree.Head
	}
	f, err := wtOpen(filepath.Join(common, "packed-refs"), false)
	if err != nil {
		return false
	}
	defer f.Close()
	const limit = 16 << 20
	input := &io.LimitedReader{R: f, N: limit + 1}
	scanner := bufio.NewScanner(input)
	found := false
	for scanner.Scan() {
		oid, name, ok := strings.Cut(scanner.Text(), " ")
		if ok && name == ref {
			if found || oid != tree.Head {
				return false
			}
			found = true
		}
	}
	return found && scanner.Err() == nil && input.N > 0 && absentWorktree(path)
}
