package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

type sessionCred struct {
	apiKey     string
	model      string
	inKeychain bool
}

type studioState struct {
	worktreePaths        sync.Map // path_id -> canonical directory
	mu                   sync.RWMutex
	runMu                sync.RWMutex // leaf mutex for seatCancels, activeThreadRuns, busySeats, busyWorktrees (zero disk I/O)
	stateDir             string
	workspace            string
	creds                map[string]sessionCred
	usage                map[string]providerRuntimeUsage
	vault                keyVaultBackend
	threads              []*studioThread
	threadsUnavailable   bool
	pendingSessions      map[string]string
	collabRulesDelivered map[string]bool // thread|session; missing replays role rules once
	sessionEpoch         map[string]uint64
	streamSem            chan struct{}
	seatCancels          map[string]context.CancelFunc
	activeThreadRuns     map[string]int
	swapBriefs           map[string]string
	peerBridges          map[string]*peerBridgeSession
	threadClearSeq       map[string]map[string]uint64
	busySeats            map[string]string
	busyWorktrees        map[string]string
}

func newStudioState(worktree, stateDir string) *studioState {
	if stateDir != "" {
		if realState, err := filepath.EvalSymlinks(stateDir); err == nil && realState != "" {
			stateDir = realState
		}
	}
	st := &studioState{
		stateDir:         stateDir,
		workspace:        storedWorktree(worktree),
		creds:            make(map[string]sessionCred),
		usage:            make(map[string]providerRuntimeUsage),
		pendingSessions:  make(map[string]string),
		streamSem:        make(chan struct{}, 4),
		seatCancels:      make(map[string]context.CancelFunc),
		activeThreadRuns: make(map[string]int),
		swapBriefs:       make(map[string]string),
		peerBridges:      make(map[string]*peerBridgeSession),
		threadClearSeq:   make(map[string]map[string]uint64),
		busySeats:        make(map[string]string),
		busyWorktrees:    make(map[string]string),
	}
	if worktree == "" {
		if cwd, err := os.Getwd(); err == nil {
			if real, err := filepath.EvalSymlinks(cwd); err == nil {
				st.workspace, _ = st.boundWorkspace(real)
			}
		}
	}
	st.loadThreadsFromDisk()
	for _, th := range st.threads {
		recheckStoredBallots(th, st.stateDir)
	}
	return st
}

// Defaults and saved bindings must still identify the same project.
func (s *studioState) boundWorkspace(raw string) (string, bool) {
	dir, err := s.validateWorkspacePath(raw)
	if err != nil || dir == "" || raw != strings.TrimSpace(raw) || !canonicalSelection(raw, dir) {
		return "", false
	}
	return dir, true
}

func withinDir(target, base string) bool {
	if target == "" || base == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	return err == nil && (rel == "." || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)))
}

func (s *studioState) getWorkspace() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.workspace
}

// studioBoundWorktreeLocked resolves a server-side binding while the caller holds s.mu.
// The displayed worktree is a precondition for requests from a drawer.
func (s *studioState) studioBoundWorktreeLocked(r *http.Request) (string, int, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["worktree"]) > 1 || len(query["thread_id"]) > 1 {
		return "", http.StatusBadRequest, errors.New("invalid workspace binding query")
	}
	bound := s.workspace
	if id := query.Get("thread_id"); id != "" {
		found := false
		for _, thread := range s.threads {
			if thread.ID == id {
				found = true
				if thread.Worktree != "" {
					bound = thread.Worktree
				}
				break
			}
		}
		if !found {
			return "", http.StatusConflict, errors.New("thread is no longer available; refresh the workspace")
		}
	}
	resolved, ok := s.boundWorkspace(bound)
	if !ok {
		return "", http.StatusConflict, errors.New("bound workspace is unavailable; rebind the workspace")
	}
	if displayed, ok := s.worktreeRef(query.Get("worktree")); !ok || displayed != "" && displayed != resolved {
		return "", http.StatusConflict, errors.New("worktree does not match the bound workspace; refresh the workspace")
	}
	return resolved, http.StatusOK, nil
}

func isHomeRootDir(resolved string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	cleanHome := filepath.Clean(home)
	if rh, rerr := filepath.EvalSymlinks(cleanHome); rerr == nil {
		cleanHome = filepath.Clean(rh)
	}
	return filepath.Clean(resolved) == cleanHome
}

func (s *studioState) resolveSafeWorktree(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return s.getWorkspace()
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return s.getWorkspace()
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return s.getWorkspace()
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() || isHomeRootDir(resolved) || isForbiddenBrowsePath(resolved, s.stateDir) ||
		withinDir(resolved, s.stateDir) || withinDir(s.stateDir, resolved) {
		return s.getWorkspace()
	}
	return resolved
}

func (s *studioState) validateWorkspacePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if raw == "~" {
				raw = home
			} else {
				raw = filepath.Join(home, raw[2:])
			}
		}
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", errors.New("invalid workspace path")
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", errors.New("workspace directory does not exist")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", errors.New("workspace must be a directory")
	}
	if resolved == filepath.Dir(resolved) {
		return "", errors.New("select a project folder below the filesystem root")
	}
	if isHomeRootDir(resolved) {
		return "", errors.New("refusing to bind user home root directory directly; select a specific project subfolder")
	}
	if isForbiddenBrowsePath(resolved, s.stateDir) || withinDir(resolved, s.stateDir) || withinDir(s.stateDir, resolved) {
		return "", errors.New("workspace cannot overlap private credential or tongtou state directory")
	}
	return resolved, nil
}

func (s *studioState) setWorkspace(raw string) (string, error) {
	resolved, err := s.validateWorkspacePath(raw)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.workspace = resolved
	s.mu.Unlock()
	return resolved, nil
}

func (s *studioState) lookupKey(preset adapter.OpenAICompatPreset) (key, source, model string) {
	s.mu.RLock()
	c, ok := s.creds[preset.Name]
	s.mu.RUnlock()
	model = preset.DefaultModel
	if ok && c.model != "" {
		model = c.model
	}
	if ok && c.apiKey != "" {
		if c.inKeychain {
			return c.apiKey, "keychain", model
		}
		return c.apiKey, "session", model
	}
	if preset.APIKeyEnv != "" {
		if v, exists := os.LookupEnv(preset.APIKeyEnv); exists {
			v = strings.TrimSpace(v)
			if v != "" && !strings.ContainsAny(v, " \t\n\r") {
				return v, "env", model
			}
		}
	}
	return "", "", model
}

func (s *studioState) setKey(name, apiKey, model string, persistKeychain bool) error {
	if _, ok := lookupStudioHTTPPreset(name); !ok {
		return errors.New("unknown provider preset")
	}
	apiKey = strings.TrimSpace(apiKey)
	model = strings.TrimSpace(model)
	if apiKey != "" && strings.ContainsAny(apiKey, " \t\n\r") {
		return errors.New("API key cannot contain whitespace")
	}
	if model != "" && !modelName.MatchString(model) {
		return errors.New("invalid model name")
	}
	s.mu.RLock()
	v := s.vault
	prev := s.creds[name]
	s.mu.RUnlock()

	secretToStore := apiKey
	if secretToStore == "" {
		secretToStore = prev.apiKey
	}
	storedInKC := false
	if persistKeychain && secretToStore != "" {
		if v == nil || !v.Supported() {
			return errors.New("OS keychain unavailable on this host")
		}
		if err := v.Put(name, secretToStore); err != nil {
			return err
		}
		storedInKC = true
	} else if !persistKeychain && prev.inKeychain && v != nil && v.Supported() {
		_ = v.Delete(name)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.creds[name]
	if apiKey != "" {
		cur.apiKey = apiKey
	}
	if model != "" {
		cur.model = model
	}
	cur.inKeychain = storedInKC
	s.creds[name] = cur
	s.rotateCredLocked(name)
	s.saveKeychainIndexLocked()
	return nil
}

func (s *studioState) clearKey(name string) {
	s.mu.Lock()
	v := s.vault
	wasKC := s.creds[name].inKeychain
	delete(s.creds, name)
	s.rotateCredLocked(name)
	s.saveKeychainIndexLocked()
	s.mu.Unlock()
	if wasKC && v != nil && v.Supported() {
		_ = v.Delete(name)
	}
}

func (a *webApp) registerStudio(mux webRoutes) {
	mux.HandleFunc("GET /api/v1/models", a.serveModels)
	mux.HandleFunc("GET /api/v1/lineup", a.serveLineup)
	mux.HandleFunc("GET /api/v1/charter", a.serveCharter)
	mux.HandleFunc("POST /api/v1/seat/swap", a.serveSeatSwap)
	mux.HandleFunc("GET /api/v1/quotas", a.serveQuotas)
	mux.HandleFunc("POST /api/v1/session/keys", a.serveSetSessionKey)
	mux.HandleFunc("DELETE /api/v1/session/keys", a.serveClearSessionKey)
	mux.HandleFunc("GET /api/v1/security/selfcheck", a.serveSecuritySelfCheck)
	mux.HandleFunc("POST /api/v1/security/panic-wipe", a.servePanicWipeKeys)
	mux.HandleFunc("GET /api/v1/workspace", a.serveWorkspace)
	mux.HandleFunc("POST /api/v1/workspace", a.serveSetWorkspace)
	mux.HandleFunc("POST /api/v1/workspace/revert", a.serveWorkspaceRevert)
	mux.HandleFunc("GET /api/v1/studio/git/hunks", a.serveWorkspaceHunks)
	mux.HandleFunc("POST /api/v1/studio/git/hunk/revert", a.serveWorkspaceHunkRevert)
	mux.HandleFunc("POST /api/v1/studio/editor/open", a.serveEditorOpen)
	mux.HandleFunc("GET /api/v1/workspace/files", a.serveWorkspaceFiles)
	mux.HandleFunc("GET /api/v1/workspace/browse", a.serveWorkspaceBrowse)
	mux.HandleFunc("GET /api/v1/ledger/unclosed", a.serveUnclosed)
	mux.HandleFunc("POST /api/v1/ledger/pending", a.servePending)
	mux.HandleFunc("POST /api/v1/ledger/seat-report", a.serveSeatReport)
	mux.HandleFunc("GET /api/v1/threads", a.serveThreads)
	mux.HandleFunc("GET /api/v1/threads/get", a.serveThreadGet)
	mux.HandleFunc("POST /api/v1/threads/delete", a.serveThreadDelete)
	mux.HandleFunc("POST /api/v1/threads/clear-seat", a.serveThreadClearSeat)
	mux.HandleFunc("POST /api/v1/stream", a.serveStream)
	mux.HandleFunc("POST /api/v1/stream/stop", a.serveStopSeat)
	mux.HandleFunc("POST /api/v1/crossexam", a.serveCrossExam)
	mux.HandleFunc("POST /api/v1/handoff", a.serveHandoff)
	mux.HandleFunc("POST /api/v1/synthesize", a.serveSynthesize)
	mux.HandleFunc("POST /api/v1/decompose", a.serveDecompose)
	mux.HandleFunc("POST /api/v1/lifecycle/close-step", a.serveCloseStep)
}

func (a *webApp) serveModels(w http.ResponseWriter, r *http.Request) {
	if scan := r.URL.Query()["rescan"]; r.Method == http.MethodGet && len(scan) == 1 && scan[0] == "1" && onlyHeader(r, "X-Tongtou-User-Initiated") == "1" {
		refreshOfficialCLISnapshots(r.Context(), "")
	}
	snippets, _ := a.mcpSnippets()
	jsonReply(w, map[string]any{
		"models":             a.studio.models(),
		"lineup":             a.studio.lineupCatalog(),
		"workspace":          a.studio.rememberWorktree(a.studio.getWorkspace()),
		"keychain_supported": a.studio.keychainSupported(),
		"mcp":                snippets,
		"guidance":           sharedGuidanceLines(),
	})
}

func (a *webApp) serveSetSessionKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider        string `json:"provider"`
		APIKey          string `json:"api_key"`
		Model           string `json:"model"`
		PersistKeychain bool   `json:"persist_keychain,omitempty"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := a.studio.setKey(in.Provider, in.APIKey, in.Model, in.PersistKeychain); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "provider": in.Provider, "models": a.studio.models()})
}

func (a *webApp) serveClearSessionKey(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("provider"))
	if name == "" {
		http.Error(w, "provider required", 400)
		return
	}
	a.studio.clearKey(name)
	jsonReply(w, map[string]any{"ok": true, "models": a.studio.models()})
}

type workspaceFile struct {
	Status string `json:"status"`
	Path   string `json:"path"`
}

func inspectWorkspaceGit(ctx context.Context, dir string) map[string]any {
	resp := map[string]any{
		"path_id": "",
		"name":    filepath.Base(dir),
		"is_git":  false,
		"branch":  "",
		"files":   []workspaceFile{},
		"diff":    "",
	}
	if dir == "" {
		resp["name"] = ""
		return resp
	}
	resp["path_id"] = wtDisplayID(dir)
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	runGit := func(args ...string) (string, error) {
		out, err := gitOneShot(tctx, dir, nil, args...)
		return string(out), err
	}
	branch, err := runGit("rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return resp
	}
	resp["is_git"] = true
	resp["branch"] = strings.TrimSpace(branch)
	if st, err := runGit("status", "--porcelain=v1", "-uall"); err == nil {
		var files []workspaceFile
		for _, line := range strings.Split(st, "\n") {
			if len(line) < 4 {
				continue
			}
			files = append(files, workspaceFile{
				Status: strings.TrimSpace(line[:2]),
				Path:   strings.TrimSpace(line[3:]),
			})
			if len(files) >= 60 {
				break
			}
		}
		resp["files"] = files
	}
	if diff, err := runGit("diff", "--no-ext-diff", "--no-textconv", "--no-color"); err == nil {
		diffCut := false
		if len(diff) > 128<<10 {
			diffCut = true
			diff = diff[:128<<10] + "\n[TRUNCATED diff at 128 KiB]"
		}
		resp["diff_incomplete"] = diffCut
		resp["diff"] = redact.RedactCrashText(strings.ReplaceAll(diff, dir, "[workspace]"))
	}
	return resp
}

func (a *webApp) serveWorkspace(w http.ResponseWriter, r *http.Request) {
	q, ok := a.studio.selectionQuery(w, r)
	if !ok {
		return
	}
	q = strings.TrimSpace(q)
	if q != "" {
		dir, err := a.studio.validateWorkspacePath(q)
		if err != nil || dir == "" {
			http.Error(w, "requested workspace directory is unavailable", http.StatusNotFound)
			return
		}
		if !canonicalSelection(q, dir) {
			worktreeError(w, 409, "worktree_identity_changed")
			return
		}
		a.workspaceSelection(w, r, dir, "", true, false)
		return
	}
	dir := a.studio.resolveSafeWorktree("")
	reply := inspectWorkspaceGit(r.Context(), dir)
	reply["path_id"] = a.studio.rememberWorktree(dir)
	jsonReply(w, reply)
}

func (a *webApp) serveSetWorkspace(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path     string `json:"path"`
		PathID   string `json:"path_id"`
		TabOnly  bool   `json:"tab_only,omitempty"`
		ThreadID string `json:"thread_id,omitempty"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	raw, ok := a.studio.selectionPath(w, in.PathID, in.Path)
	if !ok {
		return
	}
	if strings.TrimSpace(raw) == "" {
		http.Error(w, "workspace folder path is required", http.StatusBadRequest)
		return
	}
	dir, err := a.studio.validateWorkspacePath(raw)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if !canonicalSelection(raw, dir) {
		worktreeError(w, 409, "worktree_identity_changed")
		return
	}
	a.workspaceSelection(w, r, dir, in.ThreadID, in.TabOnly, true)
}
