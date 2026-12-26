package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CreateProcessW needs an explicit application path. For bare names, never
// consult PATHEXT or search the working directory, even via a PATH alias.
func resolveJobExecutable(name, searchPath string) (string, error) {
	if name == "" || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", os.ErrInvalid
	}
	if filepath.IsAbs(name) {
		return name, nil
	}
	if !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:") || strings.TrimSpace(name) != name {
		return "", os.ErrInvalid
	}
	if ext := filepath.Ext(name); ext == "" {
		name += ".exe"
	} else if !strings.EqualFold(ext, ".exe") {
		return "", os.ErrInvalid
	}
	return lookupJobExecutable(name, searchPath)
}

func lookupJobExecutable(name, searchPath string) (string, error) {
	cwd, err := os.Stat(".")
	if err != nil {
		return "", err
	}
	for _, dir := range filepath.SplitList(searchPath) {
		if !filepath.IsAbs(dir) || !utf8.ValidString(dir) || strings.IndexFunc(dir, unicode.IsControl) >= 0 {
			continue
		}
		dir = filepath.Clean(dir)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() || os.SameFile(info, cwd) {
			continue
		}
		path := filepath.Join(dir, name)
		file, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !file.Mode().IsRegular() {
			return "", os.ErrPermission
		}
		return path, nil
	}
	return "", exec.ErrNotFound
}

// The suspended child has exactly two possible outcomes. A failed step
// synchronously rolls back and cannot fall through to resume or re-launch.
func admitSuspended(assign, verify, resume, terminate func() error) error {
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"assign", assign},
		{"verify", verify},
		{"resume", resume},
	} {
		if err := step.run(); err != nil {
			cleanup := terminate()
			return errors.Join(fmt.Errorf("job %s: %w", step.name, err), cleanup)
		}
	}
	return nil
}
