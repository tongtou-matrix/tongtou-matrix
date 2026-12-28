package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func checkModelHealth(t *testing.T, m studioModel, want string) {
	t.Helper()
	if m.HealthState != want || m.Ready != (want == "ready") {
		t.Fatalf("%s: got %q ready=%t, want %q", m.Name, m.HealthState, m.Ready, want)
	}
	hint := want
	if want == "needs_auth" {
		hint = "auth_unverified"
	}
	if m.HealthHint != hint {
		t.Fatalf("%s: unexpected health hint %q", m.Name, m.HealthHint)
	}
	wantKey := want == "ready" || want == "api_env_present"
	if m.Group == "cli" && (m.Installed != (want != "missing") || m.KeyConfigured != wantKey) {
		t.Fatalf("%s: inconsistent installation or credential status", m.Name)
	}
}

func TestStudioCLIProbeEnv(t *testing.T) {
	resetCLISubSnapshots()
	for name, keys := range map[string][]string{
		"agy": {"GEMINI_API_KEY", "GOOGLE_API_KEY"}, "gemini": {"GEMINI_API_KEY", "GOOGLE_API_KEY"},
		"codex": {"OPENAI_API_KEY"}, "grok": {"XAI_API_KEY", "GROK_API_KEY"},
		"qwen": {"DASHSCOPE_API_KEY", "QWEN_API_KEY"}, "kimi": {"MOONSHOT_API_KEY", "KIMI_API_KEY"},
	} {
		for _, key := range keys {
			t.Run(name+"/"+key, func(t *testing.T) {
				p := studioCLIProbe{homeDir: t.TempDir(), getenv: func(k string) string {
					if k == key {
						return "fixture-only"
					}
					return ""
				}}
				m := studioModel{Group: "cli", Name: name}
				p.annotate(&m)
				checkModelHealth(t, m, "missing")
				m.Installed = true
				p.annotate(&m)
				want := "api_env_present"
				if name == "agy" {
					want = "needs_auth"
				}
				checkModelHealth(t, m, want)
			})
		}
	}
}

func TestStudioCLIProbeFiles(t *testing.T) {
	for _, tc := range []struct{ name, path, content, want string }{
		{"grok", ".grok/auth.json", `{"access_token":"fixture"}`, "needs_auth"},
		{"grok", ".grok/credentials.json", `{"oauth":{"accessToken":"fixture"}}`, "needs_auth"},
		{"grok", ".grok/config.toml", "api_key = \"fixture\" # local\r\n", "needs_auth"},
		{"grok", ".grok/config.toml", "# token = 'old'\napi_key = ''\nmodel = 'fixture'", "needs_auth"},
		{"grok", ".grok/config.toml", "[mcp_servers.example]\ntoken = 'fixture'", "needs_auth"},
		{"grok", ".grok/auth.json", `{"OPENAI_API_KEY":"fixture"}`, "needs_auth"},
		{"grok", ".grok/credentials.json", `{"token":"  "}`, "needs_auth"},
		{"grok", ".grok/auth.json", `{"token":"fixture","expires_at":1}`, "needs_auth"},
		{"grok", ".grok/auth.json", `{"token":"fixture","expiry_date":"bad"}`, "needs_auth"},
		{"codex", ".codex/auth.json", `{"tokens":{"access_token":"fixture"}}`, "needs_auth"},
		{"codex", ".codex/auth.json", `{"OPENAI_API_KEY":"fixture"}`, "needs_auth"},
		{"codex", ".codex/auth.json", `{"account_id":"fixture"}`, "needs_auth"},
		{"codex", ".codex/auth.json", `{"access_token":"fixture"`, "needs_auth"},
		{"codex", ".codex/auth.json", `{"access_token":"fixture"}` + strings.Repeat(" ", 512<<10), "needs_auth"},
		{"gemini", ".gemini/oauth_creds.json", `{"access_token":"fixture","expiry_date":4102444800000}`, "needs_auth"},
		{"qwen", ".qwen/oauth_creds.json", `{"access_token":"fixture"}`, "needs_auth"},
		{"kimi", ".kimi/credentials.json", `{"api_key":"fixture"}`, "needs_auth"},
		{"kimi", ".kimi-code/auth.json", `{"token":"fixture"}`, "needs_auth"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			home := t.TempDir()
			authFixture(t, home, tc.path, tc.content)
			p := studioCLIProbe{homeDir: home, getenv: func(string) string { return "" }}
			m := studioModel{Group: "cli", Name: tc.name, Installed: true}
			p.annotate(&m)
			checkModelHealth(t, m, tc.want)
			b, err := json.Marshal(m)
			if err != nil || strings.Contains(string(b), "fixture") || strings.Contains(string(b), home) {
				t.Fatal("credential or path exposed in model")
			}
		})
	}
}

func TestStudioCLIProbeHomeOverride(t *testing.T) {
	for _, name := range []string{"grok", "codex"} {
		home, other := t.TempDir(), t.TempDir()
		authFixture(t, home, "."+name+"/auth.json", `{"token":"fixture"}`)
		dir := other
		p := studioCLIProbe{homeDir: home, getenv: func(k string) string {
			if k == strings.ToUpper(name)+"_HOME" {
				return dir
			}
			return ""
		}}
		m := studioModel{Group: "cli", Name: name, Installed: true}
		p.annotate(&m)
		checkModelHealth(t, m, "needs_auth")
		authFixture(t, other, "auth.json", `{"token":"fixture"}`)
		p.annotate(&m)
		checkModelHealth(t, m, "needs_auth")
		dir = "."
		p.annotate(&m)
		checkModelHealth(t, m, "needs_auth")
	}
}

func TestStudioCLIProbeRejectsSymlink(t *testing.T) {
	home := t.TempDir()
	authFixture(t, home, ".grok/source", `{"token":"fixture"}`)
	if err := os.Symlink("source", filepath.Join(home, ".grok", "auth.json")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlink privilege unavailable")
		}
		t.Fatal(err)
	}
	p := studioCLIProbe{homeDir: home, getenv: func(string) string { return "" }}
	m := studioModel{Group: "cli", Name: "grok", Installed: true}
	p.annotate(&m)
	checkModelHealth(t, m, "needs_auth")
}

func TestStudioCLIHealthCatalog(t *testing.T) {
	resetCLISubSnapshots()
	home, work := subscriptionFixture(t)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", home)
	for _, k := range []string{"GROK_HOME", "CODEX_HOME", "GEMINI_API_KEY", "GOOGLE_API_KEY", "GROK_API_KEY", "XAI_API_KEY", "OPENAI_API_KEY", "QWEN_API_KEY", "DASHSCOPE_API_KEY", "KIMI_API_KEY", "MOONSHOT_API_KEY", "TONGTOU_DEEPSEEK_API_KEY", "TONGTOU_GLM_CODING_KEY"} {
		t.Setenv(k, "")
	}
	for _, name := range []string{"agy", "claude", "grok", "codex", "qwen", "kimi", "gemini"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(home, name), []byte("#!/bin/sh\n: > \"$HOME/executed\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	s := newStudioState(work, t.TempDir())
	models := func() map[string]studioModel {
		out := map[string]studioModel{}
		for _, m := range s.models() {
			out[m.Route] = m
		}
		return out
	}
	first := models()
	for _, name := range []string{"agy", "agy-claude", "claude", "grok", "codex", "qwen", "kimi", "gemini"} {
		checkModelHealth(t, first["cli:"+name], "needs_auth")
	}
	checkModelHealth(t, first["api:deepseek"], "needs_auth")
	checkModelHealth(t, first["sub:glm-coding"], "needs_auth")
	checkModelHealth(t, first["local:ollama"], "local_preset")
	t.Setenv("GEMINI_API_KEY", "fixture")
	env := models()
	checkModelHealth(t, env["cli:agy"], "needs_auth")
	checkModelHealth(t, env["cli:agy-claude"], "needs_auth")
	checkModelHealth(t, env["cli:gemini"], "api_env_present")
	t.Setenv("GEMINI_API_KEY", "")
	authFixture(t, home, ".gemini/antigravity-cli/oauth_creds.json", `{"access_token":"fixture","expiry_date":4102444800000}`)
	authFixture(t, home, ".claude/.credentials.json", liveClaudeFixture)
	t.Setenv("TONGTOU_DEEPSEEK_API_KEY", "fixture")
	t.Setenv("TONGTOU_GLM_CODING_KEY", "fixture")
	fromFiles := models()
	for _, route := range []string{"cli:agy", "cli:agy-claude", "cli:claude"} {
		checkModelHealth(t, fromFiles[route], "needs_auth")
	}
	checkModelHealth(t, fromFiles["api:deepseek"], "ready")
	checkModelHealth(t, fromFiles["sub:glm-coding"], "ready")
	oldA, oldC := bladeAGYSubProbe, bladeClaudeSubProbe
	t.Cleanup(func() {
		bladeAGYSubProbe, bladeClaudeSubProbe = oldA, oldC
		resetCLISubSnapshots()
	})
	bladeAGYSubProbe = func(context.Context, string, string) string { return "verified" }
	bladeClaudeSubProbe = func(context.Context, string) string { return "verified" }
	writeCLISubSnapshot("agy", "agy_signed_in")
	writeCLISubSnapshot("agy-claude", "agy_builtin")
	writeCLISubSnapshot("claude", "verified")
	checkModelHealth(t, models()["cli:claude"], "needs_auth")
	writeCLISubSnapshot(claudeCacheKey(work), "verified")
	last := models()
	for _, route := range []string{"cli:agy", "cli:agy-claude", "cli:claude"} {
		checkModelHealth(t, last[route], "ready")
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://example.invalid")
	relay := models()["cli:claude"]
	checkModelHealth(t, relay, "needs_auth")
	if relay.ProviderTrust != "unverified_relay" {
		t.Fatal("Claude relay guard lost")
	}
	if _, err := os.Stat(filepath.Join(home, "executed")); !os.IsNotExist(err) {
		t.Fatal("probe executed CLI")
	}
}

func TestStudioCLIUnknownUsageDoesNotClaimReady(t *testing.T) {
	q := buildGrokNeutralQuotaInfo(nil)
	if q.BadgeZH != "会话用量未知" || q.BadgeEN != "Session usage unknown" {
		t.Fatal("usage must not imply Grok authentication")
	}
}
