package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var errWTChanged = errors.New("worktree_identity_changed")
var wtOID = regexp.MustCompile("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")

type wtPin struct {
	main, tree worktreeInfo
	prepared   string
	files      map[string]*os.File
	links      map[string]string
}

func (p *wtPin) close() {
	for _, f := range p.files {
		f.Close()
	}
}

func (p *wtPin) hold(path string, dir bool) bool {
	if p.files[path] != nil {
		return true
	}
	f, err := wtOpen(path, dir)
	if err != nil {
		return false
	}
	p.files[path] = f
	return wtOwned(f, 0)
}

func (p *wtPin) link(path, prefix, want string) bool {
	if _, ok := p.links[path]; ok {
		return true
	}
	if !p.hold(path, false) {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(p.files[path], 4097))
	if err != nil || len(data) > 4096 {
		return false
	}
	value, ok := strings.CutPrefix(strings.TrimSuffix(string(data), "\n"), prefix)
	if !ok || value == "" || strings.ContainsAny(value, "\n\r\x00") {
		return false
	}
	p.links[path] = string(data)
	if !filepath.IsAbs(value) {
		value = filepath.Join(filepath.Dir(path), value)
	}
	return value == want
}

func (p *wtPin) stable() bool { return p.checkFiles(false) }

// After Git unregisters a checkout only its parents and the common directory remain.
func (p *wtPin) parentsStable() bool { return p.checkFiles(true) }

func (p *wtPin) checkFiles(parentsOnly bool) bool {
	for path, f := range p.files {
		if parentsOnly && (withinDir(path, p.tree.Path) || withinDir(path, filepath.Join(p.main.Path, ".git", "worktrees"))) {
			continue
		}
		info, err := f.Stat()
		if err != nil {
			return false
		}
		next, err := wtOpen(path, info.IsDir())
		if err != nil {
			return false
		}
		current, err := next.Stat()
		ok := err == nil && os.SameFile(info, current) && wtOwned(next, 0)
		if _, known := p.links[path]; ok && known {
			data, err := io.ReadAll(io.LimitReader(next, 4097))
			ok = err == nil && string(data) == p.links[path]
		}
		next.Close()
		if !ok {
			return false
		}
	}
	return true
}

func sameTip(a, b worktreeInfo) bool {
	return a.Path == b.Path && a.Head == b.Head && a.Branch == b.Branch && a.Main == b.Main
}

// Compare Git's view with both the porcelain registration and the full ref.
// Include the main checkout so advancing the merge base invalidates the pin.
func (p *wtPin) verifyTip(ctx context.Context, tree worktreeInfo) bool {
	dir := tree.Path
	common := filepath.Join(p.main.Path, ".git")
	if tree.Branch == "" || !wtOID.MatchString(tree.Head) || !p.hold(dir, true) {
		return false
	}
	ref := "refs/heads/" + tree.Branch
	branch, err := worktreeGit(ctx, dir, "symbolic-ref", "-q", "HEAD")
	if err != nil || branch != ref {
		return false
	}
	raw, err := worktreeGit(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--absolute-git-dir", "HEAD^{commit}", ref)
	fields := strings.Split(raw, "\n")
	if err != nil || len(fields) != 5 || fields[0] != dir || fields[1] != common || fields[3] != tree.Head || fields[4] != tree.Head {
		return false
	}
	if tree.Main {
		return fields[2] == common
	}
	admin := fields[2]
	return filepath.Dir(admin) == filepath.Join(common, "worktrees") && p.hold(admin, true) &&
		p.link(filepath.Join(dir, ".git"), "gitdir: ", admin) &&
		p.link(filepath.Join(admin, "gitdir"), "", filepath.Join(dir, ".git")) &&
		p.link(filepath.Join(admin, "commondir"), "", common)
}

func managedTarget(main, path string) bool {
	return filepath.Dir(path) == managedRoot(main) && validWorktreeName(filepath.Base(path)) && !withinDir(path, main)
}

func (p *wtPin) verify(ctx context.Context) bool {
	if !p.stable() {
		return false
	}
	raw, err := worktreeGit(ctx, p.main.Path, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return false
	}
	trees, err := parseWorktreeList(raw, p.tree.Path)
	if err != nil || len(trees) == 0 || !sameTip(trees[0], p.main) || !p.verifyTip(ctx, p.main) {
		return false
	}
	if p.tree.Main {
		return sameTip(p.tree, p.main) && p.stable()
	}
	found := false
	for _, t := range trees {
		if t.Path == p.tree.Path {
			if found || !t.Managed || t.Protected || !sameTip(t, p.tree) {
				return false
			}
			found = true
		} else if t.Branch == p.tree.Branch || withinDir(t.Path, p.tree.Path) || withinDir(p.tree.Path, t.Path) {
			return false
		}
	}
	return found && p.verifyTip(ctx, p.tree) && p.stable()
}

func (s *studioState) pinCheckout(ctx context.Context, main, tree worktreeInfo) (*wtPin, error) {
	p := &wtPin{main: main, tree: tree, files: make(map[string]*os.File), links: make(map[string]string)}
	ok := main.Main && !isForbiddenBrowsePath(main.Path, s.stateDir) && !isForbiddenBrowsePath(tree.Path, s.stateDir) &&
		!withinDir(s.stateDir, tree.Path) && p.hold(main.Path, true) && p.hold(filepath.Join(main.Path, ".git"), true)
	if ok && !tree.Main {
		root := managedRoot(main.Path)
		ok = managedTarget(main.Path, tree.Path) && tree.Branch == "tongtou/"+filepath.Base(tree.Path) &&
			p.hold(filepath.Dir(root), true) && p.hold(root, true) && p.hold(tree.Path, true) && p.hold(filepath.Join(tree.Path, ".git"), false)
	}
	if !ok || !p.verify(ctx) {
		p.close()
		return nil, errWTChanged
	}
	return p, nil
}

func (p *wtPin) lock() bool {
	return wtLockCommon(p.files[filepath.Join(p.main.Path, ".git")])
}

// Do not follow a substituted ancestor while creating either managed level.
func (p *wtPin) prepare(target string) bool {
	main := p.main.Path
	if !managedTarget(main, target) {
		return false
	}
	parent := filepath.Dir(main)
	if !p.hold(parent, true) {
		return false
	}
	for _, part := range []string{".tongtou-worktrees", filepath.Base(main)} {
		dir := filepath.Join(parent, part)
		if !wtMkdir(p.files[parent], part) || !p.hold(dir, true) || !p.stable() {
			return false
		}
		parent = dir
	}
	if !wtLeafAbsent(p.files[parent], filepath.Base(target)) {
		return false
	}
	p.prepared = target
	return true
}
