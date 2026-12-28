package main

import (
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

// Health reflects local evidence only. An OS vault can be invisible to this
// probe, so needs_auth must not be treated as a failed execution grant.
// An API environment variable does not prove a CLI login.
type studioCLIProbe struct {
	homeDir, worktree string
	getenv            func(string) string
}

func (p studioCLIProbe) annotate(m *studioModel) {
	if m.Group == "local" {
		m.HealthState = "local_preset"
		if m.Installed {
			m.HealthState = "local_metadata"
		}
		m.HealthHint = m.HealthState
		return
	}
	if m.Group != "cli" {
		if m.Ready {
			m.HealthState, m.HealthHint = "ready", "ready"
			return
		}
		m.HealthState, m.HealthHint = "needs_auth", "auth_unverified"
		return
	}
	m.KeySource = ""
	m.KeyConfigured = false
	m.Ready = false
	status, generation := installationHealth(m.Name, m.InstallationID, p.worktree)
	m.HealthGeneration = generation
	if m.DiscoveryState != "" && !m.Eligible {
		m.HealthState, m.HealthHint = m.DiscoveryState, m.DiscoveryState
		return
	}
	if !m.Installed {
		m.HealthState, m.HealthHint = "missing", "missing"
		return
	}
	if m.Name == "claude" {
		if block := claudeLocalBlock(p.worktree); block != "" {
			status = block
		}
		if status == "unapproved_relay" {
			m.ProviderTrust = provenance.ProviderTrustUnverifiedRelay
		}
	}
	if status == "ready" {
		p.markCLIReady(m)
		return
	}
	if p.hasAPIEnv(m.Name) {
		m.KeyConfigured = true
		m.KeySource = "env"
		m.HealthState, m.HealthHint = "api_env_present", "api_env_present"
		return
	}
	m.HealthState, m.HealthHint = "needs_auth", "auth_unverified"
}

func (p studioCLIProbe) markCLIReady(m *studioModel) {
	m.Ready = true
	m.KeyConfigured = true
	m.KeySource = "cli"
	m.HealthState, m.HealthHint = "ready", "ready"
}

func (p studioCLIProbe) hasAPIEnv(name string) bool {
	switch name {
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
