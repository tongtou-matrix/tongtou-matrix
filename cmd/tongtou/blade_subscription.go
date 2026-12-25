package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var agyClaudeModelRE = regexp.MustCompile(`^claude-(sonnet|opus)-[0-9]+(?:-[0-9]+)*(?:-(?:low|medium|high|xhigh|max))?$`)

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

func approvedClaudeAuthMethod(method string) bool {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "claudeai", "oauth", "claude.ai":
		return true
	default:
		return false
	}
}

func claudeLocalBlock(worktree string) string {
	for _, k := range claudeOverrides {
		if unsafeClaudeOverride(k, os.Getenv(k)) {
			return "unapproved_relay"
		}
	}
	return claudeSettingsStatus(worktree)
}

// probeStandaloneClaudeSubscription uses the official status command.
// Override environment and a non-firstParty provider stay blocked.
// Only claudeai, oauth, and claude.ai count as an official subscription login.
func probeStandaloneClaudeSubscription() string {
	return probeClaudeStatus(context.Background(), "")
}

func probeClaudeStatus(ctx context.Context, workdir string) string {
	for _, k := range claudeOverrides {
		if unsafeClaudeOverride(k, os.Getenv(k)) {
			return "unapproved_relay"
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	raw, code, err := bladeExecStatus(ctx, workdir, "claude", "auth", "status", "--json")
	if err != nil || code != 0 {
		return "unverified"
	}
	var st struct {
		LoggedIn    bool   `json:"loggedIn"`
		AuthMethod  string `json:"authMethod"`
		APIProvider string `json:"apiProvider"`
	}
	if json.Unmarshal([]byte(raw), &st) != nil {
		return "unverified"
	}
	if st.APIProvider != "" && st.APIProvider != "firstParty" {
		return "unapproved_relay"
	}
	if st.LoggedIn && approvedClaudeAuthMethod(st.AuthMethod) && st.APIProvider == "firstParty" {
		return "verified"
	}
	return "unverified"
}

func agyClaudeTierFlags(raw string) (sonnet, opus bool) {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		match := agyClaudeModelRE.FindStringSubmatch(strings.ToLower(fields[0]))
		if match == nil {
			continue
		}
		switch match[1] {
		case "sonnet":
			sonnet = true
		case "opus":
			opus = true
		}
	}
	return sonnet, opus
}

func probeAGYSubscription() string {
	return probeAGYStatus(context.Background(), "", "")
}

// probeAGYStatus reports agy_signed_in after login --status.
// A tier is agy_builtin only when its own full model id is present.
func probeAGYStatus(ctx context.Context, workdir, tier string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	_, code, err := bladeExecStatus(ctx, workdir, "agy", "login", "--status")
	if err != nil || code != 0 {
		writeCLISubSnapshot("agy", "unverified")
		writeCLISubSnapshot("agy-claude:sonnet", "unverified")
		writeCLISubSnapshot("agy-claude:opus", "unverified")
		return "unverified"
	}
	raw, code, err := bladeExecStatus(ctx, workdir, "agy", "models")
	if err != nil || code != 0 {
		writeCLISubSnapshot("agy", "agy_signed_in")
		return "agy_signed_in"
	}
	sonnet, opus := agyClaudeTierFlags(raw)
	return applyAGYModelTiers(sonnet, opus, tier)
}

func standaloneStatus(worktree string) string {
	if blocked := claudeLocalBlock(worktree); blocked != "" {
		return blocked
	}
	if st, ok := readCLISubSnapshot("claude"); ok {
		return st
	}
	return "unverified"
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
	if st, ok := readCLISubSnapshot("agy-claude"); ok && st == "agy_builtin" {
		return "agy_builtin"
	}
	if st, ok := readCLISubSnapshot("agy"); ok {
		return st
	}
	return "unverified"
}
