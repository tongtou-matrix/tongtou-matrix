package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

func isApprovedAnthropicBaseURL(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil &&
		(strings.EqualFold(u.Host, "api.anthropic.com") || strings.EqualFold(u.Host, "api.anthropic.com:443")) &&
		(u.Path == "" || u.Path == "/") && u.RawPath == "" && !strings.ContainsAny(raw, "?#")
}

// Missing settings are optional. Unreadable, substituted or malformed
// settings are not equivalent to an absent override.
func subscriptionJSON(root, rel string, limit int64) (map[string]any, error) {
	path := filepath.Join(root, rel)
	for dir := filepath.Dir(path); dir != root; dir = filepath.Dir(dir) {
		if dir == filepath.Dir(dir) {
			return nil, os.ErrInvalid
		}
		st, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, os.ErrInvalid
		}
	}
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
		return nil, os.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, os.ErrInvalid
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return nil, os.ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	var obj map[string]any
	if err != nil || int64(len(raw)) != st.Size() || json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, os.ErrInvalid
	}
	return obj, nil
}

var claudeOverrides = []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "apiKeyHelper"}

func unsafeClaudeOverride(key string, value any) bool {
	for _, name := range claudeOverrides {
		if !strings.EqualFold(key, name) {
			continue
		}
		v, ok := value.(string)
		if !ok {
			return true
		}
		if name == "ANTHROPIC_BASE_URL" {
			return !isApprovedAnthropicBaseURL(v)
		}
		return v != ""
	}
	return false
}

func claudeSettingsStatus(root string) string {
	if root == "" {
		root = "."
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "unverified"
	}
	for _, name := range []string{"settings.json", "settings.local.json", "managed-settings.json"} {
		obj, err := subscriptionJSON(root, filepath.Join(".claude", name), 256<<10)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "unverified"
		}
		for k, v := range obj {
			if unsafeClaudeOverride(k, v) {
				return "unapproved_relay"
			}
			if !strings.EqualFold(k, "env") {
				continue
			}
			env, ok := v.(map[string]any)
			if !ok {
				return "unverified"
			}
			for key, value := range env {
				if unsafeClaudeOverride(key, value) {
					return "unapproved_relay"
				}
			}
		}
	}
	return ""
}

// Account labels and an installed CLI alone cannot establish a live login.
// A keychain-only account without readable expiry evidence stays unverified.
func probeStandaloneClaudeSubscription() string {
	for _, k := range claudeOverrides {
		if unsafeClaudeOverride(k, os.Getenv(k)) {
			return "unapproved_relay"
		}
	}
	return "unverified"
}

func probeAGYSubscription() string { return "unverified" }

func standaloneStatus(worktree string) string {
	for _, k := range claudeOverrides {
		if unsafeClaudeOverride(k, os.Getenv(k)) {
			return "unapproved_relay"
		}
	}
	if status := claudeSettingsStatus(worktree); status != "" {
		return status
	}
	return bladeClaudeSubProbe()
}

func requireSubscription(name, status string) error {
	if status == "unapproved_relay" {
		return evidenceGapErr("standalone claude CLI blocked: unapproved relay or auth override")
	}
	if (name == "claude" && status == "verified") || (name == "agy" && status == "agy_builtin") {
		return nil
	}
	return evidenceGapErr(name + " subscription " + status)
}

func agyStatus() string {
	status := bladeAGYSubProbe()
	if status == "verified" {
		return "agy_builtin"
	}
	return status
}
