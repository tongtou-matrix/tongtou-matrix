package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	gatewayOpenAI    = "openai_compat"
	gatewayAnthropic = "anthropic_compat"
	gatewayFile      = "custom_gateways.json"
	maxGatewayBytes  = 256 << 10
)

// The on-disk and response schema deliberately has no credential field.
type customGateway struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Protocol       string `json:"protocol"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	AllowLocalHTTP bool   `json:"allow_local_http"`
}

func (g customGateway) route() string { return "custom:" + g.ID }

// Bind the route (and hence the session key and frozen seat) to its destination.
// Changing the endpoint, protocol or model requires a new route.
func (g customGateway) boundID(nonce string) string {
	return nonce + digestHex([]byte(nonce + "\n" + g.Protocol + "\n" + g.BaseURL + "\n" + g.Model))[:32]
}

func (g customGateway) valid(self string) bool {
	if len(g.ID) != 48 || g.ID != g.boundID(g.ID[:16]) || !validProviderKeyRe.MatchString(g.ID[:16]) ||
		g.Protocol != gatewayOpenAI && g.Protocol != gatewayAnthropic ||
		strings.TrimSpace(g.Name) == "" || len(g.Name) > 120 || strings.IndexFunc(g.Name, unicode.IsControl) >= 0 ||
		len(g.BaseURL) > 2048 || !modelName.MatchString(g.Model) {
		return false
	}
	return adapter.ValidateCustomGatewayURL(g.BaseURL, g.AllowLocalHTTP, self) == nil &&
		redact.VerifyCleanPlainText(g.Name+"\n"+g.Model+"\n"+g.BaseURL) == nil
}

func (g customGateway) preset() adapter.OpenAICompatPreset {
	u, _ := url.Parse(g.BaseURL)
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String()
	}
	return adapter.OpenAICompatPreset{
		Name: g.route(), Provider: "custom:" + host, BaseURL: g.BaseURL,
		DefaultModel: g.Model, LocalLoopback: g.AllowLocalHTTP, RequiresAPIKey: !g.AllowLocalHTTP,
	}
}

var errGatewayConfig = errors.New("invalid or unreadable gateway configuration")

// Called under studio.mu. Never import keys even from a legacy or edited file.
func (s *studioState) loadGatewaysLocked() ([]customGateway, error) {
	list := []customGateway{}
	if s.stateDir == "" {
		return list, nil
	}
	path := filepath.Join(s.stateDir, gatewayFile)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return list, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxGatewayBytes ||
		runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		return nil, errGatewayConfig
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errGatewayConfig
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, errGatewayConfig
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxGatewayBytes+1))
	if err != nil || len(raw) > maxGatewayBytes || redact.ValidateJSONStructure(raw) != nil ||
		json.Unmarshal(raw, &list) != nil || list == nil {
		return nil, errGatewayConfig
	}
	seen := map[string]bool{}
	for _, g := range list {
		if seen[g.ID] || !g.valid("") {
			return nil, errGatewayConfig
		}
		seen[g.ID] = true
	}
	return list, nil
}

func (s *studioState) gateways() ([]customGateway, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadGatewaysLocked()
}

// Resolve configuration and credential in one snapshot. Never use a global
// registry shared by different workspaces, or the official provider env fallback.
func (s *studioState) customGateway(route string) (customGateway, string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list, _ := s.loadGatewaysLocked()
	for _, g := range list {
		if g.route() == route {
			return g, s.creds[route].apiKey, true
		}
	}
	return customGateway{}, "", false
}

func (g customGateway) containsSecret(secret string) bool {
	return secret != "" && (strings.Contains(g.Name, secret) || strings.Contains(g.Model, secret) ||
		strings.Contains(g.BaseURL, secret) || strings.Contains(g.BaseURL, url.QueryEscape(secret)))
}

func (s *studioState) saveGatewaysLocked(list []customGateway, key string) error {
	if s.stateDir == "" {
		return errGatewayConfig
	}
	for _, g := range list {
		if g.containsSecret(key) {
			return errGatewayConfig
		}
		for _, c := range s.creds {
			if g.containsSecret(c.apiKey) {
				return errGatewayConfig
			}
		}
	}
	raw, err := json.Marshal(list)
	if err != nil || len(raw) >= maxGatewayBytes || redact.VerifyCleanFinalBytes(raw) != nil {
		return errGatewayConfig
	}
	return writeAtomicFile(filepath.Join(s.stateDir, gatewayFile), append(raw, '\n'))
}

func (s *studioState) putGateway(g customGateway, key, self string) (customGateway, int) {
	g.Name, g.Model = strings.TrimSpace(g.Name), strings.TrimSpace(g.Model)
	g.BaseURL = strings.TrimRight(strings.TrimSpace(g.BaseURL), "/")
	if scheme, rest, ok := strings.Cut(g.BaseURL, "://"); ok {
		g.BaseURL = strings.ToLower(scheme) + "://" + rest
	}
	create := g.ID == ""
	if create {
		g.ID = g.boundID(strings.ToLower(rand.Text()[:16]))
	}
	if !g.valid(self) || len(key) > 8192 || strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return customGateway{}, 400
	}
	for _, secret := range s.activeSecretValues() {
		if g.containsSecret(secret) {
			return customGateway{}, 400
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadGatewaysLocked()
	if err != nil {
		return customGateway{}, 500
	}
	idx := slices.IndexFunc(list, func(old customGateway) bool { return old.ID == g.ID })
	if create {
		list = append(list, g)
	} else if idx < 0 {
		return customGateway{}, 404
	} else {
		list[idx] = g
		if key == "" {
			key = s.creds[g.route()].apiKey
		}
	}
	if key == "" && !g.AllowLocalHTTP || g.containsSecret(key) {
		return customGateway{}, 400
	}
	if s.saveGatewaysLocked(list, key) != nil {
		return customGateway{}, 500
	}
	if key != "" {
		s.creds[g.route()] = sessionCred{apiKey: key}
	}
	return g, 200
}

func (s *studioState) deleteGateway(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadGatewaysLocked()
	if err != nil {
		return 500
	}
	idx := slices.IndexFunc(list, func(g customGateway) bool { return g.ID == id })
	if idx < 0 {
		return 404
	}
	route := list[idx].route()
	if s.saveGatewaysLocked(slices.Delete(list, idx, idx+1), "") != nil {
		return 500
	}
	delete(s.creds, route)
	delete(s.usage, route)
	return 200
}

func (a *webApp) serveCustomGateways(w http.ResponseWriter, r *http.Request) {
	s := a.studio
	if r.Method == http.MethodGet {
		list, err := s.gateways()
		if err != nil {
			http.Error(w, errGatewayConfig.Error(), 500)
			return
		}
		jsonReply(w, map[string]any{"gateways": list})
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		w.Header().Set("Allow", "GET, POST, DELETE")
		http.Error(w, "unsupported method", 405)
		return
	}
	if !a.allowAutonomousWrite(w, r) {
		return
	}
	var status int
	var g customGateway
	if r.Method == http.MethodDelete {
		id := r.URL.Query().Get("id")
		if id == "" {
			var in struct {
				ID string `json:"id"`
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1024)
			if !readJSON(w, r, &in) {
				return
			}
			id = in.ID
		}
		status = s.deleteGateway(id)
	} else {
		var in struct {
			customGateway
			APIKey string `json:"api_key"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		g, status = s.putGateway(in.customGateway, strings.TrimSpace(in.APIKey), a.listenAddr)
	}
	if status != 200 {
		http.Error(w, "gateway change rejected", status)
		return
	}
	out := map[string]any{"ok": true, "models": s.models()}
	if g.ID != "" {
		out["gateway"] = g
	}
	jsonReply(w, out)
}

// The legacy seat selectors infer an official vendor from Claude aliases.
// Namespace those choices locally, preserving the upstream model on the wire.
func gatewayModelChoice(model string) string {
	if effectiveSeatProvider(studioModel{}, model) != "" {
		if len(model) > 120 {
			return "custom/" + digestHex([]byte(model))
		}
		return "custom/" + model
	}
	return model
}

// The bridge has already frozen, budgeted and verified each dispatch. Keep
// custom routes on the same one-round contract, with no history or PeerTool.
func (a *webApp) runStudioBriefSeat(ctx context.Context, req briefSeatDispatch) (briefSeatResult, error) {
	if !strings.HasPrefix(req.Route, "custom:") {
		return a.runBriefSeat(ctx, req)
	}
	g, key, ok := a.studio.customGateway(req.Route)
	if !ok || req.Permission != "read_only" || req.Provider != g.preset().Provider ||
		req.Model != gatewayModelChoice(g.Model) || req.System != briefSystem {
		return briefSeatResult{}, errBriefUnknownOutcome
	}
	spec := seatExecSpec{Role: req.Role, Route: req.Route, Permission: "read_only", Model: g.Model,
		System: req.System, Prompt: req.Prompt, Effort: req.Effort}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var summary strings.Builder
	err := a.runCustomGateway(ctx, g, key, spec, func(chunk string, reasoning bool) {
		if !reasoning && summary.Len() < 64<<10 {
			summary.WriteString(chunk)
		}
	})
	if errors.Is(err, redact.ErrRedactionFailed) {
		return briefSeatResult{}, err
	}
	if err != nil || ctx.Err() != nil || strings.TrimSpace(summary.String()) == "" {
		return briefSeatResult{}, errBriefUnknownOutcome
	}
	return briefSeatResult{Summary: a.studio.scrubText(summary.String())}, nil
}

var errGatewayChanged = errors.New("gateway or credential changed during request")

// Re-check before every dispatch, including tool rounds and the 400 retry.
// An in-flight response still uses the original key snapshot for scrubbing.
func (s *studioState) gatewayStillActive(p adapter.OpenAICompatPreset, key string) bool {
	if !strings.HasPrefix(p.Name, "custom:") {
		return true
	}
	g, current, ok := s.customGateway(p.Name)
	return ok && current == key && g.preset() == p
}

// The bridge's static token filters cannot recognize arbitrary gateway keys.
// Reject those before the preview is cached, hashed or returned to the UI.
func (a *webApp) protectBriefPreview(w http.ResponseWriter, r *http.Request) bool {
	var in briefPreviewRequest
	if !readJSON(w, r, &in) {
		return false
	}
	if in.Text != nil {
		for _, sec := range a.studio.activeSecretValues() {
			if strings.Contains(*in.Text, sec) || strings.Contains(*in.Text, url.QueryEscape(sec)) {
				http.Error(w, "remove active credentials from the brief", 422)
				return false
			}
		}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		http.Error(w, "invalid preview", 400)
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	return true
}
