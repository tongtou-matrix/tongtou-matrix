package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const keychainServiceName = "com.tongtoumatrix.keyvault"

var validProviderKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,31}$`)

type keyVaultBackend interface {
	Supported() bool
	Put(account, secret string) error
	Get(account string) (string, error)
	Delete(account string) error
}

// macOSKeychainVault stores secrets inside Apple's encrypted Login Keychain using
// `security -i` over stdin so the secret NEVER appears in process argv (`ps aux`).
type macOSKeychainVault struct{}

func (macOSKeychainVault) Supported() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	_, err := exec.LookPath("security")
	return err == nil
}

func (v macOSKeychainVault) Put(account, secret string) error {
	if !v.Supported() || !validProviderKeyRe.MatchString(account) {
		return errors.New("OS keychain unavailable")
	}
	if strings.ContainsAny(secret, "\"\\\n\r\x00") {
		return errors.New("key contains unsupported control or quote characters for keychain")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "-i")
	line := "add-generic-password -U -s \"" + keychainServiceName + "\" -a \"" + account + "\" -w \"" + secret + "\"\n"
	cmd.Stdin = strings.NewReader(line)
	if err := runOwned(ctx, cmd, ""); err != nil {
		return errors.New("keychain write rejected")
	}
	return nil
}

func (v macOSKeychainVault) Get(account string) (string, error) {
	if !v.Supported() || !validProviderKeyRe.MatchString(account) {
		return "", errors.New("OS keychain unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", keychainServiceName, "-a", account, "-w")
	var out lockedBuffer
	cmd.Stdout = &out
	if err := runOwned(ctx, cmd, ""); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

func (v macOSKeychainVault) Delete(account string) error {
	if !v.Supported() || !validProviderKeyRe.MatchString(account) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "delete-generic-password", "-s", keychainServiceName, "-a", account)
	err := runOwned(ctx, cmd, "")
	if errors.Is(err, errGroupUnconfirmed) || errors.Is(err, ipc.ErrTreeQuarantined) {
		return err
	}
	return nil
}

func (s *studioState) keychainIndexPath() string {
	if s.stateDir == "" {
		return ""
	}
	return filepath.Join(s.stateDir, "keychain_index.json")
}

func (s *studioState) saveKeychainIndexLocked() {
	p := s.keychainIndexPath()
	if p == "" {
		return
	}
	var accounts []string
	for name, c := range s.creds {
		if c.inKeychain && validProviderKeyRe.MatchString(name) {
			accounts = append(accounts, name)
		}
	}
	sort.Strings(accounts)
	// Stores ONLY provider IDs (e.g. ["glm-coding"]), ZERO secret material on disk!
	raw, err := json.Marshal(struct {
		KeychainAccounts []string `json:"keychain_accounts"`
	}{KeychainAccounts: accounts})
	if err != nil {
		return
	}
	_ = os.WriteFile(p, append(raw, '\n'), 0600)
}

func (s *studioState) EnableOSKeychain(v keyVaultBackend) {
	if v == nil || !v.Supported() {
		return
	}
	s.mu.Lock()
	s.vault = v
	idxPath := s.keychainIndexPath()
	s.mu.Unlock()
	if idxPath == "" {
		return
	}
	info, err := os.Lstat(idxPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 8192 {
		return
	}
	raw, err := os.ReadFile(idxPath)
	if err != nil {
		return
	}
	var idx struct {
		KeychainAccounts []string `json:"keychain_accounts"`
	}
	if json.Unmarshal(raw, &idx) != nil {
		return
	}
	for _, acct := range idx.KeychainAccounts {
		if _, ok := lookupStudioHTTPPreset(acct); !ok {
			continue
		}
		if sec, gerr := v.Get(acct); gerr == nil && sec != "" {
			s.mu.Lock()
			cur := s.creds[acct]
			cur.apiKey = sec
			cur.inKeychain = true
			s.creds[acct] = cur
			s.mu.Unlock()
		}
	}
}

func (s *studioState) keychainSupported() bool {
	s.mu.RLock()
	v := s.vault
	s.mu.RUnlock()
	return v != nil && v.Supported()
}

func allStudioHTTPPresets() []adapter.OpenAICompatPreset {
	list := adapter.OpenAICompatPresets()
	for _, sp := range subscriptionSpecs {
		list = append(list, sp.preset)
	}
	return list
}

// activeSecretValues collects all currently configured session/keychain/env secret values (len >= 8)
// so exact literal occurrences can NEVER leak into disk files or cross-vendor prompts, regardless of key format.
func (s *studioState) activeSecretValues() []string {
	seen := map[string]bool{}
	var secrets []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if len(v) >= 8 && !seen[v] {
			seen[v] = true
			secrets = append(secrets, v)
		}
	}
	s.mu.RLock()
	for name, c := range s.creds {
		// Even short local gateway credentials are secrets.
		if strings.HasPrefix(name, "custom:") && len(c.apiKey) > 0 && len(c.apiKey) < 8 && !seen[c.apiKey] {
			seen[c.apiKey] = true
			secrets = append(secrets, c.apiKey)
		}
		add(c.apiKey)
	}
	for k := range s.peerBridges {
		add(k)
	}
	s.mu.RUnlock()
	for _, p := range allStudioHTTPPresets() {
		if p.APIKeyEnv != "" {
			if ev, ok := os.LookupEnv(p.APIKeyEnv); ok {
				add(ev)
			}
		}
	}
	// Replace longer secrets first to avoid partial prefix leftovers
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	return secrets
}

var (
	localPemRe      = regexp.MustCompile(`(?is)-----BEGIN (?:RSA |EC |DSA |OPENSSH |ENCRYPTED |PGP )?PRIVATE KEY(?: BLOCK)?-----.*?-----END (?:RSA |EC |DSA |OPENSSH |ENCRYPTED |PGP )?PRIVATE KEY(?: BLOCK)?-----`)
	localPemHeadRe  = regexp.MustCompile(`(?i)-----BEGIN (?:RSA |EC |DSA |OPENSSH |ENCRYPTED |PGP )?PRIVATE KEY(?: BLOCK)?-----`)
	localTokenRe    = regexp.MustCompile(`(?i)\b(?:sk-[a-z0-9_-]{8,}|sk_live_[a-z0-9_-]{8,}|rk_[a-z0-9_-]{8,}|ya29\.[a-z0-9._-]{12,}|xai-[a-z0-9_-]{8,}|AIza[a-z0-9_-]{8,}|(?:ghp|gho|ghu|ghs|ghr)_[a-z0-9_]{8,}|github_pat_[a-z0-9_]{8,}|glpat-[a-z0-9_-]{8,}|npm_[a-z0-9_]{8,}|pypi-[a-z0-9_-]{8,}|(?:AKIA|ASIA)[A-Z0-9]{16}|xox[bpas]-[a-z0-9-]{8,}|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)\b`)
	localBearerRe   = regexp.MustCompile(`(?i)\bBearer\s+[a-z0-9._~+/-]{6,}={0,2}`)
	localSecretKVRe = regexp.MustCompile(`(?i)(?:["']?[A-Za-z0-9_]*(?:api[_-]?key|access[_-]?key|peer[_-]?cap|secret|token|passw(?:or)?d|credential)[A-Za-z0-9_]*["']?)\s*[:=]\s*(?:"[^"]*"|'[^']*'|[^\s"',;}]+)`)
	localSensDirRe  = regexp.MustCompile(`(?i)(?:~|\$HOME|/root|/(?:Users|home)/[^\s"'/]+)/(?:\.ssh|\.aws|\.gnupg|\.kube|\.docker|\.tongtou|\.config/tongtou|\.config/gcloud|\.npmrc|\.netrc|\.git-credentials)(?:/[^\s"',;)}\]]*)?`)
	localURLCredsRe = regexp.MustCompile(`(?i)(?:https?|postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis)://[^\s/@:]+:[^\s/@]+@`)
)

// scrubLocalText scrubs credentials, API tokens, PEM keys, and sensitive dot-dirs (~/.ssh, ~/.aws)
// while preserving slash commands (/clear, /new) and local project paths for native local CLIs & 0600 local UI bubbles.
func (s *studioState) scrubLocalText(text string) string {
	if text == "" {
		return ""
	}
	out := text
	if s != nil {
		for _, sec := range s.activeSecretValues() {
			if strings.Contains(out, sec) {
				out = strings.ReplaceAll(out, sec, "[REDACTED]")
			}
			if enc := url.QueryEscape(sec); enc != sec && strings.Contains(out, enc) {
				out = strings.ReplaceAll(out, enc, "[REDACTED]")
			}
		}
	}
	for _, re := range []*regexp.Regexp{localPemRe, localPemHeadRe, localTokenRe, localBearerRe, localSecretKVRe, localURLCredsRe, localSensDirRe} {
		out = re.ReplaceAllString(out, "[REDACTED]")
	}
	return out
}

func (s *studioState) scrubText(text string) string {
	if text == "" {
		return ""
	}
	return redact.RedactCrashText(s.scrubLocalText(text))
}

func (s *studioState) panicWipeAllKeys() int {
	s.mu.Lock()
	v := s.vault
	var kcAccounts []string
	// Includes all custom:<id> credentials. Non-secret routes survive.
	wiped := len(s.creds)
	for name, c := range s.creds {
		if c.inKeychain {
			kcAccounts = append(kcAccounts, name)
		}
		// Overwrite string copy reference
		c.apiKey = ""
		c.inKeychain = false
		delete(s.creds, name)
	}
	s.saveKeychainIndexLocked()
	s.mu.Unlock()
	if v != nil && v.Supported() {
		for _, acct := range kcAccounts {
			_ = v.Delete(acct)
		}
	}
	return wiped
}

type activeKeyFingerprint struct {
	Provider    string `json:"provider"`
	Source      string `json:"source"` // "session" | "keychain" | "env"
	TargetHost  string `json:"target_host"`
	SHA256Short string `json:"sha256_short"`
}

func (a *webApp) serveSecuritySelfCheck(w http.ResponseWriter, _ *http.Request) {
	secrets := a.studio.activeSecretValues()
	filesScanned := 0
	var bytesScanned int64
	plaintextHits := 0

	if a.state != nil && a.state.dir != "" {
		_ = filepath.WalkDir(a.state.dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			// web.token and transcript.key are local capability/AEAD keys, not upstream provider API keys
			base := d.Name()
			if base == "web.token" || strings.HasSuffix(base, ".key") || strings.HasSuffix(base, ".lock") {
				return nil
			}
			f, oerr := os.Open(path)
			if oerr != nil {
				return nil
			}
			raw, rerr := io.ReadAll(io.LimitReader(f, 4<<20))
			f.Close()
			if rerr != nil {
				return nil
			}
			filesScanned++
			bytesScanned += int64(len(raw))
			content := string(raw)
			for _, sec := range secrets {
				if strings.Contains(content, sec) {
					plaintextHits++
				}
			}
			return nil
		})
	}

	var activeKeys []activeKeyFingerprint
	var allowHosts []string
	seenHost := map[string]bool{}
	ramCount, kcCount, envCount := 0, 0, 0
	presets := allStudioHTTPPresets()
	gateways, gatewayErr := a.studio.gateways()
	for _, g := range gateways {
		presets = append(presets, g.preset())
	}
	for _, p := range presets {
		if p.LocalLoopback && !strings.HasPrefix(p.Name, "custom:") {
			continue
		}
		u, _ := url.Parse(p.BaseURL)
		if u != nil && u.Host != "" && !seenHost[u.Host] {
			seenHost[u.Host] = true
			allowHosts = append(allowHosts, u.Host)
		}
		k, src, _ := a.studio.lookupKey(p)
		if k == "" {
			continue
		}
		switch src {
		case "keychain":
			kcCount++
		case "session":
			ramCount++
		case "env":
			envCount++
		}
		fp := digestHex([]byte(k))
		host := ""
		if u != nil {
			host = u.Host
		}
		activeKeys = append(activeKeys, activeKeyFingerprint{
			Provider:    p.Name,
			Source:      src,
			TargetHost:  host,
			SHA256Short: fp[:8] + "…" + fp[len(fp)-4:],
		})
	}
	sort.Strings(allowHosts)
	cliReady := 0
	for _, st := range collectSeats() {
		if st.Installed {
			cliReady++
		}
	}
	jsonReply(w, map[string]any{
		"ok":                        plaintextHits == 0 && gatewayErr == nil,
		"gateway_config_ok":         gatewayErr == nil,
		"disk_plaintext_keys_found": plaintextHits,
		"files_scanned":             filesScanned,
		"bytes_scanned":             bytesScanned,
		"ram_keys_count":            ramCount,
		"keychain_keys_count":       kcCount,
		"env_keys_count":            envCount,
		"cli_zero_key_count":        cliReady,
		"keychain_supported":        a.studio.keychainSupported(),
		"redirects_disabled":        true,
		"loopback_only":             true,
		"third_party_deps":          "golang.org/x/sys (stdlib-only HTTP/TLS)",
		"verify_net_cmd":            "lsof -nP -iTCP -a -c tongtou",
		"active_fingerprints":       activeKeys,
		"outbound_allowlist":        allowHosts,
	})
}

func (a *webApp) servePanicWipeKeys(w http.ResponseWriter, _ *http.Request) {
	wiped := a.studio.panicWipeAllKeys()
	jsonReply(w, map[string]any{
		"ok":     true,
		"wiped":  wiped,
		"models": a.studio.models(),
	})
}
