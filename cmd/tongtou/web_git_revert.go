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
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "-") || strings.ContainsRune(rel, 0) {
		return "", "", errors.New("invalid relative file path")
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || filepath.IsAbs(cleaned) {
		return "", "", errors.New("path escapes workspace boundary")
	}
	slashClean := filepath.ToSlash(cleaned)
	if slashClean == ".git" || strings.HasPrefix(slashClean, ".git/") {
		return "", "", errors.New("refusing to modify .git metadata")
	}
	target := filepath.Join(workDir, cleaned)
	if !withinDir(target, workDir) || withinDir(target, stateDir) {
		return "", "", errors.New("target outside confined workspace")
	}
	// Verify parent directory resolves inside workDir (blocks symlink directory escape)
	parentReal, perr := filepath.EvalSymlinks(filepath.Dir(target))
	if perr == nil && !withinDir(parentReal, workDir) {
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

func revertSingleGitFile(ctx context.Context, workDir, stateDir, rawRel string) error {
	cleanRel, absTarget, err := validateConfinedGitPath(workDir, stateDir, rawRel)
	if err != nil {
		return err
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Inspect git status for this exact confined path
	stCmd := exec.CommandContext(tctx, "git", "status", "--porcelain=v1", "--", cleanRel)
	stCmd.Dir = workDir
	var stOut bytes.Buffer
	stCmd.Stdout = &stOut
	if err := stCmd.Run(); err != nil {
		return errors.New("workspace is not an active Git repository")
	}
	line := strings.TrimRight(stOut.String(), "\r\n")
	if strings.TrimSpace(line) == "" {
		return errors.New("file has no uncommitted changes")
	}
	code := ""
	if len(line) >= 2 {
		code = line[:2]
	}
	if code == "??" {
		// Untracked regular file inside confined worktree (already verified non-symlink, non-dir above)
		if err := os.Remove(absTarget); err != nil {
			return errors.New("failed to discard untracked file")
		}
		return nil
	}
	// If staged newly added ('A '), unstage & remove cleanly; otherwise restore from HEAD
	if strings.HasPrefix(code, "A") {
		rmCmd := exec.CommandContext(tctx, "git", "rm", "-f", "--", cleanRel)
		rmCmd.Dir = workDir
		if err := rmCmd.Run(); err != nil {
			return errors.New("failed to unstage newly added file")
		}
		return nil
	}
	coCmd := exec.CommandContext(tctx, "git", "checkout", "HEAD", "--", cleanRel)
	coCmd.Dir = workDir
	if err := coCmd.Run(); err != nil {
		return errors.New("git checkout HEAD restore failed")
	}
	return nil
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
		http.Error(w, "任务正在运行中，为防止读写冲突请先等待停稳或点击停止后再撤销文件修改 / Active run in progress; stop seats before reverting files", http.StatusConflict)
		return
	}
	workDir := a.studio.resolveSafeWorktree(in.Worktree)
	if err := revertSingleGitFile(r.Context(), workDir, a.state.dir, in.Path); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if a.state != nil && a.state.audit != nil {
		rec := observe.TaskRecord{TaskID: "git-revert", StageID: "revert", State: "complete", LeadSeat: "user"}
		_, _ = a.state.audit.Append(rec, "studio.git_revert", "tongtou", fmt.Sprintf("worktree=%s path=%s", filepath.Base(workDir), in.Path))
	}
	jsonReply(w, inspectWorkspaceGit(r.Context(), workDir))
}
