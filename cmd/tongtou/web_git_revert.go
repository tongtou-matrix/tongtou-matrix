package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
)

func validateConfinedGitPath(workDir, stateDir, rawRel string) (cleanRel, absTarget string, err error) {
	if workDir == "" {
		return "", "", errors.New("no workspace directory bound")
	}
	rel := filepath.ToSlash(strings.TrimSpace(rawRel))
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "-") ||
		strings.ContainsRune(rel, 0) || strings.ContainsAny(rel, "*?[]:\\") {
		return "", "", errors.New("invalid relative file path")
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || filepath.IsAbs(cleaned) {
		return "", "", errors.New("path escapes workspace boundary")
	}
	slashClean := filepath.ToSlash(cleaned)
	lowerSlash := strings.ToLower(slashClean)
	if lowerSlash == ".git" || strings.HasPrefix(lowerSlash, ".git/") || strings.Contains(lowerSlash, "/.git/") {
		return "", "", errors.New("refusing to modify .git metadata")
	}
	workReal := workDir
	if wr, werr := filepath.EvalSymlinks(workDir); werr == nil {
		workReal = wr
	}
	target := filepath.Join(workReal, cleaned)
	if !withinDir(target, workReal) || withinDir(target, stateDir) {
		return "", "", errors.New("target outside confined workspace")
	}
	parentReal, perr := filepath.EvalSymlinks(filepath.Dir(target))
	if perr != nil || !withinDir(parentReal, workReal) {
		return "", "", errors.New("symlink parent escapes workspace")
	}
	if st, lerr := os.Lstat(target); lerr == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return "", "", errors.New("refusing to revert symlink target")
		}
		if st.IsDir() {
			return "", "", errors.New("expected a single file path, not a directory")
		}
	}
	return slashClean, target, nil
}

func revertSingleGitFile(ctx context.Context, workDir, stateDir, rawRel string) (string, error) {
	cleanRel, absTarget, err := validateConfinedGitPath(workDir, stateDir, rawRel)
	if err != nil {
		return "", err
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	gitEnv := append(os.Environ(), "GIT_LITERAL_PATHSPECS=1")

	stCmd := exec.CommandContext(tctx, "git", "--literal-pathspecs", "status", "--porcelain=v1", "--", cleanRel)
	stCmd.Dir = workDir
	stCmd.Env = gitEnv
	var stOut bytes.Buffer
	stCmd.Stdout = &stOut
	if err := stCmd.Run(); err != nil {
		return "", errors.New("workspace is not an active Git repository")
	}
	trimmedOut := strings.TrimRight(stOut.String(), "\r\n")
	if strings.TrimSpace(trimmedOut) == "" {
		return "", errors.New("file has no uncommitted changes")
	}
	if strings.Contains(trimmedOut, "\n") {
		return "", errors.New("refusing ambiguous multi-file status match")
	}
	line := trimmedOut
	code := ""
	if len(line) >= 2 {
		code = line[:2]
	}
	if code == "??" {
		st, lerr := os.Lstat(absTarget)
		if lerr != nil || st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return "", errors.New("refusing to discard non-regular file")
		}
		if err := os.Remove(absTarget); err != nil {
			return "", errors.New("failed to discard untracked file")
		}
		return cleanRel, nil
	}
	if strings.HasPrefix(code, "A") {
		rmCmd := exec.CommandContext(tctx, "git", "--literal-pathspecs", "rm", "-f", "--", cleanRel)
		rmCmd.Dir = workDir
		rmCmd.Env = gitEnv
		if err := rmCmd.Run(); err != nil {
			return "", errors.New("failed to unstage newly added file")
		}
		return cleanRel, nil
	}
	coCmd := exec.CommandContext(tctx, "git", "--literal-pathspecs", "checkout", "HEAD", "--", cleanRel)
	coCmd.Dir = workDir
	coCmd.Env = gitEnv
	if err := coCmd.Run(); err != nil {
		return "", errors.New("git checkout HEAD restore failed")
	}
	return cleanRel, nil
}

func (a *webApp) serveWorkspaceRevert(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Worktree string `json:"worktree,omitempty"`
		Path     string `json:"path"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if a.studio.hasActiveRun("") {
		http.Error(w, "任务正在运行中，为防止并发写入冲突请先等待当前回合完成或点击停止后再撤销文件修改 / Active run in progress; stop seats before reverting files", http.StatusConflict)
		return
	}
	var workDir string
	if strings.TrimSpace(in.Worktree) != "" {
		dir, verr := a.studio.validateWorkspacePath(in.Worktree)
		if verr != nil || dir == "" {
			http.Error(w, "requested workspace directory is unavailable", http.StatusBadRequest)
			return
		}
		workDir = dir
	} else {
		workDir = a.studio.resolveSafeWorktree("")
	}
	cleanRel, err := revertSingleGitFile(r.Context(), workDir, a.state.dir, in.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if a.state != nil && a.state.audit != nil {
		rec := observe.TaskRecord{TaskID: "git-revert", StageID: "revert", State: "complete", LeadSeat: "user"}
		_, _ = a.state.audit.Append(rec, "studio.git_revert", "tongtou", fmt.Sprintf("worktree=%s path=%s", filepath.Base(workDir), cleanRel))
	}
	jsonReply(w, inspectWorkspaceGit(r.Context(), workDir))
}
