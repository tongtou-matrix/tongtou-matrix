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

// Leave the default profile unset so the CLI uses its native vault identity.
func defaultClaudeConfig(dir string) bool {
	if dir == "" || dir == "~/.claude" {
		return true
	}
	home, err := os.UserHomeDir()
	return err == nil && home != "" && filepath.Clean(dir) == filepath.Join(home, ".claude")
}

func claudeLocalBlock(worktree string) string {
	if !defaultClaudeConfig(os.Getenv("CLAUDE_CONFIG_DIR")) {
		return "unverified"
	}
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
	return refreshClaudeStatus(context.Background(), "")
}

func probeClaudeStatus(ctx context.Context, workdir string) string {
	if blocked := claudeLocalBlock(workdir); blocked != "" {
		return blocked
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

func agyLegalModels(raw string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		id := strings.ToLower(fields[0])
		if agyClaudeModelRE.MatchString(id) {
			out[id] = true
		}
	}
	return out
}

func probeAGYSubscription() string {
	return sharedAGYStatus(context.Background(), "", "")
}

type agyObservation struct {
	identity string
	op       uint64
	signedIn bool
	listed   map[string]bool
}

func observeAGY(ctx context.Context, dir string) agyObservation {
	obs := agyObservation{op: beginCLISubOp(), identity: cliIdentity("agy", dir)}
	_, code, err := bladeExecStatus(ctx, dir, "agy", "login", "--status")
	if err != nil || code != 0 {
		return obs
	}
	obs.signedIn = true
	raw, code, err := bladeExecStatus(ctx, dir, "agy", "models")
	if err == nil && code == 0 {
		obs.listed = agyLegalModels(raw)
	}
	return obs
}

// Independent checks start a new generation. Concurrent dispatch and rescan
// requests carry a group for their shared credential domain.
func probeAGYStatus(ctx context.Context, workdir, targetModel string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return "unverified"
	}
	read := func() agyObservation { return observeAGY(ctx, workdir) }
	var obs agyObservation
	if group, ok := ctx.Value(agyProbeDomain{}).(*cliProbeGroup[agyObservation]); ok {
		obs = group.do(ctx, cliProbeKey{name: "agy", dir: workdir}, agyObservation{}, read)
	} else {
		obs = read()
	}
	if obs.op == 0 || ctx.Err() != nil || obs.identity != cliIdentity("agy", workdir) {
		return "unverified"
	}
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	status := applyAGYObservation(obs, strings.ToLower(strings.TrimSpace(targetModel)))
	for k, v := range cliSubCache {
		if v.generation == obs.op && strings.HasPrefix(k, "agy") {
			v.identity = obs.identity
			cliSubCache[k] = v
		}
	}
	return status
}

// Caller holds cliSubMu so evidence and installation identity become visible together.
func applyAGYObservation(obs agyObservation, targetModel string) string {
	op, listed := obs.op, obs.listed
	if !obs.signedIn {
		applyAGYLoginFailure(op)
		return "unverified"
	}
	if listed == nil {
		if targetModel == "" {
			applyAGYFullRescan(op, nil, false)
			return "agy_signed_in"
		}
		applyAGYTarget(op, targetModel, nil, false)
		return "unverified"
	}
	own := agyProbeVerdict(targetModel, listed)
	if targetModel == "" {
		if own == "agy_builtin" && !applyAGYFullRescan(op, listed, true) {
			return "unverified"
		}
		if own != "agy_builtin" {
			applyAGYFullRescan(op, listed, true)
		}
		return own
	}
	if !applyAGYTarget(op, targetModel, listed, own == "agy_builtin") && own == "agy_builtin" {
		return "unverified"
	}
	return own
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
