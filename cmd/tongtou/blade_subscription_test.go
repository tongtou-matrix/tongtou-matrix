package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mockAGYLogin(t *testing.T) {
	old := bladeAGYSubProbe
	t.Cleanup(func() { bladeAGYSubProbe = old })
	bladeAGYSubProbe = func() string { return "verified" }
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
	bladeStreamRunner = func(context.Context, string, seatExecSpec, deltaFunc) error {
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
	if got := standaloneStatus(work); got != "expired" {
		t.Fatal(got)
	}
	authFixture(t, home, path, liveClaudeFixture)
	cli, _, _, _, status, _, err := resolveBladeRoute("audit", "auto", "", "", work)
	if err != nil || cli != "claude" || status != "verified" {
		t.Fatal(cli, status, err)
	}
	authFixture(t, home, ".gemini/antigravity-cli/oauth_creds.json", `{"access_token":"fixture","expiry_date":4102444800000}`)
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
		code, out, diag := captureRun(t, "blade", "--worktree", work, "--effort", requested, "--prompt", "test", "--json")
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
	if standaloneStatus(work) != "verified" {
		t.Fatal("valid settings blocked")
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
