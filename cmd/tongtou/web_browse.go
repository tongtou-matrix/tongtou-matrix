package main

import (
	"crypto/rand"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

type browseDirEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsGit bool   `json:"is_git"`
}

type browseRootShortcut struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

func isForbiddenBrowsePath(cand, stateDir string) bool {
	if cand == "" {
		return true
	}
	clean := filepath.Clean(cand)
	if rc, rerr := filepath.EvalSymlinks(clean); rerr == nil {
		clean = filepath.Clean(rc)
	}
	if stateDir != "" {
		sc := filepath.Clean(stateDir)
		if rsc, serr := filepath.EvalSymlinks(sc); serr == nil {
			sc = filepath.Clean(rsc)
		}
		if clean == sc || strings.HasPrefix(clean, sc+string(filepath.Separator)) || strings.HasPrefix(sc, clean+string(filepath.Separator)) {
			// Note: home itself can contain stateDir (~/.tongtou), so allow listing home in browse while refusing binding home as workspace
			if home, herr := os.UserHomeDir(); herr != nil || (clean != filepath.Clean(home)) {
				if clean == sc || strings.HasPrefix(clean, sc+string(filepath.Separator)) {
					return true
				}
			} else if clean == sc {
				return true
			}
		}
	}
	lower := strings.ToLower(filepath.ToSlash(clean))
	for _, seg := range []string{
		"/.ssh", "/.aws", "/.gnupg", "/.kube", "/.docker",
		"/.tongtou", "/.config/tongtou", "/.config/gcloud",
		"/.gemini", "/.codex", "/.grok", "/.claude",
		"/library/keychains",
	} {
		if strings.HasSuffix(lower, seg) || strings.Contains(lower, seg+"/") {
			return true
		}
	}
	return false
}

func (a *webApp) serveWorkspaceBrowse(w http.ResponseWriter, r *http.Request) {
	reqDir, ok := a.studio.worktreeRef(r.URL.Query().Get("dir"))
	if !ok {
		worktreeError(w, 409, "worktree_identity_changed")
		return
	}
	home, _ := os.UserHomeDir()
	base := reqDir
	if base == "" {
		if cur := a.studio.getWorkspace(); cur != "" {
			base = filepath.Dir(filepath.Clean(cur))
		}
	}
	if base == "" {
		base = home
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		http.Error(w, "invalid directory", http.StatusBadRequest)
		return
	}
	realBase, rerr := filepath.EvalSymlinks(absBase)
	if rerr != nil {
		http.Error(w, "directory not accessible", http.StatusBadRequest)
		return
	}
	if isForbiddenBrowsePath(absBase, a.state.dir) || isForbiddenBrowsePath(realBase, a.state.dir) {
		http.Error(w, "refusing to browse protected credential directory", http.StatusForbidden)
		return
	}
	absBase = realBase
	st, err := os.Stat(absBase)
	if err != nil || !st.IsDir() {
		http.Error(w, "directory not accessible", http.StatusBadRequest)
		return
	}

	entries, _ := os.ReadDir(absBase)
	dirs := make([]browseDirEntry, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(absBase, name)
		info, ierr := os.Lstat(full)
		if ierr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if isForbiddenBrowsePath(full, a.state.dir) {
			continue
		}
		_, gitErr := os.Lstat(filepath.Join(full, ".git"))
		dirs = append(dirs, browseDirEntry{
			Name:  name,
			Path:  full,
			IsGit: gitErr == nil,
		})
		if len(dirs) >= 120 {
			break
		}
	}
	sort.Slice(dirs, func(i, j int) bool {
		if dirs[i].IsGit != dirs[j].IsGit {
			return dirs[i].IsGit
		}
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})

	var roots []browseRootShortcut
	if home != "" {
		candidates := []browseRootShortcut{
			{Label: "Home", Path: home},
			{Label: "Desktop", Path: filepath.Join(home, "Desktop")},
			{Label: "Projects", Path: filepath.Join(home, "Desktop", "Projects")},
			{Label: "projects2", Path: filepath.Join(home, "Desktop", "projects2")},
			{Label: "Developer", Path: filepath.Join(home, "Developer")},
		}
		for _, c := range candidates {
			if fi, cerr := os.Stat(c.Path); cerr == nil && fi.IsDir() && !isForbiddenBrowsePath(c.Path, a.state.dir) {
				roots = append(roots, c)
			}
		}
	}
	parent := filepath.Dir(absBase)
	if parent == absBase || isForbiddenBrowsePath(parent, a.state.dir) {
		parent = ""
	}
	jsonReply(w, map[string]any{
		"current": absBase,
		"parent":  parent,
		"roots":   roots,
		"dirs":    dirs,
	})
}

func (a *webApp) serveThreadClearSeat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID string `json:"thread_id"`
		Role     string `json:"role"`
	}
	if !readJSON(w, r, &in) || strings.TrimSpace(in.Role) == "" {
		http.Error(w, "role required", http.StatusBadRequest)
		return
	}
	tid := strings.TrimSpace(in.ThreadID)
	role := strings.TrimSpace(in.Role)
	if !validSeatRoleSet[role] || (tid != "" && (len(tid) > 40 || !strings.HasPrefix(tid, "th-") || !cliSessionIDRe.MatchString(tid))) {
		http.Error(w, "invalid thread or seat", http.StatusBadRequest)
		return
	}
	// Reserve the same slot as a stream through persistence. A separate
	// busy check would let a new turn start before the clear commits.
	if tid != "" {
		owner := "clear-" + rand.Text()
		if !a.studio.tryAcquireSeatRun(tid, role, owner) {
			http.Error(w, "seat is currently busy; stop it before clearing", http.StatusConflict)
			return
		}
		defer a.studio.releaseSeatRun(tid, role, owner)
	}
	lc, resetTurnIdx, err := a.studio.tryClearSeatContext(tid, role)
	if err != nil {
		http.Error(w, "failed to persist seat clear: "+redact.RedactCrashText(err.Error()), http.StatusInternalServerError)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "lifecycle": lc, "reset_turn_idx": resetTurnIdx})
}

func allSeatsLocalRoute(seats []streamSeatReq) bool {
	for _, st := range seats {
		r := strings.TrimSpace(st.Route)
		if !strings.HasPrefix(r, "cli:") && !strings.HasPrefix(r, "local:") && r != "sim:offline" {
			return false
		}
	}
	return true
}

func normalizeModelChoice(val, fallback string) string {
	v := strings.TrimSpace(val)
	if v == "" || strings.EqualFold(v, "default") {
		return fallback
	}
	return v
}
