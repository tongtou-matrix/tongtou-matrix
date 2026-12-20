package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const maxEditorLine = 1_000_000

type editorOpenRequest struct {
	RelPath string          `json:"rel_path"`
	Editor  string          `json:"editor"`
	Line    json.RawMessage `json:"line,omitempty"`
}

func (in editorOpenRequest) lineNumber() (int, error) {
	if len(in.Line) == 0 {
		return 1, nil
	}
	var line int
	if err := json.Unmarshal(in.Line, &line); err != nil || line < 1 || line > maxEditorLine {
		return 0, fmt.Errorf("line must be an integer from 1 to %d", maxEditorLine)
	}
	return line, nil
}

func editorFilePath(worktree, stateDir, rel string) (string, error) {
	local, err := filepath.Localize(rel)
	if err != nil || rel == "." || isSensitiveFileName(rel) {
		return "", errors.New("invalid workspace file path")
	}
	if !filepath.IsAbs(worktree) {
		return "", errors.New("no absolute workspace bound")
	}
	target := filepath.Join(worktree, local)
	if strings.ContainsRune(target[len(filepath.VolumeName(target)):], ':') {
		return "", errors.New("editor file path cannot contain a colon")
	}
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return "", errors.New("workspace unavailable")
	}
	defer root.Close()
	if err := validateEditorFile(root, local); err != nil {
		return "", err
	}
	if isForbiddenBrowsePath(target, stateDir) {
		return "", errors.New("invalid workspace file path")
	}
	return target, nil
}

func validateEditorFile(root *os.Root, local string) error {
	path := ""
	for _, part := range strings.Split(local, string(filepath.Separator)) {
		path = filepath.Join(path, part)
		info, err := root.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("workspace file missing, inaccessible, or a symlink")
		}
		if path == local && !info.Mode().IsRegular() {
			return errors.New("expected a regular workspace file")
		}
	}
	return nil
}

type editorLauncher struct {
	lookPath func(string) (string, error)
	startCmd func(context.Context, string, ...string) error
}

func (launcher editorLauncher) open(ctx context.Context, worktree, stateDir string, in editorOpenRequest) (int, error) {
	switch in.Editor {
	case "code", "cursor", "zed":
	default:
		return http.StatusBadRequest, errors.New("unsupported editor")
	}
	line, err := in.lineNumber()
	if err != nil {
		return http.StatusBadRequest, err
	}
	path, err := editorFilePath(worktree, stateDir, in.RelPath)
	if err != nil {
		return http.StatusBadRequest, err
	}
	bin, err := launcher.lookPath(in.Editor)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return http.StatusServiceUnavailable, fmt.Errorf("%s is not installed or is missing from PATH", in.Editor)
		}
		return http.StatusBadGateway, fmt.Errorf("could not resolve the %s launcher", in.Editor)
	}
	position := path + ":" + strconv.Itoa(line)
	args := []string{position}
	if in.Editor != "zed" {
		args = []string{"--goto", position}
	}
	if err := launcher.startCmd(ctx, bin, args...); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return http.StatusGatewayTimeout, fmt.Errorf("%s launcher timed out", in.Editor)
		}
		return http.StatusBadGateway, fmt.Errorf("%s failed to launch", in.Editor)
	}
	return http.StatusOK, nil
}

func startEditorCmd(ctx context.Context, bin string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := exec.CommandContext(ctx, bin, args...).Run()
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (a *webApp) serveEditorOpen(w http.ResponseWriter, r *http.Request) {
	launcher := editorLauncher{lookPath: exec.LookPath, startCmd: startEditorCmd}
	a.serveEditorWithLauncher(w, r, launcher)
}

func (a *webApp) serveEditorWithLauncher(w http.ResponseWriter, r *http.Request, launcher editorLauncher) {
	var in editorOpenRequest
	if !readJSON(w, r, &in) {
		return
	}
	status, err := a.launchWorkspaceEditor(r, launcher, in)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		jsonReply(w, map[string]string{"error": err.Error()})
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

func (a *webApp) launchWorkspaceEditor(r *http.Request, launcher editorLauncher, in editorOpenRequest) (int, error) {
	a.studio.mu.RLock()
	defer a.studio.mu.RUnlock()
	worktree, status, err := a.studio.studioBoundWorktreeLocked(r)
	if err != nil {
		return status, err
	}
	return launcher.open(r.Context(), worktree, a.studio.stateDir, in)
}
