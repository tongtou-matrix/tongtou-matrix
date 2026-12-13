package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

type studioModel struct {
	Route          string   `json:"route"`
	Name           string   `json:"name"`
	Label          string   `json:"label"`
	Group          string   `json:"group"` // "cli" | "api" | "local" | "simulated"
	Provider       string   `json:"provider"`
	Vendor         string   `json:"vendor"`
	DefaultModel   string   `json:"default_model"`
	ActiveModel    string   `json:"active_model"`
	ModelChoices   []string `json:"model_choices,omitempty"`
	Host           string   `json:"host,omitempty"`
	APIKeyEnv      string   `json:"api_key_env,omitempty"`
	Installed      bool     `json:"installed"`
	KeyConfigured  bool     `json:"key_configured"`
	KeySource      string   `json:"key_source,omitempty"` // "session" | "env" | "cli" | "local" | ""
	Ready          bool     `json:"ready"`
	InstallCommand string   `json:"install_command,omitempty"`
	InstallURL     string   `json:"install_url,omitempty"`
}

type sessionCred struct {
	apiKey string
	model  string
}

type studioState struct {
	mu          sync.RWMutex
	stateDir    string
	workspace   string
	creds       map[string]sessionCred
	threads     []*studioThread
	streamSem   chan struct{}
	seatCancels map[string]context.CancelFunc
}

func newStudioState(worktree, stateDir string) *studioState {
	if realState, err := filepath.EvalSymlinks(stateDir); err == nil && realState != "" {
		stateDir = realState
	}
	ws := worktree
	if ws == "" {
		if cwd, err := os.Getwd(); err == nil {
			if realCwd, err2 := filepath.EvalSymlinks(cwd); err2 == nil {
				cwd = realCwd
			}
			if isSafeDefaultWorkspace(cwd, stateDir) {
				ws = cwd
			}
		}
	}
	st := &studioState{
		stateDir:    stateDir,
		workspace:   ws,
		creds:       make(map[string]sessionCred),
		streamSem:   make(chan struct{}, 4),
		seatCancels: make(map[string]context.CancelFunc),
	}
	st.loadThreadsFromDisk()
	return st
}

func (s *studioState) registerSeatCancel(runID, role string, cancel context.CancelFunc) {
	if runID == "" || role == "" {
		return
	}
	s.mu.Lock()
	s.seatCancels[runID+":"+role] = cancel
	s.mu.Unlock()
}

func (s *studioState) clearSeatCancel(runID, role string) {
	if runID == "" || role == "" {
		return
	}
	s.mu.Lock()
	delete(s.seatCancels, runID+":"+role)
	s.mu.Unlock()
}

func (s *studioState) cancelSeat(runID, role string) bool {
	s.mu.Lock()
	fn, ok := s.seatCancels[runID+":"+role]
	delete(s.seatCancels, runID+":"+role)
	s.mu.Unlock()
	if ok && fn != nil {
		fn()
		return true
	}
	return false
}

func isSafeDefaultWorkspace(dir, stateDir string) bool {
	if dir == "" || dir == "/" {
		return false
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(dir) == filepath.Clean(home) {
		return false
	}
	return !withinDir(dir, stateDir)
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

func (s *studioState) setWorkspace(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		s.mu.Lock()
		s.workspace = ""
		s.mu.Unlock()
		return "", nil
	}
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, raw[2:])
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
	if withinDir(resolved, s.stateDir) || withinDir(s.stateDir, resolved) {
		return "", errors.New("workspace cannot overlap private tongtou state directory")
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

func (s *studioState) setKey(name, apiKey, model string) error {
	if _, ok := adapter.LookupOpenAICompatPreset(name); !ok {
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
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.creds[name]
	if apiKey != "" {
		cur.apiKey = apiKey
	}
	if model != "" {
		cur.model = model
	}
	s.creds[name] = cur
	return nil
}

func (s *studioState) clearKey(name string) {
	s.mu.Lock()
	delete(s.creds, name)
	s.mu.Unlock()
}

var cliMeta = map[string]struct {
	label   string
	vendor  string
	choices []string
}{
	"agy":    {"AGY (Antigravity)", "Google", []string{"gemini-4-neon-high", "gemini-4-carbon-high", "claude-sonnet-5-5-medium", "claude-opus-5-5-medium", "default"}},
	"grok":   {"Grok CLI", "xAI", []string{"default", "grok-4.7", "grok-4.6"}},
	"codex":  {"Codex CLI", "OpenAI", []string{"default", "gpt-6.3-astra", "o4-mini"}},
	"claude": {"Claude Code", "Anthropic", []string{"default", "sonnet", "opus"}},
	"gemini": {"Gemini CLI", "Google", []string{"default", "gemini-2.5-pro", "gemini-2.5-flash"}},
}

var apiMeta = map[string]struct {
	label   string
	vendor  string
	choices []string
}{
	"deepseek": {"DeepSeek", "DeepSeek", []string{"deepseek-chat", "deepseek-reasoner"}},
	"qwen":     {"通义千问 Qwen", "Alibaba", []string{"qwen-plus", "qwen-max", "qwen3-coder-plus"}},
	"kimi":     {"Kimi Moonshot", "Moonshot", []string{"moonshot-v1-auto", "kimi-k2-0711-preview"}},
	"glm":      {"智谱 GLM", "Zhipu", []string{"glm-4-plus", "glm-4.5"}},
	"minimax":  {"MiniMax", "MiniMax", []string{"MiniMax-M1", "MiniMax-Text-01"}},
	"doubao":   {"豆包 Doubao", "Volcengine", []string{"doubao-1-5-pro-32k", "doubao-1-5-thinking-pro"}},
	"openai":   {"OpenAI API", "OpenAI", []string{"gpt-4.1", "o4-mini", "gpt-4.1-mini"}},
	"grok":     {"xAI Grok API", "xAI", []string{"grok-4", "grok-4-fast"}},
	"gemini":   {"Gemini API", "Google", []string{"gemini-2.5-pro", "gemini-2.5-flash"}},
	"ollama":   {"本地 Ollama", "Ollama", []string{"qwen2.5-coder:14b", "deepseek-r1:14b", "llama3.2"}},
}

func (s *studioState) models() []studioModel {
	seats := collectSeats()
	out := make([]studioModel, 0, len(seats)+11)
	// Preferred CLI ordering: agy, grok, codex, claude, gemini
	seatByName := map[string]SeatReadiness{}
	for _, st := range seats {
		seatByName[st.Name] = st
	}
	for _, name := range []string{"agy", "grok", "codex", "claude", "gemini"} {
		st, ok := seatByName[name]
		if !ok {
			continue
		}
		m := cliMeta[name]
		src := ""
		if st.Installed {
			src = "cli"
		}
		defModel := "default"
		if len(m.choices) > 0 {
			defModel = m.choices[0]
		}
		out = append(out, studioModel{
			Route:          "cli:" + name,
			Name:           name,
			Label:          m.label,
			Group:          "cli",
			Provider:       st.Provider,
			Vendor:         m.vendor,
			DefaultModel:   defModel,
			ActiveModel:    defModel,
			ModelChoices:   m.choices,
			Installed:      st.Installed,
			KeyConfigured:  st.Installed,
			KeySource:      src,
			Ready:          st.Installed,
			InstallCommand: st.InstallCommand,
			InstallURL:     st.InstallURL,
		})
	}
	for _, p := range adapter.OpenAICompatPresets() {
		u, _ := url.Parse(p.BaseURL)
		m := apiMeta[p.Name]
		label, vendor, choices := p.Name, p.Provider, []string{p.DefaultModel}
		if m.label != "" {
			label, vendor, choices = m.label, m.vendor, m.choices
		}
		if p.LocalLoopback {
			_, _, active := s.lookupKey(p)
			out = append(out, studioModel{
				Route: "local:" + p.Name, Name: p.Name, Label: label, Group: "local",
				Provider: p.Provider, Vendor: vendor, DefaultModel: p.DefaultModel,
				ActiveModel: active, ModelChoices: choices, Host: u.Host,
				Installed: true, KeyConfigured: true, KeySource: "local", Ready: true,
			})
			continue
		}
		key, src, active := s.lookupKey(p)
		out = append(out, studioModel{
			Route: "api:" + p.Name, Name: p.Name, Label: label, Group: "api",
			Provider: p.Provider, Vendor: vendor, DefaultModel: p.DefaultModel,
			ActiveModel: active, ModelChoices: choices, Host: u.Host, APIKeyEnv: p.APIKeyEnv,
			KeyConfigured: key != "", KeySource: src, Ready: key != "",
		})
	}
	out = append(out, studioModel{
		Route: "sim:offline", Name: "offline", Label: "离线快速演示", Group: "simulated",
		Provider: "simulated", Vendor: "Local Demo", DefaultModel: "offline",
		ActiveModel: "offline", Installed: true, KeyConfigured: true, KeySource: "local", Ready: true,
	})
	return out
}

func (a *webApp) registerStudio(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/models", a.serveModels)
	mux.HandleFunc("POST /api/v1/session/keys", a.serveSetSessionKey)
	mux.HandleFunc("DELETE /api/v1/session/keys", a.serveClearSessionKey)
	mux.HandleFunc("GET /api/v1/workspace", a.serveWorkspace)
	mux.HandleFunc("POST /api/v1/workspace", a.serveSetWorkspace)
	mux.HandleFunc("GET /api/v1/workspace/files", a.serveWorkspaceFiles)
	mux.HandleFunc("GET /api/v1/threads", a.serveThreads)
	mux.HandleFunc("GET /api/v1/threads/get", a.serveThreadGet)
	mux.HandleFunc("POST /api/v1/threads/delete", a.serveThreadDelete)
	mux.HandleFunc("POST /api/v1/stream", a.serveStream)
	mux.HandleFunc("POST /api/v1/stream/stop", a.serveStopSeat)
	mux.HandleFunc("POST /api/v1/crossexam", a.serveCrossExam)
	mux.HandleFunc("POST /api/v1/synthesize", a.serveSynthesize)
}

func (a *webApp) serveModels(w http.ResponseWriter, r *http.Request) {
	snippets, _ := a.mcpSnippets()
	jsonReply(w, map[string]any{
		"models":    a.studio.models(),
		"workspace": a.studio.getWorkspace(),
		"mcp":       snippets,
	})
}

func (a *webApp) serveSetSessionKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		APIKey   string `json:"api_key"`
		Model    string `json:"model"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := a.studio.setKey(in.Provider, in.APIKey, in.Model); err != nil {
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
		"path":   dir,
		"name":   filepath.Base(dir),
		"is_git": false,
		"branch": "",
		"files":  []workspaceFile{},
		"diff":   "",
	}
	if dir == "" {
		resp["name"] = ""
		return resp
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	runGit := func(args ...string) (string, error) {
		cmd := exec.CommandContext(tctx, "git", args...)
		cmd.Dir = dir
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return "", err
		}
		return out.String(), nil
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
	if diff, err := runGit("diff", "--no-color"); err == nil {
		if len(diff) > 128<<10 {
			diff = diff[:128<<10] + "\n... [diff truncated at 128 KiB]"
		}
		resp["diff"] = redact.RedactCrashText(diff)
	}
	return resp
}

func (a *webApp) serveWorkspace(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, inspectWorkspaceGit(r.Context(), a.studio.getWorkspace()))
}

func (a *webApp) serveSetWorkspace(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	dir, err := a.studio.setWorkspace(in.Path)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	jsonReply(w, inspectWorkspaceGit(r.Context(), dir))
}
