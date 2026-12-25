package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func canonicalDesktopWorktree(raw, stateDir string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		return "", errors.New("invalid worktree")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", errors.New("invalid worktree")
	}
	abs = filepath.Clean(abs)
	info, err := os.Lstat(abs)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("invalid worktree")
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", errors.New("invalid worktree")
	}
	resolved = filepath.Clean(resolved)
	if runtime.GOOS == "darwin" && strings.HasPrefix(abs, "/var/") {
		abs = "/private" + abs
	}
	if resolved != abs || !realWorktreeDir(resolved) || !desktopWorktreeAllowed(resolved, stateDir) {
		return "", errors.New("invalid worktree")
	}
	return resolved, nil
}

func alignDesktopWorkspace(app *webApp, canonical, stateDir string) error {
	if app == nil || app.studio == nil {
		return errors.New("invalid worktree")
	}
	if canonical != "" {
		if !desktopWorktreeAllowed(canonical, stateDir) {
			return errors.New("invalid worktree")
		}
		app.worktree = canonical
		app.studio.mu.Lock()
		app.studio.workspace = canonical
		app.studio.mu.Unlock()
		return nil
	}
	chosen := app.studio.getWorkspace()
	if chosen == "" {
		app.worktree = ""
		return nil
	}
	if !desktopWorktreeAllowed(chosen, stateDir) {
		app.studio.mu.Lock()
		app.studio.workspace = ""
		app.studio.mu.Unlock()
		app.worktree = ""
		return nil
	}
	app.worktree = chosen
	app.studio.mu.Lock()
	app.studio.workspace = chosen
	app.studio.mu.Unlock()
	return nil
}

func desktopWorktreeAllowed(dir, stateDir string) bool {
	if dir == "" || !realWorktreeDir(dir) {
		return false
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || isHomeRootDir(dir) {
		return false
	}
	state := strings.TrimSpace(stateDir)
	if state != "" {
		if real, err := filepath.EvalSymlinks(state); err == nil && real != "" {
			state = filepath.Clean(real)
		} else {
			if abs, aerr := filepath.Abs(state); aerr == nil {
				state = filepath.Clean(abs)
			}
		}
	}
	if isForbiddenBrowsePath(dir, state) || withinDir(dir, state) || withinDir(state, dir) {
		return false
	}
	return true
}
