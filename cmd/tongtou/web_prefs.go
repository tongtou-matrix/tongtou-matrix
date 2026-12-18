package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type webSeatPref struct {
	Route  string `json:"route"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// webPrefs stores non-secret Web workbench preferences in stateDir/web_prefs.json.
// API keys are never stored here; they live exclusively in RAM or the OS key vault.
type webPrefs struct {
	Onboarded        bool         `json:"onboarded"`
	EnabledRoutes    []string     `json:"enabled_routes"`
	PrimarySeat      *webSeatPref `json:"primary_seat,omitempty"`
	DefaultWorkspace string       `json:"default_workspace,omitempty"`
	Theme            string       `json:"theme,omitempty"`
	Locale           string       `json:"locale,omitempty"`
}

func defaultWebPrefs() webPrefs {
	return webPrefs{EnabledRoutes: []string{}}
}

func deriveModeFromSeatCount(n int) string {
	switch {
	case n <= 1:
		return "solo"
	case n == 2:
		return "duo"
	case n >= 4:
		return "quad"
	default:
		return "trio"
	}
}

func (s *studioState) prefsPath() string {
	if s == nil || s.stateDir == "" {
		return ""
	}
	return filepath.Join(s.stateDir, "web_prefs.json")
}

func normalizeWebPrefs(in webPrefs) (webPrefs, error) {
	out := webPrefs{
		Onboarded:     in.Onboarded,
		EnabledRoutes: []string{},
	}
	seen := make(map[string]bool, len(in.EnabledRoutes))
	for _, raw := range in.EnabledRoutes {
		r := strings.TrimSpace(raw)
		if r == "" || seen[r] {
			continue
		}
		if len(r) > 128 || strings.ContainsAny(r, " \t\n\r") {
			return out, errors.New("invalid route in enabled_routes")
		}
		seen[r] = true
		out.EnabledRoutes = append(out.EnabledRoutes, r)
		if len(out.EnabledRoutes) >= 64 {
			break
		}
	}
	if in.PrimarySeat != nil {
		route := strings.TrimSpace(in.PrimarySeat.Route)
		model := strings.TrimSpace(in.PrimarySeat.Model)
		effort := strings.TrimSpace(in.PrimarySeat.Effort)
		if len(route) > 128 || len(model) > 160 || len(effort) > 32 {
			return out, errors.New("invalid primary_seat field length")
		}
		if route != "" {
			out.PrimarySeat = &webSeatPref{Route: route, Model: model, Effort: effort}
		}
	}
	switch strings.TrimSpace(in.Theme) {
	case "", "light", "dark", "morandi":
		out.Theme = strings.TrimSpace(in.Theme)
	default:
		return out, errors.New("invalid theme")
	}
	switch strings.TrimSpace(in.Locale) {
	case "", "zh-CN", "en":
		out.Locale = strings.TrimSpace(in.Locale)
	default:
		return out, errors.New("invalid locale")
	}
	out.DefaultWorkspace = strings.TrimSpace(in.DefaultWorkspace)
	return out, nil
}

func (s *studioState) loadPrefs() webPrefs {
	s.mu.RLock()
	path := s.prefsPath()
	s.mu.RUnlock()
	if path == "" {
		return defaultWebPrefs()
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 64<<10 {
		return defaultWebPrefs()
	}
	f, err := os.Open(path)
	if err != nil {
		return defaultWebPrefs()
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return defaultWebPrefs()
	}
	var loaded webPrefs
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return defaultWebPrefs()
	}
	clean, err := normalizeWebPrefs(loaded)
	if err != nil {
		return defaultWebPrefs()
	}
	return clean
}

func (s *studioState) savePrefs(in webPrefs) (webPrefs, error) {
	clean, err := normalizeWebPrefs(in)
	if err != nil {
		return clean, err
	}
	if clean.DefaultWorkspace != "" {
		resolved, werr := s.validateWorkspacePath(clean.DefaultWorkspace)
		if werr != nil {
			return clean, werr
		}
		clean.DefaultWorkspace = resolved
	}
	raw, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return clean, err
	}
	raw = append(raw, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.prefsPath()
	if path == "" {
		return clean, nil
	}
	if info, err := os.Lstat(path); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return clean, errors.New("prefs target is not a regular file")
	}
	tmp, err := os.CreateTemp(s.stateDir, ".web-prefs-*.tmp")
	if err != nil {
		return clean, err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0600); err != nil {
		cleanup()
		return clean, err
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return clean, err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return clean, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return clean, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return clean, err
	}
	return clean, nil
}

func (a *webApp) serveGetPrefs(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, a.studio.loadPrefs())
}

func (a *webApp) servePutPrefs(w http.ResponseWriter, r *http.Request) {
	var in webPrefs
	if !readJSON(w, r, &in) {
		return
	}
	saved, err := a.studio.savePrefs(in)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if saved.DefaultWorkspace != "" && a.studio.getWorkspace() == "" {
		_, _ = a.studio.setWorkspace(saved.DefaultWorkspace)
	}
	jsonReply(w, saved)
}

func (s *studioState) setThreadActiveSeats(threadID string, seats []streamSeatReq) error {
	if len(seats) == 0 || len(seats) > 4 {
		return errors.New("1 to 4 seats required")
	}
	if err := validateSeatReqs(seats, true); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, orig := range s.threads {
		if orig.ID != threadID {
			continue
		}
		cp := *orig
		cp.ActiveSeats = append([]streamSeatReq(nil), seats...)
		cp.Mode = deriveModeFromSeatCount(len(seats))
		next := append([]*studioThread(nil), s.threads...)
		next[i] = &cp
		return s.saveThreadsCandidateLockedWithTarget(next, orig.ID, "")
	}
	return errors.New("thread not found")
}

func (a *webApp) serveThreadSeats(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID string          `json:"thread_id"`
		Seats    []streamSeatReq `json:"seats"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.ThreadID) == "" {
		http.Error(w, "thread_id required", http.StatusBadRequest)
		return
	}
	if err := a.studio.setThreadActiveSeats(strings.TrimSpace(in.ThreadID), in.Seats); err != nil {
		code := http.StatusBadRequest
		if err.Error() == "thread not found" {
			code = http.StatusNotFound
		}
		http.Error(w, err.Error(), code)
		return
	}
	jsonReply(w, map[string]any{"ok": true})
}
