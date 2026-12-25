package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClaudeAuthMethodWhitelistAndAGYModels(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	set := func(fn func(context.Context, string, ...string) (string, int, error)) {
		bladeExecStatus = fn
	}
	reject := func(raw string) {
		t.Helper()
		set(func(context.Context, string, ...string) (string, int, error) { return raw, 0, nil })
		if probeStandaloneClaudeSubscription() != "unverified" {
			t.Fatalf("accepted %s", raw)
		}
	}
	reject(`{"loggedIn":true,"authMethod":"api","apiProvider":"firstParty"}`)
	reject(`{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty"}`)
	reject(`{"loggedIn":true,"authMethod":"   ","apiProvider":"firstParty"}`)
	reject(`{"loggedIn":true,"authMethod":"subscription-token","apiProvider":"firstParty"}`)
	reject(`{"loggedIn":true,"authMethod":"oauth","apiProvider":""}`)
	set(func(context.Context, string, ...string) (string, int, error) {
		return `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty"}`, 0, errCLIStatusTruncated
	})
	if probeStandaloneClaudeSubscription() != "unverified" {
		t.Fatal("truncated json accepted")
	}
	for _, method := range []string{"claudeai", "oauth", "Claude.AI"} {
		set(func(context.Context, string, ...string) (string, int, error) {
			return `{"loggedIn":true,"authMethod":"` + method + `","apiProvider":"firstParty"}`, 0, nil
		})
		if probeStandaloneClaudeSubscription() != "verified" {
			t.Fatalf("method %s", method)
		}
	}

	models := ""
	set(func(_ context.Context, _ string, argv ...string) (string, int, error) {
		switch strings.Join(argv, " ") {
		case "agy login --status":
			return "", 0, nil
		case "agy models":
			return models, 0, nil
		default:
			return "", 1, nil
		}
	})
	models = "gemini-4-neon\tclaude-sonnet-5-5-medium\n"
	if got := refreshAGYStatus(context.Background(), ""); got != "agy_signed_in" || cliSnapshotAllows("agy-claude") {
		t.Fatalf("second column %s", got)
	}
	models = "claude-opus-5-5-medium\n"
	if got := refreshAGYStatus(context.Background(), "sonnet"); got != "agy_signed_in" || cliSnapshotAllows("agy-claude") {
		t.Fatalf("tier mismatch %s", got)
	}
	models = "claude-sonnet-5-5-medium\nclaude-opus-5-5-medium\n"
	if got := refreshAGYStatus(context.Background(), ""); got != "agy_builtin" || !cliSnapshotAllows("agy") || !cliSnapshotAllows("agy-claude") {
		t.Fatalf("builtin %s", got)
	}
	if got := refreshAGYStatus(context.Background(), "opus"); got != "agy_builtin" {
		t.Fatal(got)
	}
	set(func(_ context.Context, _ string, argv ...string) (string, int, error) {
		if strings.Join(argv, " ") == "agy login --status" {
			return "", 0, nil
		}
		return strings.Repeat("x", 80<<10), 0, errCLIStatusTruncated
	})
	if got := refreshAGYStatus(context.Background(), ""); got != "agy_signed_in" || cliSnapshotAllows("agy-claude") {
		t.Fatalf("truncated models %s", got)
	}
}

func TestOfficialStatusProcessGuards(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix shell guard")
	}
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sleeper := write("sleepish", "sleep 30\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	if _, _, err := runOfficialCLIStatus(ctx, dir, sleeper); err == nil || time.Since(started) > 2*time.Second {
		t.Fatal(err)
	}
	parent, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stop()
	started = time.Now()
	if _, _, err := runOfficialCLIStatus(parent, dir, sleeper); err == nil || time.Since(started) > 2*time.Second {
		t.Fatal(err)
	}
	big := write("big", "i=0\nwhile [ \"$i\" -lt 70 ]; do printf '%1024s' x; i=$((i+1)); done\n")
	if _, _, err := runOfficialCLIStatus(context.Background(), dir, big); !errors.Is(err, errCLIStatusTruncated) {
		t.Fatal(err)
	}
	hold := write("hold", "sleep 30 >/dev/stdout &\necho $! > hold.pid\nexit 0\n")
	done := make(chan error, 1)
	started = time.Now()
	go func() {
		_, _, err := runOfficialCLIStatus(context.Background(), dir, hold)
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WaitDelay did not release the pipe")
	}
	if time.Since(started) > 2*time.Second {
		t.Fatal("slow")
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "hold.pid")); err == nil {
		if pid, conv := strconv.Atoi(strings.TrimSpace(string(raw))); conv == nil {
			if proc, findErr := os.FindProcess(pid); findErr == nil {
				_ = proc.Kill()
			}
		}
	}
}

func TestDefaultStudioRoutesDoNotProbe(t *testing.T) {
	oldExec := bladeExecStatus
	oldClient := newQuotaHTTPClient
	var execs atomic.Int32
	var httpHits atomic.Int32
	t.Cleanup(func() {
		bladeExecStatus = oldExec
		newQuotaHTTPClient = oldClient
		resetCLISubSnapshots()
	})
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		execs.Add(1)
		joined := strings.Join(argv, " ")
		switch joined {
		case "agy login --status":
			return "", 0, nil
		case "agy models":
			return "claude-sonnet-5-5-medium\n", 0, nil
		case "claude auth status --json":
			return `{"loggedIn":true,"authMethod":"oauth","apiProvider":"firstParty"}`, 0, nil
		default:
			return "", 1, nil
		}
	}
	newQuotaHTTPClient = func(string, string) (*http.Client, error) {
		httpHits.Add(1)
		return nil, errors.New("unexpected balance call")
	}
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	get := func(raw, header string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, raw, nil)
		if header != "" {
			req.Header.Set("X-Tongtou-User-Initiated", header)
		}
		signTestRequest(app, req)
		rec := httptest.NewRecorder()
		app.handler().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s %d %s", raw, rec.Code, rec.Body.String())
		}
	}
	for i := 0; i < 3; i++ {
		get("http://127.0.0.1/api/v1/models", "")
		get("http://127.0.0.1/api/v1/lineup", "")
		get("http://127.0.0.1/api/v1/quotas", "")
	}
	if execs.Load() != 0 || httpHits.Load() != 0 {
		t.Fatalf("default execs=%d http=%d", execs.Load(), httpHits.Load())
	}
	before := execs.Load()
	get("http://127.0.0.1/api/v1/models?rescan=1", "")
	get("http://127.0.0.1/api/v1/models", "1")
	if execs.Load() != before {
		t.Fatalf("half gate execs=%d", execs.Load())
	}
	get("http://127.0.0.1/api/v1/models?rescan=1", "1")
	if execs.Load() != 3 {
		t.Fatalf("rescan execs=%d", execs.Load())
	}
	get("http://127.0.0.1/api/v1/models", "")
	get("http://127.0.0.1/api/v1/quotas", "")
	if execs.Load() != 3 || httpHits.Load() != 0 {
		t.Fatalf("cached execs=%d http=%d", execs.Load(), httpHits.Load())
	}
}
