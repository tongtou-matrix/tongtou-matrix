package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

// Health reflects local evidence only. An OS vault can be invisible to this
// probe, so needs_auth must not be treated as a failed execution grant.
type studioCLIProbe struct {
	homeDir string
	getenv  func(string) string
}

func (p studioCLIProbe) annotate(m *studioModel) {
	if m.Group == "cli" {
		m.Ready = m.Installed && p.hasAuth(m)
		m.KeyConfigured = m.Ready
		m.KeySource = ""
		if m.Ready {
			m.KeySource = "cli"
		}
	}
	switch {
	case m.Group == "cli" && !m.Installed:
		m.HealthState, m.HealthHint = "missing", "missing"
	case m.Ready:
		m.HealthState, m.HealthHint = "ready", "ready"
	default:
		m.HealthState, m.HealthHint = "needs_auth", "auth_unverified"
	}
}

func (p studioCLIProbe) hasAuth(m *studioModel) bool {
	switch m.Name {
	case "claude":
		status := standaloneStatus("")
		if status == "unapproved_relay" {
			m.ProviderTrust = provenance.ProviderTrustUnverifiedRelay
		}
		return status == "verified"
	case "agy-claude":
		return agyStatus() == "agy_builtin"
	case "agy":
		return p.envKey("GEMINI_API_KEY", "GOOGLE_API_KEY") || agyStatus() == "agy_builtin"
	case "gemini":
		return p.envKey("GEMINI_API_KEY", "GOOGLE_API_KEY") ||
			p.files("", ".gemini", "oauth_creds.json", "credentials.json", "auth.json")
	case "grok":
		return p.envKey("XAI_API_KEY", "GROK_API_KEY") ||
			p.files("GROK_HOME", ".grok", "auth.json", "credentials.json", "config.toml")
	case "codex":
		return p.envKey("OPENAI_API_KEY") || p.files("CODEX_HOME", ".codex", "auth.json")
	case "qwen":
		return p.envKey("DASHSCOPE_API_KEY", "QWEN_API_KEY") ||
			p.files("", ".qwen", "oauth_creds.json", "credentials.json", "auth.json")
	case "kimi":
		return p.envKey("MOONSHOT_API_KEY", "KIMI_API_KEY") ||
			p.files("", ".kimi-code", "credentials.json", "auth.json", "oauth_creds.json", "config.toml") ||
			p.files("", ".kimi", "credentials.json", "auth.json", "oauth_creds.json", "config.toml")
	default:
		return false
	}
}

func (p studioCLIProbe) envKey(names ...string) bool {
	for _, name := range names {
		if validLocalCredential(p.getenv(name)) {
			return true
		}
	}
	return false
}

func validLocalCredential(value string) bool {
	return value != "" && !strings.ContainsAny(value, " \t\r\n")
}

// Treat an explicit home as authoritative. Never search the working directory
// or silently borrow credentials from a different profile.
func (p studioCLIProbe) files(override, subdir string, names ...string) bool {
	var dir string
	if override != "" {
		dir = p.getenv(override)
	}
	if dir == "" {
		dir = filepath.Join(p.homeDir, subdir)
	}
	if !filepath.IsAbs(dir) || strings.HasPrefix(dir, `\\`) || strings.HasPrefix(dir, "//") {
		return false
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	for _, name := range names {
		if probeCredentialFile(root, subdir, name) {
			return true
		}
	}
	return false
}

func probeCredentialFile(root *os.Root, subdir, name string) bool {
	const limit = 512 << 10
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return false
	}
	f, err := root.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return false
	}
	if name == "config.toml" {
		return configHasCredential(subdir, data)
	}
	var obj map[string]any
	return json.Unmarshal(data, &obj) == nil && credentialObject(subdir, obj, 0)
}

// Recognize only literal credentials, never comments, empty values or paths
// to commands that might obtain a key. No configuration is executed.
var cliConfigKey = regexp.MustCompile(`(?i)^[ \t]*([a-z_]+)[ \t]*=[ \t]*(?:"[^"\s$]+"|'[^'\s$]+')[ \t]*(?:#[^\r\n]*)?\r?$`)

func configHasCredential(subdir string, data []byte) bool {
	// Ignore unrelated sections (e.g. a token belonging to an MCP server).
	active := true
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			active = line == "[auth]" || line == "[credentials]"
		}
		if active {
			if m := cliConfigKey.FindStringSubmatch(line); m != nil && credentialField(subdir, strings.ToLower(m[1])) {
				return true
			}
		}
	}
	return false
}

func credentialField(subdir, k string) bool {
	switch k {
	case "api_key", "apikey", "token", "access_token", "accesstoken":
		return true
	case "openai_api_key":
		return subdir == ".codex"
	case "xai_api_key", "grok_api_key":
		return subdir == ".grok"
	case "gemini_api_key", "google_api_key":
		return subdir == ".gemini"
	case "dashscope_api_key", "qwen_api_key":
		return subdir == ".qwen"
	case "moonshot_api_key", "kimi_api_key":
		return subdir == ".kimi" || subdir == ".kimi-code"
	}
	return false
}

func credentialObject(subdir string, obj map[string]any, depth int) bool {
	for _, k := range []string{"expiresAt", "expires_at", "expiry_date", "expiry", "expiresAtMs"} {
		if v, ok := obj[k]; ok {
			if expiry, valid := authExpiry(v); !valid || !expiry.After(time.Now()) {
				return false
			}
		}
	}
	for k, val := range obj {
		key := strings.ToLower(k)
		if s, ok := val.(string); ok && credentialField(subdir, key) && validLocalCredential(s) {
			return true
		}
		switch key {
		case "tokens", "auth", "credentials", "oauth":
			if child, ok := val.(map[string]any); ok && depth < 2 && credentialObject(subdir, child, depth+1) {
				return true
			}
		}
	}
	return false
}
