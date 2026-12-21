package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

type worktreeInfo struct {
	PathID    string   `json:"path_id"`
	Conflicts []wtRisk `json:"conflicts,omitempty"`
	Path      string   `json:"-"`
	Branch    string   `json:"branch"`
	Head      string   `json:"head"`
	Main      bool     `json:"is_main"`
	Protected bool     `json:"is_protected"`
	Managed   bool     `json:"is_managed"`
	Dirty     bool     `json:"is_dirty"`
	Busy      bool     `json:"busy_writer"`
	Current   bool     `json:"is_current"`
	Bound     bool     `json:"is_bound"`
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
	raw, err := worktreeGitBytes(ctx, dir, args...)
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
	if !strings.HasSuffix(raw, "\x00\x00") {
		return nil, errWTChanged
	}
	var trees []worktreeInfo
	seen := make(map[string]bool)
	for record := range strings.SplitSeq(strings.TrimSuffix(raw, "\x00\x00"), "\x00\x00") {
		fields := strings.Split(record, "\x00")
		path, ok := strings.CutPrefix(fields[0], "worktree ")
		if !ok || !filepath.IsAbs(path) || path != worktreePath(path) || len(fields) < 3 || seen[path] {
			return nil, errWTChanged
		}
		seen[path] = true
		head, ok := strings.CutPrefix(fields[1], "HEAD ")
		if !ok || !wtOID.MatchString(head) {
			return nil, errWTChanged
		}
		branch, ok := strings.CutPrefix(fields[2], "branch refs/heads/")
		if (!ok || branch == "") && fields[2] != "detached" {
			return nil, errWTChanged
		}
		tree := worktreeInfo{Path: path, PathID: wtDisplayID(path), Main: len(trees) == 0, Head: head, Branch: branch}
		tree.Protected = tree.Main || branch == "main" || branch == "master" || branch == "" || len(fields) > 3
		tree.Current = normalizeWorktreeLockKey(path) == normalizeWorktreeLockKey(current)
		if !tree.Main {
			tree.Managed = managedTarget(trees[0].Path, path) && realWorktreeDir(path)
		}
		trees = append(trees, tree)
	}
	return trees, nil
}

func (s *studioState) worktreeSnapshot(ctx context.Context, raw string) ([]worktreeInfo, error) {
	dir := s.resolveSafeWorktree(raw)
	if raw != "" {
		if checked, err := s.validateWorkspacePath(raw); err != nil || checked != dir || !canonicalSelection(raw, dir) {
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
	if raw, ok := a.studio.selectionQuery(w, r); ok {
		a.replyWorktrees(w, r, raw, "")
	}
}

func (a *webApp) replyWorktrees(w http.ResponseWriter, r *http.Request, raw, created string, risks ...wtRisk) {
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
		tree.PathID = a.studio.rememberWorktree(tree.Path)
		tree.Busy = a.studio.isWorktreeBusy(tree.Path)
		a.studio.mu.RLock()
		tree.Bound = a.studio.worktreeBoundLocked(tree.Path) || a.runner != nil && a.runner.tabSelected(tree.Path)
		a.studio.mu.RUnlock()
		tree.Dirty = true
		if realWorktreeDir(tree.Path) && !isForbiddenBrowsePath(tree.Path, a.studio.stateDir) {
			if inv, err := inventoryWorktree(ctx, tree.Path); err == nil {
				tree.Conflicts = inv.risks(wtInventory{})
				if len(tree.Conflicts) == 0 && !inv.unsafe && !prExternalDrivers(ctx, tree.Path) {
					tree.Dirty, _ = worktreeDirty(ctx, tree.Path)
				}
			}
		}
		if created == tree.Path {
			tree.Conflicts = append(tree.Conflicts, risks...)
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

func (a *webApp) createWorktree(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string `json:"name"`
		Base     string `json:"base_ref"`
		Worktree string `json:"worktree"`
		PathID   string `json:"path_id"`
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
	raw, ok := a.studio.selectionPath(w, in.PathID, in.Worktree)
	if !ok {
		return
	}
	trees, err := a.studio.worktreeSnapshot(ctx, raw)
	if err != nil || len(trees) == 0 {
		worktreeError(w, 400, "worktree_unavailable")
		return
	}
	var current worktreeInfo
	for _, tree := range trees {
		if tree.Current {
			current = tree
		}
	}
	if current.Path == "" {
		worktreeError(w, 409, "worktree_unavailable")
		return
	}
	if in.Base == "" {
		in.Base = "HEAD"
	}
	// Resolve HEAD in the selected checkout.
	sha, err := worktreeGit(ctx, current.Path, "rev-parse", "--verify", "--end-of-options", in.Base+"^{commit}", "--")
	if err != nil || !wtOID.MatchString(sha) || in.Base == "HEAD" && sha != current.Head {
		worktreeError(w, 400, "invalid_base_ref")
		return
	}
	target := filepath.Join(managedRoot(trees[0].Path), in.Name)
	risks, ok := a.addWorktree(ctx, w, trees[0], current, target, sha)
	if ok {
		a.replyWorktrees(w, r, raw, target, risks...)
	}
}

func (a *webApp) deleteWorktree(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PathID string `json:"path_id"`
		Force  bool   `json:"force"`
		Online bool   `json:"online_pr"`
		Ack    bool   `json:"ack_conflicts"`
	}
	if !a.allowWorktreeWrite(w, r) || !readJSON(w, r, &in) {
		return
	}
	if in.Force {
		worktreeError(w, 409, "force_disabled")
		return
	}
	raw, ok := a.studio.selectionQuery(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	trees, err := a.studio.worktreeSnapshot(ctx, raw)
	if err != nil {
		worktreeError(w, 409, "worktree_list_failed")
		return
	}
	for _, tree := range trees {
		if tree.PathID != in.PathID {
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
		if a.removeWorktree(ctx, w, trees[0], tree, in.Online) {
			a.replyWorktrees(w, r, raw, "")
		}
		return
	}
	worktreeError(w, 403, "unmanaged_worktree")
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
