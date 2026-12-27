package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func rejectRawDesktopWorktree(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		return errors.New("invalid worktree")
	}
	for _, part := range strings.Split(strings.ReplaceAll(raw, `\`, "/"), "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return errors.New("invalid worktree")
		}
	}
	return nil
}

func canonicalDesktopWorktree(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if err := rejectRawDesktopWorktree(raw); err != nil {
		return "", err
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
	if resolved != abs || !realWorktreeDir(resolved) {
		return "", errors.New("invalid worktree")
	}
	return resolved, nil
}

func previewDesktopStateLanding(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	abs, err := packAbsolute(raw)
	if err != nil || abs == filepath.Dir(abs) {
		return "", errors.New("invalid worktree")
	}
	landing, err := readOnlyStateLanding(abs)
	if err != nil || landing == "" {
		return "", errors.New("invalid worktree")
	}
	return landing, nil
}

func readOnlyStateLanding(abs string) (string, error) {
	if _, err := os.Lstat(abs); err == nil {
		eval, eerr := filepath.EvalSymlinks(abs)
		if eerr != nil {
			return "", eerr
		}
		out, aerr := filepath.Abs(eval)
		if aerr != nil {
			return "", aerr
		}
		return filepath.Clean(out), nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", os.ErrNotExist
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		_, perr := os.Lstat(parent)
		if perr == nil {
			eval, eerr := filepath.EvalSymlinks(parent)
			if eerr != nil {
				return "", eerr
			}
			joined := filepath.Join(append([]string{filepath.Clean(eval)}, tail...)...)
			out, aerr := filepath.Abs(joined)
			if aerr != nil {
				return "", aerr
			}
			return filepath.Clean(out), nil
		}
		if !os.IsNotExist(perr) {
			return "", perr
		}
		cur = parent
	}
}

func explicitLandingOverlaps(landing, canonical string) bool {
	if landing == "" || canonical == "" {
		return false
	}
	return withinDir(landing, canonical) || withinDir(canonical, landing)
}

func absoluteStudioStateDir(st *studioState) string {
	if st == nil {
		return ""
	}
	st.mu.RLock()
	dir := strings.TrimSpace(st.stateDir)
	st.mu.RUnlock()
	if dir == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != "" {
		dir = real
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	return filepath.Clean(abs)
}

func alignDesktopWorkspace(app *webApp, canonical string) error {
	if app == nil || app.studio == nil {
		return errors.New("invalid worktree")
	}
	absState := absoluteStudioStateDir(app.studio)
	app.studio.mu.Lock()
	app.studio.stateDir = absState
	app.studio.mu.Unlock()
	if canonical != "" {
		resolved, err := app.studio.validateWorkspacePath(canonical)
		if err != nil || resolved == "" || !desktopWorktreeAllowed(resolved, absState) || filepath.Clean(resolved) != filepath.Clean(canonical) {
			return errors.New("invalid worktree")
		}
		app.worktree = resolved
		app.studio.mu.Lock()
		app.studio.workspace = resolved
		app.studio.mu.Unlock()
		return nil
	}
	chosen := app.studio.getWorkspace()
	if chosen == "" {
		app.worktree = ""
		return nil
	}
	resolved, err := app.studio.validateWorkspacePath(chosen)
	if err != nil || resolved == "" || !desktopWorktreeAllowed(resolved, absState) {
		app.studio.mu.Lock()
		app.studio.workspace = ""
		app.studio.mu.Unlock()
		app.worktree = ""
		return nil
	}
	app.worktree = resolved
	app.studio.mu.Lock()
	app.studio.workspace = resolved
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
			state = real
		}
		if abs, err := filepath.Abs(state); err == nil {
			state = filepath.Clean(abs)
		}
	}
	if state != "" && !filepath.IsAbs(state) {
		return false
	}
	if isForbiddenBrowsePath(dir, state) || withinDir(dir, state) || withinDir(state, dir) {
		return false
	}
	return true
}
