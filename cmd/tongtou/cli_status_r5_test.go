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
	"time"
)

func TestAGYExactModelFailureAndSeq(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	models := agyDefaultSonnetModel + "-medium\n"
	failModels := func(code int, err error) {
		t.Helper()
		bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
			if strings.Join(argv, " ") == "agy login --status" {
				return "", 0, nil
			}
			if err != nil {
				return strings.Repeat("x", 80<<10), code, err
			}
			return "", code, nil
		}
	}
	setModels := func() {
		t.Helper()
		bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
			switch strings.Join(argv, " ") {
			case "agy login --status":
				return "", 0, nil
			case "agy models":
				return models, 0, nil
			default:
				return "", 1, nil
			}
		}
	}
	refuse := func(got string) {
		t.Helper()
		if got == "agy_builtin" || cliSnapshotAllows("agy-claude") || requireSubscription("agy", got) == nil {
			t.Fatalf("allowed %s", got)
		}
	}
	setModels()
	if got := refreshAGYStatus(context.Background(), "", ""); got != "agy_builtin" || !cliSnapshotAllows("agy-claude") {
		t.Fatalf("seed %s", got)
	}
	models = "claude-sonnet-4-5-medium\n"
	got := refreshAGYStatus(context.Background(), "", agyDefaultSonnetModel+"-medium")
	if got != "unverified" {
		t.Fatalf("version %s", got)
	}
	refuse(got)

	models = agyDefaultSonnetModel + "-medium\n"
	if got = refreshAGYStatus(context.Background(), "", ""); got != "agy_builtin" {
		t.Fatalf("reseed %s", got)
	}
	failModels(3, nil)
	got = refreshAGYStatus(context.Background(), "", "")
	if got != "agy_signed_in" {
		t.Fatalf("nonzero %s", got)
	}
	refuse(got)
	setModels()
	if got = refreshAGYStatus(context.Background(), "", ""); got != "agy_builtin" {
		t.Fatalf("reseed2 %s", got)
	}
	failModels(0, errCLIStatusTruncated)
	got = refreshAGYStatus(context.Background(), "", "")
	if got != "agy_signed_in" {
		t.Fatalf("truncated %s", got)
	}
	refuse(got)

	setModels()
	if got = refreshAGYStatus(context.Background(), "", ""); got != "agy_builtin" || !cliSnapshotAllows("agy-claude") {
		t.Fatalf("race seed %s", got)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var loginN atomic.Int32
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		switch strings.Join(argv, " ") {
		case "agy login --status":
			if loginN.Add(1) == 1 {
				return "", 0, nil
			}
			return "", 7, nil
		case "agy models":
			once.Do(func() { close(entered) })
			<-release
			return agyDefaultSonnetModel + "-medium\n" + agyDefaultOpusModel + "-medium\n", 0, nil
		default:
			return "", 1, nil
		}
	}
	var closeOnce sync.Once
	openRelease := func() { closeOnce.Do(func() { close(release) }) }
	t.Cleanup(openRelease)
	done := make(chan string, 1)
	go func() { done <- refreshAGYStatus(context.Background(), "", "") }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("old models did not start")
	}
	if got = refreshAGYStatus(context.Background(), "", ""); got != "unverified" {
		t.Fatalf("new login %s", got)
	}
	openRelease()
	select {
	case old := <-done:
		if old != "unverified" || requireSubscription("agy", old) == nil {
			t.Fatalf("old return %s", old)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("old probe stuck")
	}
	for _, name := range []string{"agy", "agy-claude:sonnet", "agy-claude:opus"} {
		st, ok := readCLISubSnapshot(name)
		if !ok || st != "unverified" || cliSnapshotAllows("agy-claude") {
			t.Fatalf("stale overwrite %s %q %v", name, st, ok)
		}
	}
}

func TestBladeLiveReceiptSubscriptionStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix dispatch stub")
	}
	oldExec, oldLook := bladeExecStatus, bladeLookPath
	t.Cleanup(func() {
		bladeExecStatus, bladeLookPath = oldExec, oldLook
		resetCLISubSnapshots()
	})
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(dir, name)
		script := "#!/bin/sh\n/bin/cat >/dev/null || exit 1\n" + body
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("claude", `printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}}'`)
	write("agy", `printf '%s\n' '{"event":"result","result":{"response":"ok"}}'`)
	t.Setenv("PATH", dir)
	bladeLookPath = func(name string) (string, error) {
		if name == "claude" || name == "agy" {
			return filepath.Join(dir, name), nil
		}
		return "", errors.New("missing")
	}
	var mu sync.Mutex
	var cmds []string
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		mu.Lock()
		cmds = append(cmds, strings.Join(argv, " "))
		mu.Unlock()
		switch strings.Join(argv, " ") {
		case "claude auth status --json":
			return `{"loggedIn":true,"authMethod":"oauth","apiProvider":"firstParty"}`, 0, nil
		case "agy login --status":
			return "", 0, nil
		case "agy models":
			return agyDefaultSonnetModel + "-medium\n", 0, nil
		default:
			return "", 1, nil
		}
	}
	wd := t.TempDir()
	check := func(via, want string, n int) {
		t.Helper()
		mu.Lock()
		cmds = nil
		mu.Unlock()
		code, out, errText := captureRun(t, "blade", "--state-dir", testStateDir(t), "--via", via, "--worktree", wd, "--prompt", "ping", "--json")
		var doc map[string]any
		if code != 0 || json.Unmarshal([]byte(out), &doc) != nil || doc["exec_ok"] != true || doc["subscription_status"] != want || len(cmds) != n {
			t.Fatalf("%s code=%d status=%v cmds=%v out=%s err=%s", via, code, doc["subscription_status"], cmds, out, errText)
		}
	}
	check("claude", "verified", 1)
	check("agy", "agy_builtin", 2)
}
