package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func w4Fixture(t *testing.T) {
	t.Helper()
	resetCLISubSnapshots()
	old, clock := bladeExecStatus, cliSubNow
	t.Cleanup(func() {
		bladeExecStatus, cliSubNow = old, clock
		resetCLISubSnapshots()
	})
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
}

func TestW4SingleflightRescan(t *testing.T) {
	w4Fixture(t)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var claude, login, models atomic.Int32
		bladeExecStatus = func(ctx context.Context, dir string, args ...string) (string, int, error) {
			switch strings.Join(args, " ") {
			case "claude auth status --json":
				claude.Add(1)
				<-release
				return "", 1, nil
			case "agy login --status":
				login.Add(1)
				<-release
			case "agy models":
				models.Add(1)
			default:
				t.Errorf("unexpected command %q", args)
			}
			return "", 0, nil
		}
		var wg sync.WaitGroup
		for range 24 {
			wg.Go(func() { refreshOfficialCLISnapshots(t.Context(), "") })
		}
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		waiter := make(chan string, 1)
		go func() { waiter <- refreshClaudeStatus(ctx, "") }()
		synctest.Wait()
		cancel()
		if <-waiter != "unverified" {
			t.Fatal("canceled probe allowed")
		}
		close(release)
		wg.Wait()
		if claude.Load() != 1 || login.Load() != 1 || models.Load() != 1 {
			t.Fatal("duplicated commands", claude.Load(), login.Load(), models.Load())
		}
		refreshOfficialCLISnapshots(t.Context(), "")
		if claude.Load() != 2 || login.Load() != 2 || models.Load() != 2 {
			t.Fatal("completed probe reused")
		}
	})
}

func TestW4SharedLoginSeparateModelVerdicts(t *testing.T) {
	w4Fixture(t)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var calls atomic.Int32
		bladeExecStatus = func(_ context.Context, _ string, args ...string) (string, int, error) {
			calls.Add(1)
			<-release
			return agyDefaultSonnetModel + "-medium", 0, nil
		}
		var wg sync.WaitGroup
		for range 8 {
			for model, want := range map[string]string{agyDefaultSonnetModel + "-medium": "agy_builtin", agyDefaultOpusModel + "-medium": "unverified"} {
				wg.Go(func() {
					if got := sharedAGYStatus(t.Context(), "", model); got != want {
						t.Errorf("%s: %s", model, got)
					}
				})
			}
		}
		synctest.Wait()
		close(release)
		wg.Wait()
		if calls.Load() != 2 {
			t.Fatal("expected one login and one model list", calls.Load())
		}
	})
}

func TestW4DelayedProbeAndNewerRescan(t *testing.T) {
	w4Fixture(t)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
			<-release
			return "", 1, nil
		}
		done := make(chan struct{})
		go func() { refreshOfficialCLISnapshots(t.Context(), ""); close(done) }()
		synctest.Wait()
		gens := map[string]uint64{}
		for _, name := range []string{"claude", "agy", "agy-claude"} {
			gens[name] = recordCLIReply("cli:" + name)
		}
		close(release)
		<-done
		for name, gen := range gens {
			st, got := cliDisplayHealth(name)
			if st != "ready" || got != gen || cliSnapshotAllows(name) {
				t.Fatal("stale failure or unearned execution grant", name, st, got, gen)
			}
		}
		refreshOfficialCLISnapshots(t.Context(), "")
		for name, gen := range gens {
			if st, got := cliDisplayHealth(name); st == "ready" || got <= gen {
				t.Fatal("new check ignored", name, st, got)
			}
		}
	})
}

func TestW4DefaultClaudeProfile(t *testing.T) {
	w4Fixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, value := range []string{"", "~/.claude", filepath.Join(home, ".claude") + string(os.PathSeparator)} {
		t.Setenv("CLAUDE_CONFIG_DIR", value)
		for _, env := range [][]string{filteredCLIEnv("claude"), officialStatusEnv("claude"), officialStatusEnv("agy")} {
			for _, kv := range env {
				if strings.HasPrefix(strings.ToUpper(kv), "CLAUDE_CONFIG_DIR=") {
					t.Fatal("default profile injected")
				}
			}
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	if claudeLocalBlock("") == "" {
		t.Fatal("custom profile trusted as default")
	}
}

func TestLiveReplyAllCLIsAndTTL(t *testing.T) {
	w4Fixture(t)
	now := time.Now()
	cliSubNow = func() time.Time { return now }
	probe := studioCLIProbe{getenv: func(string) string { return "fixture" }}
	var last uint64
	for _, name := range []string{"grok", "codex", "claude", "agy", "agy-claude", "gemini", "qwen", "kimi"} {
		m := studioModel{Group: "cli", Name: name, Installed: true}
		gen := recordCLIReply("cli:" + name)
		probe.annotate(&m)
		checkModelHealth(t, m, "ready")
		if gen <= last || m.HealthGeneration != gen || m.KeySource != "cli" {
			t.Fatal("wrong generation", m.Name)
		}
		last = gen
	}
	for _, route := range []string{"api:grok", "sim:offline", "cli:unknown"} {
		if recordCLIReply(route) != 0 {
			t.Fatal("unexpected live route", route)
		}
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://example.invalid")
	m := studioModel{Group: "cli", Name: "claude", Installed: true}
	probe.annotate(&m)
	checkModelHealth(t, m, "needs_auth")
	now = now.Add(cliSubTTL)
	if st, gen := cliDisplayHealth("kimi"); st == "ready" || gen != last {
		t.Fatal("expired live evidence", st, gen)
	}
}

func TestLiveReplyStreamAndModels(t *testing.T) {
	w4Fixture(t)
	app := parityApp(t, testStateDir(t))
	dir := t.TempDir()
	name := "codex"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OPENAI_API_KEY", "")
	for _, tc := range []struct {
		text                string
		reason, fail, ready bool
	}{
		{"", false, false, false}, {"thinking", true, false, false}, {"partial", false, true, false}, {"answer", false, false, true},
	} {
		app.execSeatHook = func(_ context.Context, s seatExecSpec, out deltaFunc) error {
			out(tc.text, tc.reason)
			if tc.fail {
				return errors.New("test interrupted")
			}
			return nil
		}
		in := streamRequest{Prompt: "test " + tc.text, Mode: "solo", Seats: []streamSeatReq{{Role: "lead", Route: "cli:codex"}}}
		body := parityPost(t, app, "stream", in, 200)
		_, frame, ok := strings.Cut(body, "event: seat_done\ndata: ")
		frame, _, _ = strings.Cut(frame, "\n")
		var seat studioModel
		if !ok || json.Unmarshal([]byte(frame), &seat) != nil || (seat.HealthGeneration != 0) != tc.ready {
			t.Fatalf("invalid completion %q", frame)
		}
		checkW4Catalog(t, app, seat, tc.ready)
	}
}

func checkW4Catalog(t *testing.T, app *webApp, seat studioModel, ready bool) {
	t.Helper()
	res := webRequest(app, "/api/v1/models", pairedFor(app))
	var catalog struct{ Models []studioModel }
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &catalog) != nil {
		t.Fatal("models unavailable")
	}
	for _, m := range catalog.Models {
		if m.Route != "cli:codex" {
			continue
		}
		if m.Ready != ready || m.HealthGeneration != seat.HealthGeneration || ready && (seat.Route != m.Route || m.HealthState != "ready") {
			t.Fatalf("catalog mismatch ready=%v healthy=%s generation=%d", m.Ready, m.HealthState, m.HealthGeneration)
		}
		return
	}
	t.Fatal("missing CLI")
}
