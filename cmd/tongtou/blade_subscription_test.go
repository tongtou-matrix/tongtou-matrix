package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func TestMain(m *testing.M) {
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
		return "", 1, nil
	}
	// The developer shell may export a window task. Tests bind their own ids.
	_ = os.Unsetenv("GROK_WINDOW_TASK")
	os.Exit(m.Run())
}

func mockAGYLogin(t *testing.T) {
	old := bladeAGYSubProbe
	t.Cleanup(func() {
		bladeAGYSubProbe = old
		resetCLISubSnapshots()
	})
	bladeAGYSubProbe = func(context.Context, string, string) string { return "verified" }
}

func subscriptionFixture(t *testing.T) (string, string) {
	t.Helper()
	home, work := testStateDir(t), testStateDir(t)
	t.Setenv("HOME", home)
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("TONGTOU_BUS_SESSION", "")
	look, runner := bladeLookPath, bladeStreamRunner
	t.Cleanup(func() { bladeLookPath, bladeStreamRunner = look, runner })
	bladeLookPath = func(name string) (string, error) { return name, nil }
	bladeStreamRunner = func(ctx context.Context, name string, spec seatExecSpec, _ deltaFunc) error {
		var status string
		switch name {
		case "claude":
			status = refreshClaudeStatus(ctx, spec.WorkDir)
		case "agy":
			status = refreshAGYStatus(ctx, spec.WorkDir, resolveAGYModelSlug(spec.Model, spec.Effort))
		default:
			t.Fatal("unexpected dispatch")
			return nil
		}
		if err := requireSubscription(name, status); err != nil {
			return err
		}
		t.Fatal("unexpected dispatch")
		return nil
	}
	return home, work
}

func authFixture(t *testing.T, root, path, data string) {
	t.Helper()
	file := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

const liveClaudeFixture = `{"claudeAiOauth":{"accessToken":"fixture","expiresAt":4102444800000}}`

func TestSubscriptionRoutingAndEffort(t *testing.T) {
	home, work := subscriptionFixture(t)
	const path = ".claude/.credentials.json"
	for _, via := range []string{"auto", "claude", "agy"} {
		if err := runBlade([]string{"--via", via, "--worktree", work, "--prompt", "test"}); !errors.Is(err, errEvidenceGap) {
			t.Fatalf("%s: %v", via, err)
		}
	}
	authFixture(t, home, path, `{"claudeAiOauth":{"accessToken":"fixture","expires_at":1234567890}}`)
	if got := probeStandaloneClaudeSubscription(); got != "unverified" {
		t.Fatalf("credential file changed claude probe: %s", got)
	}
	authFixture(t, home, path, liveClaudeFixture)
	if _, _, _, _, _, _, err := resolveBladeRoute("audit", "auto", "", "", work); !errors.Is(err, errEvidenceGap) {
		t.Fatal(err)
	}
	if _, _, _, _, _, _, err := resolveBladeRoute("audit", "", "", "", work); !errors.Is(err, errEvidenceGap) {
		t.Fatal(err)
	}
	authFixture(t, home, ".gemini/antigravity-cli/oauth_creds.json", `{"access_token":"fixture","expiry_date":4102444800000}`)
	if got := probeAGYSubscription(); got != "unverified" {
		t.Fatalf("oauth file changed agy probe: %s", got)
	}
	mockAGYLogin(t)
	authFixture(t, home, path, `{}`)
	bladeStreamRunner = func(_ context.Context, name string, spec seatExecSpec, emit deltaFunc) error {
		if name != "agy" || spec.Effort != "high" {
			t.Fatal(name, spec.Effort)
		}
		args, _ := buildCLIInvocationArgs(name, spec, "test", "", spec.Model, spec.Effort)
		if !strings.Contains(strings.Join(args, " "), "claude-sonnet-5-5-high") {
			t.Fatal("incorrect invocation")
		}
		emit("VERDICT: ACCEPT\nBLOCKERS: 0", false)
		return nil
	}
	for _, requested := range []string{"xhigh", "max"} {
		code, out, diag := captureRun(t, "blade", "--via", "agy", "--worktree", work, "--effort", requested, "--prompt", "test", "--json")
		var got effortReceipt
		if code != 0 || json.Unmarshal([]byte(out), &got) != nil || got.RequestedEffort != requested || got.EffectiveEffort != "high" || got.EffortNote == "" {
			t.Fatal(code, diag, got)
		}
	}
}

func TestSubscriptionOverrides(t *testing.T) {
	home, work := subscriptionFixture(t)
	authFixture(t, home, ".claude/.credentials.json", liveClaudeFixture)
	for _, key := range claudeOverrides {
		t.Setenv(key, "override")
		if standaloneStatus(work) != "unapproved_relay" {
			t.Fatal(key)
		}
		t.Setenv(key, "")
	}
	for _, root := range []string{work, home} {
		for _, path := range []string{".claude/settings.local.json", ".claude/settings.json"} {
			for _, bad := range []string{`{"env":{"ANTHROPIC_BASE_URL":"https://api.anthropic.com/relay"}}`, `{"apiKeyHelper":"disabled"}`, `{"env":{"CLAUDE_CODE_USE_FOUNDRY":"1"}}`, "{", strings.Repeat(" ", 256<<10) + "{}"} {
				authFixture(t, root, path, bad)
				if err := runBlade([]string{"--worktree", work, "--via", "claude", "--prompt", "test"}); !errors.Is(err, errEvidenceGap) {
					t.Fatal(path, err)
				}
			}
			authFixture(t, root, path, "{}")
		}
	}
	if standaloneStatus(work) != "unverified" {
		t.Fatal("home credential file must not verify claude")
	}
	if err := os.Rename(filepath.Join(work, ".claude"), filepath.Join(work, "backup")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("backup", filepath.Join(work, ".claude")); err != nil {
		t.Fatal(err)
	}
	if standaloneStatus(work) == "verified" {
		t.Fatal("symlink accepted")
	}
}

func TestSubscriptionStreamEvidence(t *testing.T) {
	home, work := subscriptionFixture(t)
	for _, cli := range []string{"agy", "claude"} {
		spec := seatExecSpec{WorkDir: work, Route: "cli:" + cli, Model: "claude-sonnet-5-5", Permission: "read_only"}
		if err := runStreamCLIOnce(t.Context(), cli, spec, func(string, bool) {}); !errors.Is(err, errEvidenceGap) {
			t.Fatal(cli, err)
		}
	}
	authFixture(t, home, ".gemini/oauth_creds.json", `{"access_token":"fixture","expiry_date":4102444800000}`)
	a := parityApp(t, testStateDir(t))
	a.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error { emit("ok", false); return nil }
	body := parityPost(t, a, "stream", streamRequest{ThreadID: parityID, Prompt: "inspect", Mode: "solo", Permission: "read_only",
		Seats: []streamSeatReq{{Role: "lead", Route: "cli:agy-claude", Model: "claude-sonnet-5-5", Effort: "max"}}}, 200)
	if !strings.Contains(body, `"requested_effort":"max"`) || !strings.Contains(body, `"effective_effort":"high"`) {
		t.Fatal("missing stream effort receipt")
	}
	got := a.studio.getThread(parityID).Turns[0].Seats[0]
	if got.RequestedEffort != "max" || got.EffectiveEffort != "high" || got.EffortNote == "" {
		t.Fatal(got.effortReceipt)
	}
}

func TestSubscriptionUnsafeFilesAndURL(t *testing.T) {
	for _, bad := range []string{"https://api.anthropic.com/path", "https://api.anthropic.com:8443", "https://api.anthropic.com/?", "https://api.anthropic.com/%2f"} {
		if isApprovedAnthropicBaseURL(bad) {
			t.Fatal(bad)
		}
	}
	for _, good := range []string{"", "https://api.anthropic.com", "https://api.anthropic.com/"} {
		if !isApprovedAnthropicBaseURL(good) {
			t.Fatal(good)
		}
	}
	home, work := subscriptionFixture(t)
	authFixture(t, home, ".claude/.credentials.json", liveClaudeFixture)
	authFixture(t, work, ".claude/other", "{}")
	if err := os.Symlink("other", filepath.Join(work, ".claude/settings.json")); err != nil {
		t.Fatal(err)
	}
	if standaloneStatus(work) == "verified" {
		t.Fatal("symlink file accepted")
	}
	if err := os.Mkdir(filepath.Join(home, ".claude/settings.local.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if probeStandaloneClaudeSubscription() == "verified" {
		t.Fatal("directory accepted")
	}
}

func TestThirdPartyCredentialFilesStayUnread(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex-home"))
	t.Setenv("GROK_HOME", filepath.Join(home, "grok-home"))
	for _, key := range append(append([]string{}, claudeOverrides...), "CLAUDE_CONFIG_DIR", "GEMINI_API_KEY", "GOOGLE_API_KEY", "GROK_API_KEY", "XAI_API_KEY", "OPENAI_API_KEY", "QWEN_API_KEY", "DASHSCOPE_API_KEY", "KIMI_API_KEY", "MOONSHOT_API_KEY") {
		t.Setenv(key, "")
	}
	oldA, oldC := bladeAGYSubProbe, bladeClaudeSubProbe
	t.Cleanup(func() { bladeAGYSubProbe, bladeClaudeSubProbe = oldA, oldC })
	bladeAGYSubProbe = probeAGYStatus
	bladeClaudeSubProbe = probeClaudeStatus
	const body = `{"access_token":"fixture","tokens":{"access_token":"fixture"},"expiry_date":4102444800000}`
	for _, rel := range []string{
		".codex/auth.json", ".grok/auth.json", ".claude/.credentials.json",
		".gemini/oauth_creds.json", ".gemini/antigravity-cli/oauth_creds.json",
		".qwen/oauth_creds.json", ".kimi/credentials.json",
		"codex-home/auth.json", "grok-home/auth.json",
	} {
		authFixture(t, home, rel, body)
	}
	authFixture(t, home, ".claude/.credentials.json", "{")
	for _, id := range []string{"cli:codex", "cli:grok", "cli:claude", "cli:gemini"} {
		if (adapter.LiveRouteProber{}).CLILoginPresent(context.Background(), id) {
			t.Fatalf("%s reported a login from a credential file", id)
		}
	}
	if got := probeStandaloneClaudeSubscription(); got != "unverified" {
		t.Fatalf("claude probe %s", got)
	}
	if got := probeAGYSubscription(); got != "unverified" {
		t.Fatalf("agy probe %s", got)
	}
	p := studioCLIProbe{homeDir: home, getenv: os.Getenv}
	for _, name := range []string{"codex", "grok", "gemini", "qwen", "kimi", "agy", "claude", "agy-claude"} {
		m := studioModel{Group: "cli", Name: name, Installed: true}
		p.annotate(&m)
		checkModelHealth(t, m, "needs_auth")
	}
	if runtime.GOOS == "windows" {
		return
	}
	for _, rel := range []string{".codex/auth.json", ".grok/auth.json", ".claude/.credentials.json", ".gemini/oauth_creds.json", ".gemini/antigravity-cli/oauth_creds.json", "codex-home/auth.json", "grok-home/auth.json"} {
		path := filepath.Join(home, rel)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("mkfifo", path).Run(); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	go func() {
		_ = (adapter.LiveRouteProber{}).CLILoginPresent(context.Background(), "cli:codex")
		_ = probeStandaloneClaudeSubscription()
		_ = probeAGYSubscription()
		for _, name := range []string{"codex", "grok", "gemini", "claude", "agy"} {
			m := studioModel{Group: "cli", Name: name, Installed: true}
			p.annotate(&m)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("a credential file open blocked")
	}
}

func repoFile(rel string) string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return rel
	}
	return filepath.Join(filepath.Dir(file), "..", "..", rel)
}

func TestProductionSourcesDoNotNameCredentialFiles(t *testing.T) {
	for _, rel := range []string{"cmd/tongtou/studio_cli_probe.go", "cmd/tongtou/blade_subscription.go", "internal/adapter/preflight_diag.go"} {
		b, err := os.ReadFile(repoFile(rel))
		if err != nil {
			t.Fatal(err)
		}
		for _, needle := range []string{".credentials.json", "oauth_creds.json", "auth.json"} {
			if strings.Contains(string(b), needle) {
				t.Fatalf("%s contains %s", rel, needle)
			}
		}
	}
}

func TestOfficialStatusParsers(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() { bladeExecStatus = old })
	calls := 0
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		calls++
		switch strings.Join(argv, " ") {
		case "agy login --status":
			return "secret-account", 0, nil
		case "claude auth status --json":
			return `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty"}`, 0, nil
		default:
			return "", 1, nil
		}
	}
	if probeAGYSubscription() != "agy_signed_in" || strings.Contains(probeAGYSubscription(), "secret") {
		t.Fatal("agy status")
	}
	if probeStandaloneClaudeSubscription() != "verified" {
		t.Fatal("claude first party")
	}
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
		return `{"loggedIn":false,"authMethod":"none","apiProvider":"firstParty"}`, 0, nil
	}
	if probeStandaloneClaudeSubscription() != "unverified" {
		t.Fatal("logged out")
	}
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
		return `{"loggedIn":true,"authMethod":"api","apiProvider":"other"}`, 0, nil
	}
	if probeStandaloneClaudeSubscription() != "unapproved_relay" {
		t.Fatal("provider")
	}
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
		return "{", 0, nil
	}
	if probeStandaloneClaudeSubscription() != "unverified" {
		t.Fatal("bad json")
	}
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
		return "", -1, errors.New("timeout")
	}
	if probeAGYSubscription() != "unverified" || probeStandaloneClaudeSubscription() != "unverified" {
		t.Fatal("timeout")
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://example.invalid")
	calls = 0
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
		calls++
		return `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty"}`, 0, nil
	}
	if probeStandaloneClaudeSubscription() != "unapproved_relay" || calls != 0 {
		t.Fatalf("override calls=%d", calls)
	}
}
