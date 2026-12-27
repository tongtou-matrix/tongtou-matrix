package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"path/filepath"
)

// Reject before acquiring a writer, creating state or requesting PR proof.
func allowWorktreeCapability(w http.ResponseWriter) bool {
	if checkWorktreeWriteCapability(worktreePlatform) {
		return true
	}
	writeJSONStatus(w, http.StatusForbidden, map[string]string{
		"error": "worktree_write_unverified", "evidenceGap": nativeGitEvidenceGap,
		"diagnostic": NativeGitUnverifiedDiagnostic,
	})
	return false
}

// Keep the stop generation sampled at entry. Serialize the final local
// mutation with kill-all, never holding this lock over a PR lookup.
func (a *webApp) worktreePermit(generation uint64) (func(), bool) {
	if !checkWorktreeWriteCapability(worktreePlatform) {
		return nil, false
	}
	path, err := autonomousPrefPath(a.autonomousStateDir())
	if err != nil {
		return nil, false
	}
	unlock, err := lockAutonomousStore(path)
	if err != nil {
		return nil, false
	}
	current, err := readAutonomousLocked(path)
	if err != nil || current.StopGeneration != generation || current.PrivilegedDisabled || isPrivilegedDisabledEnv() {
		unlock()
		return nil, false
	}
	return unlock, true
}

func (a *webApp) addWorktree(ctx context.Context, w http.ResponseWriter, main, current worktreeInfo, target, sha string) ([]wtRisk, bool) {
	if !allowWorktreeCapability(w) {
		return nil, false
	}
	s := a.studio
	owner := "worktree-add-" + rand.Text()
	if !s.tryAcquireWorktreeWrite(target, owner) {
		worktreeError(w, 409, "worktree_busy")
		return nil, false
	}
	defer s.releaseWorktreeWrite(target, owner)
	store, err := autonomousStoreForState(a.autonomousStateDir())
	if err != nil || store.PrivilegedDisabled {
		worktreeError(w, 403, "privileged_disabled")
		return nil, false
	}
	p, err := s.pinCheckout(ctx, main, current)
	if err != nil {
		worktreeError(w, 409, "worktree_identity_changed")
		return nil, false
	}
	defer p.close()
	if !p.lock() {
		worktreeError(w, 409, "worktree_busy")
		return nil, false
	}
	return a.createPinned(ctx, w, p, target, sha, store.StopGeneration)
}

func (a *webApp) createPinned(ctx context.Context, w http.ResponseWriter, p *wtPin, target, sha string, generation uint64) ([]wtRisk, bool) {
	s, main, current := a.studio, p.main, p.tree
	risks, err := creationRisks(ctx, current.Path, sha)
	if err != nil || prExternalDrivers(ctx, current.Path) {
		writeJSONStatus(w, 409, map[string]any{"error": "inventory_unknown", "conflicts": risks})
		return nil, false
	}
	unlock, ok := a.worktreePermit(generation)
	if !ok {
		worktreeError(w, 403, "privileged_disabled")
		return nil, false
	}
	defer unlock()
	if isForbiddenBrowsePath(target, s.stateDir) || withinDir(s.stateDir, target) || !p.prepare(target) {
		worktreeError(w, 403, "unmanaged_worktree")
		return nil, false
	}
	branch := "tongtou/" + filepath.Base(target)
	if !p.verify(ctx) || !absentWorktree(target) {
		worktreeError(w, 409, "worktree_identity_changed")
		return nil, false
	}
	if err := p.runMutation(ctx, "worktree", "add", "-b", branch, "--", target, sha); err != nil {
		mutationError(w, err, "worktree_add_failed")
		return nil, false
	}
	added, err := s.pinCheckout(ctx, main, worktreeInfo{Path: target, Branch: branch, Head: sha})
	if err != nil {
		worktreeError(w, 409, "recovery_required")
		return nil, false
	}
	defer added.close()
	if !p.stable() {
		worktreeError(w, 409, "recovery_required")
		return nil, false
	}
	return risks, true
}

func absentWorktree(dir string) bool {
	_, err := os.Lstat(dir)
	return os.IsNotExist(err)
}

func (p *wtPin) merged(ctx context.Context) string {
	shallow, err := worktreeGit(ctx, p.main.Path, "rev-parse", "--is-shallow-repository")
	if err != nil || shallow != "false" {
		return "merge_unknown"
	}
	_, err = worktreeGit(ctx, p.main.Path, "merge-base", "--is-ancestor", p.tree.Head, p.main.Head)
	if err == nil {
		return ""
	}
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "worktree_unmerged"
	}
	return "merge_unknown"
}

func (p *wtPin) clean(ctx context.Context, w http.ResponseWriter) bool {
	dir := p.tree.Path
	inv, err := inventoryWorktree(ctx, dir)
	if err != nil || prExternalDrivers(ctx, dir) {
		worktreeError(w, 409, "inventory_unknown")
		return false
	}
	if !inv.exactDisk(ctx, dir) {
		writeJSONStatus(w, 409, map[string]any{"error": "worktree_dirty", "conflicts": inv.risks(wtInventory{})})
		return false
	}
	if dirty, err := worktreeDirty(ctx, dir); err != nil || dirty {
		worktreeError(w, 409, "worktree_dirty")
		return false
	}
	if code := p.merged(ctx); code != "" {
		worktreeError(w, 409, code)
		return false
	}
	return true
}

func (a *webApp) removeWorktree(ctx context.Context, w http.ResponseWriter, main, tree worktreeInfo, online bool) bool {
	if !allowWorktreeCapability(w) {
		return false
	}
	s := a.studio
	owner := "worktree-remove-" + rand.Text()
	if !s.tryAcquireWorktreeWrite(tree.Path, owner) {
		worktreeError(w, 409, "worktree_busy")
		return false
	}
	defer s.releaseWorktreeWrite(tree.Path, owner)
	store, err := autonomousStoreForState(a.autonomousStateDir())
	if err != nil || store.PrivilegedDisabled {
		worktreeError(w, 403, "privileged_disabled")
		return false
	}
	if tree.Main || tree.Protected || tree.Current || !tree.Managed {
		worktreeError(w, 403, "protected_worktree")
		return false
	}
	p, err := s.pinCheckout(ctx, main, tree)
	if err != nil {
		worktreeError(w, 403, "unmanaged_worktree")
		return false
	}
	defer p.close()
	if !p.lock() {
		worktreeError(w, 409, "worktree_busy")
		return false
	}
	if !p.clean(ctx, w) {
		return false
	}
	proof, code := p.proof(ctx, s.stateDir, online)
	if code != "" {
		worktreeError(w, 409, code)
		return false
	}
	return a.removePinned(ctx, w, p, proof, store.StopGeneration)
}

func (a *webApp) removePinned(ctx context.Context, w http.ResponseWriter, p *wtPin, proof removalProof, generation uint64) bool {
	s := a.studio
	if !p.verify(ctx) {
		worktreeError(w, 409, "worktree_identity_changed")
		return false
	}
	if !p.clean(ctx, w) {
		return false
	}
	unlock, ok := a.worktreePermit(generation)
	if !ok {
		worktreeError(w, 403, "privileged_disabled")
		return false
	}
	defer unlock()
	if !p.verify(ctx) {
		worktreeError(w, 409, "worktree_identity_changed")
		return false
	}
	if code := proof.validate(ctx, s.stateDir, p); code != "" {
		worktreeError(w, 409, code)
		return false
	}
	if !a.detachWorktree(ctx, w, p) {
		return false
	}
	if err := p.cleanupWorktreeBranch(ctx, s.stateDir, proof); err != nil {
		w.Header().Set("X-Tongtou-Ref-Retained", "true")
		if errors.Is(err, errWTChanged) {
			writeJSONStatus(w, 409, map[string]any{"error": errWTChanged.Error(), "worktree_removed": true, "ref_retained": true})
			return false
		}
	}
	return true
}

func mutationError(w http.ResponseWriter, err error, code string) {
	if errors.Is(err, errWTChanged) {
		code = errWTChanged.Error()
	}
	worktreeError(w, 409, code)
}

func (a *webApp) detachWorktree(ctx context.Context, w http.ResponseWriter, p *wtPin) bool {
	s := a.studio
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.worktreeBoundLocked(p.tree.Path) || a.runner != nil && a.runner.tabSelected(p.tree.Path) {
		worktreeError(w, 403, "protected_worktree")
		return false
	}
	if !p.stable() {
		worktreeError(w, 409, "worktree_identity_changed")
		return false
	}
	if err := p.runMutation(ctx, "worktree", "remove", "--", p.tree.Path); err != nil {
		mutationError(w, err, "worktree_remove_failed")
		return false
	}
	if !absentWorktree(p.tree.Path) {
		worktreeError(w, 409, "recovery_required")
		return false
	}
	return true
}

// The checkout and admin files must now be gone. Check the retained parent
// descriptors, registration, both tips and PR proof again before the ref CAS.
func (p *wtPin) cleanupWorktreeBranch(ctx context.Context, state string, proof removalProof) error {
	if !p.parentsStable() {
		return errWTChanged
	}
	raw, err := worktreeGit(ctx, p.main.Path, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	trees, err := parseWorktreeList(raw, p.main.Path)
	if err != nil || len(trees) == 0 || !sameTip(trees[0], p.main) {
		return errWTChanged
	}
	for _, t := range trees {
		if t.Branch == p.tree.Branch || t.Path == p.tree.Path {
			return errWTChanged
		}
	}
	if p.merged(ctx) != "" || proof.validate(ctx, state, p) != "" {
		return errors.New("ref_retained")
	}
	if !p.verifyTip(ctx, p.main) || !absentWorktree(p.tree.Path) || !p.parentsStable() {
		return errWTChanged
	}
	return p.runMutation(ctx, "update-ref", "--no-deref", "-d", "refs/heads/"+p.tree.Branch, p.tree.Head)
}
