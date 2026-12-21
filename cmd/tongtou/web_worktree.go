package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

type worktreeInfo struct {
	Path      string `json:"path"`
	Branch    string `json:"branch"`
	Head      string `json:"head"`
	Main      bool   `json:"is_main"`
	Protected bool   `json:"is_protected"`
	Managed   bool   `json:"is_managed"`
	Dirty     bool   `json:"is_dirty"`
	Busy      bool   `json:"busy_writer"`
	Current   bool   `json:"is_current"`
	Bound     bool   `json:"is_bound"`
}

type worktreeList struct {
	Git      bool           `json:"is_git"`
	Disabled bool           `json:"privileged_disabled"`
	Trees    []worktreeInfo `json:"worktrees"`
	Created  *worktreeInfo  `json:"worktree,omitempty"`
}

func (a *webApp) registerWorktrees(mux *http.ServeMux) {
	for _, path := range []string{"/api/v1/worktrees", "/api/worktrees"} {
		mux.HandleFunc("GET "+path, a.serveWorktrees)
		mux.HandleFunc("POST "+path, a.createWorktree)
		mux.HandleFunc("DELETE "+path, a.deleteWorktree)
	}
}

func (s *studioState) isWorktreeBusy(workDir string) bool {
	key := normalizeWorktreeLockKey(workDir)
	s.runMu.RLock()
	defer s.runMu.RUnlock()
	for dir, owner := range s.busyWorktrees {
		if owner != "" && (withinDir(key, dir) || withinDir(dir, key)) {
			return true
		}
	}
	return false
}

func worktreeError(w http.ResponseWriter, status int, code string) {
	writeJSONStatus(w, status, map[string]string{"error": code})
}

// The shared guard normally returns 415 for media errors. Worktree writes
// treat every failed precondition of this guard as forbidden.
type worktreeGuard struct{ http.ResponseWriter }

func (w worktreeGuard) WriteHeader(int) { w.ResponseWriter.WriteHeader(http.StatusForbidden) }

func (a *webApp) worktreesDisabled() bool {
	store, err := autonomousStoreForState(a.autonomousStateDir())
	return err != nil || store.PrivilegedDisabled || isPrivilegedDisabledEnv()
}

func (a *webApp) allowWorktreeWrite(w http.ResponseWriter, r *http.Request) bool {
	if !a.allowAutonomousWrite(worktreeGuard{w}, r) {
		return false
	}
	if a.worktreesDisabled() {
		worktreeError(w, 403, "privileged_disabled")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	return true
}

// Reuse bounded output, a clean Git environment and no lazy fetch. Keep
// checkout hooks and implicit upstream configuration out of worktree add.
func worktreeGit(ctx context.Context, dir string, args ...string) (string, error) {
	if dir == "" {
		return "", errors.New("empty worktree path")
	}
	opts := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "branch.autoSetupMerge=false",
		"-c", "protocol.allow=never", "-c", "submodule.recurse=false"}
	raw, err := hunkGit(ctx, dir, append(opts, args...)...)
	return strings.TrimSuffix(string(raw), "\n"), err
}

func worktreePath(raw string) string {
	return filepath.Clean(filepath.FromSlash(raw))
}

func managedRoot(main string) string {
	return filepath.Join(filepath.Dir(main), ".tongtou-worktrees", filepath.Base(main))
}

func realWorktreeDir(dir string) bool {
	real, err := filepath.EvalSymlinks(dir)
	return err == nil && filepath.IsAbs(dir) && real == dir
}

func parseWorktreeList(raw, current string) ([]worktreeInfo, error) {
	var trees []worktreeInfo
	for record := range strings.SplitSeq(strings.TrimSuffix(raw, "\x00\x00"), "\x00\x00") {
		fields := strings.Split(record, "\x00")
		path, ok := strings.CutPrefix(fields[0], "worktree ")
		if !ok || !filepath.IsAbs(path) {
			return nil, errors.New("invalid worktree record")
		}
		tree := worktreeInfo{Path: worktreePath(path), Main: len(trees) == 0}
		for _, field := range fields[1:] {
			if sha, ok := strings.CutPrefix(field, "HEAD "); ok {
				tree.Head = sha
			}
			if branch, ok := strings.CutPrefix(field, "branch refs/heads/"); ok {
				tree.Branch = branch
			}
		}
		tree.Protected = tree.Main || tree.Branch == "main" || tree.Branch == "master"
		key := normalizeWorktreeLockKey(tree.Path)
		tree.Current = key == normalizeWorktreeLockKey(current)
		if !tree.Main {
			main := trees[0].Path
			tree.Managed = filepath.Dir(tree.Path) == managedRoot(main) && !withinDir(tree.Path, main) && realWorktreeDir(tree.Path)
		}
		trees = append(trees, tree)
	}
	return trees, nil
}

func (s *studioState) worktreeSnapshot(ctx context.Context, raw string) ([]worktreeInfo, error) {
	dir := s.resolveSafeWorktree(raw)
	if raw != "" {
		if checked, err := s.validateWorkspacePath(raw); err != nil || checked != dir {
			return nil, errors.New("unavailable worktree")
		}
	}
	if dir == "" {
		return nil, nil
	}
	root, err := worktreeGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, ctx.Err()
	}
	list, err := worktreeGit(ctx, dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	return parseWorktreeList(list, worktreePath(root))
}

func worktreeDirty(ctx context.Context, path string) (bool, error) {
	// Include ignored files: a normal Git removal can discard them silently.
	status, err := worktreeGit(ctx, path, "status", "--porcelain", "--untracked-files=normal", "--ignored=matching", "--ignore-submodules=none")
	return err != nil || status != "", err
}

func (a *webApp) serveWorktrees(w http.ResponseWriter, r *http.Request) {
	a.replyWorktrees(w, r, r.URL.Query().Get("worktree"), "")
}

func (a *webApp) replyWorktrees(w http.ResponseWriter, r *http.Request, raw, created string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	trees, err := a.studio.worktreeSnapshot(ctx, raw)
	if err != nil {
		worktreeError(w, 409, "worktree_list_failed")
		return
	}
	if trees == nil {
		trees = []worktreeInfo{}
	}
	result := worktreeList{Git: len(trees) > 0, Disabled: a.worktreesDisabled(), Trees: trees}
	status := http.StatusOK
	for i := range trees {
		tree := &trees[i]
		tree.Busy = a.studio.isWorktreeBusy(tree.Path)
		a.studio.mu.RLock()
		tree.Bound = a.studio.worktreeBoundLocked(tree.Path)
		a.studio.mu.RUnlock()
		tree.Dirty = true
		if realWorktreeDir(tree.Path) && !isForbiddenBrowsePath(tree.Path, a.studio.stateDir) {
			tree.Dirty, _ = worktreeDirty(ctx, tree.Path)
		}
		if created == tree.Path {
			result.Created, status = tree, http.StatusCreated
		}
	}
	if created != "" && result.Created == nil {
		worktreeError(w, 409, "worktree_refresh_failed")
		return
	}
	writeJSONStatus(w, status, result)
}

var worktreeSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,48}$`)

func validWorktreeName(name string) bool {
	switch strings.ToLower(name) {
	case "main", "master", "head":
		return false
	}
	return worktreeSlug.MatchString(name) && !strings.Contains(name, "..") &&
		!strings.HasSuffix(name, ".") && !strings.HasSuffix(name, ".lock") && filepath.IsLocal(name)
}

func validWorktreeBase(ref string) bool {
	return !strings.HasPrefix(ref, "-") && !strings.Contains(ref, "..") && !strings.ContainsFunc(ref, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

// Create each level separately. Never follow an existing link to create
// the next component, or reuse an existing (even empty) checkout directory.
func (s *studioState) prepareWorktree(main, target string) bool {
	root := managedRoot(main)
	if !realWorktreeDir(main) || withinDir(normalizeWorktreeLockKey(target), normalizeWorktreeLockKey(main)) ||
		isForbiddenBrowsePath(main, s.stateDir) || isForbiddenBrowsePath(target, s.stateDir) {
		return false
	}
	if info, err := os.Lstat(filepath.Join(main, ".git")); err != nil || !info.IsDir() {
		return false
	}
	for _, dir := range []string{filepath.Dir(root), root} {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return false
		}
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() || !realWorktreeDir(dir) {
			return false
		}
	}
	_, err := os.Lstat(target)
	return os.IsNotExist(err)
}

func (a *webApp) createWorktree(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string `json:"name"`
		Base     string `json:"base_ref"`
		Worktree string `json:"worktree"`
	}
	if !a.allowWorktreeWrite(w, r) || !readJSON(w, r, &in) {
		return
	}
	if !validWorktreeName(in.Name) || !validWorktreeBase(in.Base) {
		worktreeError(w, 400, "invalid_worktree_input")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	trees, err := a.studio.worktreeSnapshot(ctx, in.Worktree)
	if err != nil || len(trees) == 0 {
		worktreeError(w, 400, "worktree_unavailable")
		return
	}
	current := ""
	for _, tree := range trees {
		if tree.Current {
			current = tree.Path
		}
	}
	if in.Base == "" {
		in.Base = "HEAD"
	}
	// Resolve HEAD in the selected checkout.
	sha, err := worktreeGit(ctx, current, "rev-parse", "--verify", "--end-of-options", in.Base+"^{commit}", "--")
	if err != nil {
		worktreeError(w, 400, "invalid_base_ref")
		return
	}
	main := trees[0].Path
	target := filepath.Join(managedRoot(main), in.Name)
	if !a.addWorktree(ctx, w, main, target, sha) {
		return
	}
	a.replyWorktrees(w, r, in.Worktree, target)
}

func (a *webApp) addWorktree(ctx context.Context, w http.ResponseWriter, main, target, sha string) bool {
	owner := "worktree-add-" + rand.Text()
	if !a.studio.tryAcquireWorktreeWrite(target, owner) {
		worktreeError(w, 409, "worktree_busy")
		return false
	}
	defer a.studio.releaseWorktreeWrite(target, owner)
	if !a.studio.prepareWorktree(main, target) {
		worktreeError(w, 403, "unmanaged_worktree")
		return false
	}
	if a.worktreesDisabled() {
		worktreeError(w, 403, "privileged_disabled")
		return false
	}
	branch := "tongtou/" + filepath.Base(target)
	if _, err := worktreeGit(ctx, main, "worktree", "add", "-b", branch, "--", target, sha); err != nil {
		worktreeError(w, 409, "worktree_add_failed")
		return false
	}
	return true
}

func (a *webApp) deleteWorktree(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path  string `json:"path"`
		Force bool   `json:"force"`
	}
	if !a.allowWorktreeWrite(w, r) || !readJSON(w, r, &in) {
		return
	}
	raw := r.URL.Query().Get("worktree")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	trees, err := a.studio.worktreeSnapshot(ctx, raw)
	if err != nil {
		worktreeError(w, 409, "worktree_list_failed")
		return
	}
	for _, tree := range trees {
		if tree.Path != in.Path {
			continue
		}
		a.studio.mu.RLock()
		bound := a.studio.worktreeBoundLocked(tree.Path)
		a.studio.mu.RUnlock()
		if tree.Protected || tree.Current || bound && !a.studio.isWorktreeBusy(tree.Path) {
			worktreeError(w, 403, "protected_worktree")
			return
		}
		if !tree.Managed {
			break
		}
		if a.removeWorktree(ctx, w, trees[0].Path, tree, in.Force) {
			a.replyWorktrees(w, r, raw, "")
		}
		return
	}
	worktreeError(w, 403, "unmanaged_worktree")
}

// A stale Git registration alone is not proof of ownership. Verify the
// checkout points back to the same repository before even considering force.
func (s *studioState) sameManagedCheckout(ctx context.Context, main string, tree worktreeInfo) bool {
	path := tree.Path
	if !realWorktreeDir(main) || !realWorktreeDir(path) || isForbiddenBrowsePath(path, s.stateDir) {
		return false
	}
	trees, err := s.worktreeSnapshot(ctx, main)
	if err != nil || len(trees) == 0 || trees[0].Path != main {
		return false
	}
	found := false
	for _, t := range trees {
		if t.Path == path {
			if found || !t.Managed || t.Protected || t.Head != tree.Head || t.Branch != tree.Branch {
				return false
			}
			found = true
		} else if withinDir(t.Path, path) {
			return false
		}
	}
	meta, err := os.Lstat(filepath.Join(path, ".git"))
	if !found || err != nil || !meta.Mode().IsRegular() {
		return false
	}
	common, err := worktreeGit(ctx, path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || worktreePath(common) != filepath.Join(main, ".git") {
		return false
	}
	admin, err := worktreeGit(ctx, path, "rev-parse", "--absolute-git-dir")
	if err != nil || !realWorktreeDir(worktreePath(admin)) || filepath.Dir(worktreePath(admin)) != filepath.Join(main, ".git", "worktrees") {
		return false
	}
	link, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	return err == nil && worktreePath(strings.TrimSuffix(string(link), "\n")) == filepath.Join(path, ".git")
}

// Caller holds s.mu. Preserve live read-only threads as well as the default
// workspace. Historical threads do not permanently pin a checkout.
func (s *studioState) worktreeBoundLocked(path string) bool {
	key := normalizeWorktreeLockKey(path)
	if s.workspace != "" && withinDir(normalizeWorktreeLockKey(s.workspace), key) {
		return true
	}
	for _, th := range s.threads {
		if th.Worktree != "" && withinDir(normalizeWorktreeLockKey(th.Worktree), key) && s.hasActiveRun(th.ID) {
			return true
		}
	}
	return false
}

func (a *webApp) removeWorktree(ctx context.Context, w http.ResponseWriter, main string, tree worktreeInfo, force bool) bool {
	s := a.studio
	owner := "worktree-remove-" + rand.Text()
	if !s.tryAcquireWorktreeWrite(tree.Path, owner) {
		worktreeError(w, 409, "worktree_busy")
		return false
	}
	defer s.releaseWorktreeWrite(tree.Path, owner)
	if !s.sameManagedCheckout(ctx, main, tree) {
		worktreeError(w, 403, "unmanaged_worktree")
		return false
	}
	dirty, err := worktreeDirty(ctx, tree.Path)
	if err != nil || dirty && !force {
		worktreeError(w, 409, "worktree_dirty")
		return false
	}
	args := []string{"worktree", "remove"}
	if force && dirty {
		args = append(args, "--force")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.worktreeBoundLocked(tree.Path) {
		worktreeError(w, 403, "protected_worktree")
		return false
	}
	if a.worktreesDisabled() {
		worktreeError(w, 403, "privileged_disabled")
		return false
	}
	if !realWorktreeDir(tree.Path) || !realWorktreeDir(main) {
		worktreeError(w, 403, "unmanaged_worktree")
		return false
	}
	if _, err := worktreeGit(ctx, main, append(args, "--", tree.Path)...); err != nil {
		worktreeError(w, 409, "worktree_remove_failed")
		return false
	}
	cleanupWorktreeBranch(ctx, main, tree)
	return true
}

// Only drop the expected, merged tip. Keep moved, shared and unmerged refs.
// update-ref uses the observed old value and leaves shared branch config alone.
func cleanupWorktreeBranch(ctx context.Context, main string, tree worktreeInfo) {
	if tree.Head == "" || tree.Branch != "tongtou/"+filepath.Base(tree.Path) {
		return
	}
	if _, err := worktreeGit(ctx, main, "merge-base", "--is-ancestor", tree.Head, "HEAD"); err != nil {
		return
	}
	list, err := worktreeGit(ctx, main, "worktree", "list", "--porcelain", "-z")
	ref := "refs/heads/" + tree.Branch
	if err == nil && !strings.Contains(list, "\x00branch "+ref+"\x00") {
		_, _ = worktreeGit(ctx, main, "update-ref", "--no-deref", "-d", ref, tree.Head)
	}
}
