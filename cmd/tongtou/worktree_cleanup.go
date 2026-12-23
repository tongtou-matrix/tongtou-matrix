package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func cleanupManagedWorktree(repo, target string) error {
	before, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !isRealDirectory(before) {
		return errors.New("operation disabled")
	}
	if err := proveManagedWorktree(repo, target); err != nil {
		return err
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(before, opened) {
		_ = root.Close()
		return errors.New("operation disabled")
	}
	if _, err := unlinkInside(root, "."); err != nil {
		_ = root.Close()
		return err
	}
	if err := deleteRemaining(root); err != nil {
		_ = root.Close()
		return err
	}
	if err := root.Close(); err != nil {
		return err
	}
	after, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) {
		return errors.New("operation disabled")
	}
	return os.Remove(target)
}

func isRealDirectory(info os.FileInfo) bool {
	return info != nil && !isLinkNode(info) && info.IsDir()
}

func proveManagedWorktree(repo, target string) error {
	if err := requireAbsPath(repo); err != nil {
		return err
	}
	gitPath := filepath.Join(target, ".git")
	st, err := os.Lstat(gitPath)
	if err != nil || st.Mode()&os.ModeType != 0 || isLinkNode(st) || st.Size() > 4096 {
		return errors.New("operation disabled")
	}
	b, err := os.ReadFile(gitPath)
	if err != nil {
		return errors.New("operation disabled")
	}
	line := strings.TrimSpace(string(b))
	const prefix = "gitdir:"
	if !strings.HasPrefix(line, prefix) {
		return errors.New("operation disabled")
	}
	raw := strings.TrimSpace(line[len(prefix):])
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n") {
		return errors.New("operation disabled")
	}
	gitdir := raw
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(target, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	root := filepath.Clean(filepath.Join(repo, ".git", "worktrees"))
	rel, err := filepath.Rel(root, gitdir)
	if err != nil || rel == "" || rel == "." || rel == ".." || strings.ContainsAny(rel, `/\`) {
		return errors.New("operation disabled")
	}
	info, err := os.Lstat(gitdir)
	if err != nil || !isRealDirectory(info) {
		return errors.New("operation disabled")
	}
	return proveWorktreeBacklink(gitdir, gitPath)
}

func proveWorktreeBacklink(admin, gitFile string) error {
	backPath := filepath.Join(admin, "gitdir")
	st, err := os.Lstat(backPath)
	if err != nil || st.Mode()&os.ModeType != 0 || isLinkNode(st) || st.Size() > 4096 {
		return errors.New("operation disabled")
	}
	b, err := os.ReadFile(backPath)
	if err != nil {
		return errors.New("operation disabled")
	}
	raw := strings.TrimSpace(string(b))
	const prefix = "gitdir:"
	if strings.HasPrefix(raw, prefix) {
		raw = strings.TrimSpace(raw[len(prefix):])
	}
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n") {
		return errors.New("operation disabled")
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(admin, raw)
	}
	if filepath.Clean(raw) != filepath.Clean(gitFile) {
		return errors.New("operation disabled")
	}
	return nil
}

func unlinkInside(root *os.Root, rel string) ([]string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	var unlinked []string
	for _, ent := range entries {
		name := ent.Name()
		if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			continue
		}
		child := name
		if rel != "." && rel != "" {
			child = rel + "/" + name
		}
		info, err := root.Lstat(child)
		if err != nil {
			return unlinked, err
		}
		if isLinkNode(info) {
			if err := root.Remove(child); err != nil {
				return unlinked, err
			}
			unlinked = append(unlinked, child)
			continue
		}
		if info.IsDir() {
			nested, err := unlinkInside(root, child)
			unlinked = append(unlinked, nested...)
			if err != nil {
				return unlinked, err
			}
		}
	}
	return unlinked, nil
}

func deleteRemaining(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return err
	}
	for _, ent := range entries {
		name := ent.Name()
		if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			continue
		}
		if err := root.RemoveAll(name); err != nil {
			return err
		}
	}
	return nil
}

// SafeUnlinkWorktreeReparsePoints deletes symlink and reparse nodes inside rootDir.
// It stats with Lstat and does not descend into a link.
func SafeUnlinkWorktreeReparsePoints(rootDir string) ([]string, error) {
	info, err := os.Lstat(rootDir)
	if err != nil {
		return nil, err
	}
	if !isRealDirectory(info) {
		return nil, errors.New("operation disabled")
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("operation disabled")
	}
	return unlinkInside(root, ".")
}

func isLinkNode(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	return isReparsePoint(info)
}
