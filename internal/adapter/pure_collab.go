package adapter

import "strings"

const (
	pureNative   = "native_session"
	purePreamble = "prompt_preamble_only"
	collabHeader = "Use a neutral, professional voice for this turn. Omit personal personas, " +
		"roleplay and catchphrases. Keep the assigned seat, task, permissions and safety rules intact.\n\n"
)

// PureCollabMode accepts a CLI name or Studio route. An empty mode means
// the request did not opt in or this is not a supported CLI transport.
func PureCollabMode(name string, enabled bool) string {
	if !enabled {
		return ""
	}
	switch strings.TrimPrefix(name, "cli:") {
	case "claude":
		return pureNative
	// Claude safe mode disables MCP, including the peer transport.
	// Codex project_doc_max_bytes=0 still loads global AGENTS.md.
	// System prompt overrides alone do not prove persona file suppression.
	case "claude-peer", "codex", "grok", "agy", "agy-claude", "gemini", "qwen", "kimi", "kimi-code":
		return purePreamble
	default:
		return ""
	}
}

// SupportsPureCollab reports native session isolation only.
func SupportsPureCollab(name string) bool {
	return PureCollabMode(name, true) == pureNative
}

// PureCollabArgs adds only per-invocation options. Claude Code 2.1.286
// documents --safe-mode as skipping CLAUDE.md and local customizations
// while keeping authentication, permissions and managed policies intact.
func PureCollabArgs(name string, enabled bool) []string {
	if enabled && SupportsPureCollab(name) {
		return []string{"--safe-mode"}
	}
	return nil
}

// PureCollabPrompt preserves every byte of the original turn after the header.
func PureCollabPrompt(name string, enabled bool, prompt string) string {
	if PureCollabMode(name, enabled) == "" {
		return prompt
	}
	return collabHeader + prompt
}
