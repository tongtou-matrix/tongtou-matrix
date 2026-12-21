package main

import (
	"context"
	"crypto/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Plain directories are valid workspaces. A stale managed path, a linked
// checkout, or a failed Git probe must not fall back to a plain directory.
func canonicalSelection(raw, dir string) bool {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		raw = filepath.Join(home, raw[2:])
	}
	absolute, err := packAbsolute(raw)
	return err == nil && absolute == dir
}

func inManagedRoot(dir string) bool {
	return strings.Contains(strings.ToLower(filepath.ToSlash(dir))+"/", "/.tongtou-worktrees/")
}

func (s *studioState) pinWorkspace(ctx context.Context, dir string) (*wtPin, error) {
	trees, err := s.worktreeSnapshot(ctx, dir)
	if err != nil {
		return nil, errWTChanged
	}
	if len(trees) == 0 {
		if inManagedRoot(dir) || !absentWorktree(filepath.Join(dir, ".git")) {
			return nil, errWTChanged
		}
		p := &wtPin{files: make(map[string]*os.File)}
		if !p.hold(dir, true) {
			p.close()
			return nil, errWTChanged
		}
		return p, nil
	}
	for _, tree := range trees {
		if !tree.Current {
			continue
		}
		if inManagedRoot(dir) && (tree.Main || tree.Path != dir) {
			break
		}
		p, err := s.pinCheckout(ctx, trees[0], tree)
		if err != nil {
			return nil, err
		}
		if !p.hold(dir, true) {
			p.close()
			return nil, errWTChanged
		}
		return p, nil
	}
	return nil, errWTChanged
}

func (p *wtPin) stillBound(ctx context.Context, dir string) bool {
	if p.main.Path == "" {
		return p.stable() && absentWorktree(filepath.Join(dir, ".git"))
	}
	return p.verify(ctx)
}

func (s *studioState) validSelection(ctx context.Context, dir string) bool {
	p, err := s.pinWorkspace(ctx, dir)
	if err != nil {
		return false
	}
	defer p.close()
	return p.stillBound(ctx, dir)
}

func (s *studioState) selectionRisks(ctx context.Context, from string, to *wtPin) ([]wtRisk, error) {
	if to.tree.Path == "" {
		return nil, nil
	}
	dst, err := inventoryWorktree(ctx, to.tree.Path)
	if err != nil {
		return nil, err
	}
	if from == "" || from == to.tree.Path {
		return dst.risks(wtInventory{}), nil
	}
	source, err := s.pinWorkspace(ctx, from)
	if err != nil {
		return nil, err
	}
	defer source.close()
	if source.tree.Path == "" {
		return dst.risks(wtInventory{}), nil
	}
	src, err := inventoryWorktree(ctx, source.tree.Path)
	if err != nil || !source.stillBound(ctx, from) {
		return nil, errWTChanged
	}
	return append(src.risks(dst), dst.risks(src)...), nil
}

func (s *studioState) binding(id string) (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if th := s.findThreadLocked(id); id != "" && th != nil && th.Worktree != "" {
		return s.workspace, th.Worktree
	}
	return s.workspace, s.workspace
}

// Publish only after the original binding, checkout and target lease have
// survived inspection. A failed thread save leaves the default unchanged.
func (s *studioState) publishBinding(id, dir, workspace, source string, tab bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace != workspace {
		return false
	}
	if id != "" {
		if s.hasActiveRun(id) {
			return false
		}
		for i, th := range s.threads {
			if th.ID != id {
				continue
			}
			if th.Worktree != source && !(th.Worktree == "" && source == workspace) {
				return false
			}
			updated := *th
			updated.Worktree = dir
			next := append([]*studioThread(nil), s.threads...)
			next[i] = &updated
			if s.saveThreadsCandidateLockedWithTarget(next, id, "") != nil {
				return false
			}
			break
		}
	}
	if !tab || workspace == "" {
		s.workspace = dir
	}
	return true
}

func (a *webApp) workspaceSelection(w http.ResponseWriter, r *http.Request, dir, id string, tab, bind bool) {
	s := a.studio
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	id = strings.TrimSpace(id)
	workspace, source := s.binding(id)
	if bind {
		owner := "worktree-bind-" + rand.Text()
		if !s.tryAcquireWorktreeWrite(dir, owner) {
			worktreeError(w, 409, "worktree_busy")
			return
		}
		defer s.releaseWorktreeWrite(dir, owner)
	}
	p, err := s.pinWorkspace(ctx, dir)
	if err != nil {
		worktreeError(w, 409, "worktree_identity_changed")
		return
	}
	defer p.close()
	risks, err := s.selectionRisks(ctx, source, p)
	if err != nil {
		worktreeError(w, 409, "inventory_unknown")
		return
	}
	if p.tree.Path != "" && prExternalDrivers(ctx, p.tree.Path) {
		worktreeError(w, 409, "inventory_unknown")
		return
	}
	root, err := p.files[dir].Stat()
	if err != nil {
		worktreeError(w, 409, "worktree_identity_changed")
		return
	}
	reply := inspectWorkspaceGit(ctx, dir)
	if ctx.Err() != nil || !p.stillBound(ctx, dir) || bind && !s.publishBinding(id, dir, workspace, source, tab) {
		worktreeError(w, 409, "worktree_identity_changed")
		return
	}
	if bind && a.runner != nil {
		a.runner.rememberTab(dir, root)
	}
	reply["path_id"] = s.rememberWorktree(dir)
	reply["conflicts"] = risks
	jsonReply(w, reply)
}
