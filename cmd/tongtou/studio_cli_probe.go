package main

import (
	"strings"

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
		return p.envKey("GEMINI_API_KEY", "GOOGLE_API_KEY")
	case "grok":
		return p.envKey("XAI_API_KEY", "GROK_API_KEY")
	case "codex":
		return p.envKey("OPENAI_API_KEY")
	case "qwen":
		return p.envKey("DASHSCOPE_API_KEY", "QWEN_API_KEY")
	case "kimi":
		return p.envKey("MOONSHOT_API_KEY", "KIMI_API_KEY")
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
