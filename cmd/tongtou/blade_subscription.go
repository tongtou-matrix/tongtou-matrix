package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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

// bladeExecStatus runs one official status command. Tests replace it.
// Production discards AGY stdout after the exit code and keeps Claude JSON only in memory.
var bladeExecStatus = runOfficialCLIStatus

func runOfficialCLIStatus(argv ...string) (string, int, error) {
	if len(argv) == 0 || argv[0] == "" {
		return "", -1, errors.New("missing status command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = bytes.NewReader(nil)
	var buf bytes.Buffer
	cmd.Stdout = &capWriter{dst: &buf, lim: 64 << 10}
	cmd.Stderr = io.Discard
	err := cmd.Run()
	if err == nil {
		return buf.String(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return buf.String(), exitErr.ExitCode(), nil
	}
	return "", -1, err
}

type capWriter struct {
	dst *bytes.Buffer
	n   int
	lim int
}

func (w *capWriter) Write(p []byte) (int, error) {
	if remain := w.lim - w.n; remain > 0 {
		chunk := p
		if len(chunk) > remain {
			chunk = chunk[:remain]
		}
		_, _ = w.dst.Write(chunk)
		w.n += len(chunk)
	}
	return len(p), nil
}

// probeStandaloneClaudeSubscription uses the official status command.
// Override environment and a non-firstParty provider stay blocked.
func probeStandaloneClaudeSubscription() string {
	for _, k := range claudeOverrides {
		if unsafeClaudeOverride(k, os.Getenv(k)) {
			return "unapproved_relay"
		}
	}
	raw, code, err := bladeExecStatus("claude", "auth", "status", "--json")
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
	if st.LoggedIn && st.AuthMethod != "" && st.AuthMethod != "none" && st.APIProvider == "firstParty" {
		return "verified"
	}
	return "unverified"
}

func probeAGYSubscription() string {
	_, code, err := bladeExecStatus("agy", "login", "--status")
	if err != nil || code != 0 {
		return "unverified"
	}
	return "verified"
}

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
