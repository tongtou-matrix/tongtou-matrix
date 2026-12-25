//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDesktopBusinessMethodMediaCacheAndBodyLimit(t *testing.T) {
	state := testStateDir(t)
	var srv *desktopCoreServer
	ready, mkClient, _, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = state
		o.DrainTimeout = 3 * time.Second
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	base := "https://" + ready.ServerName
	client := mkClient()
	defer func() {
		client.CloseIdleConnections()
		closeStdin()
		select {
		case err := <-doneCh:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("drain did not finish")
		}
	}()
	do := func(method, path, ctype string, body io.Reader, length int64) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, base+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		if length < 0 {
			req.ContentLength = -1
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}
	readCode := func(resp *http.Response) (int, []byte) {
		t.Helper()
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}
	resp := do(http.MethodGet, "/api/v1/models", "", nil, 0)
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("cache %q", resp.Header.Get("Cache-Control"))
	}
	code, _ := readCode(resp)
	if code != http.StatusOK {
		t.Fatalf("models %d", code)
	}
	code, _ = readCode(do(http.MethodHead, "/api/v1/models", "", nil, 0))
	if code != http.StatusMethodNotAllowed {
		t.Fatalf("head %d", code)
	}
	code, _ = readCode(do(http.MethodPost, "/api/v1/not-listed", "", strings.NewReader("x"), int64(len("x"))))
	if code != http.StatusNotFound {
		t.Fatalf("unknown post %d", code)
	}
	code, _ = readCode(do(http.MethodPost, "/api/v1/models", "", strings.NewReader("x"), 1))
	if code != http.StatusMethodNotAllowed {
		t.Fatalf("models post %d", code)
	}
	for _, path := range []string{"/api/v1/worktrees", "/api/v1/pack", "/api/v1/verify"} {
		for _, ctype := range []string{"multipart/form-data; boundary=x", "application/octet-stream", "text/plain"} {
			code, _ = readCode(do(http.MethodPost, path, ctype, strings.NewReader("x"), 1))
			if code != http.StatusUnsupportedMediaType {
				t.Fatalf("%s %s %d", path, ctype, code)
			}
		}
	}
	if code := desktopPostJSON(t, client, base+"/api/v1/session/keys", `{"provider":"deepseek","api_key":"sk-desktop-r2","model":"deepseek-reasoner"}`); code != http.StatusOK {
		t.Fatalf("set key %d", code)
	}
	limit := bodyLimit("/api/v1/security/panic-wipe")
	exact := bytes.Repeat([]byte(" "), int(limit))
	over := bytes.Repeat([]byte(" "), int(limit)+1)
	code, _ = readCode(do(http.MethodPost, "/api/v1/security/panic-wipe", "application/json", bytes.NewReader(over), int64(len(over))))
	if code != http.StatusRequestEntityTooLarge || desktopKeyPresent(srv, "deepseek") == false {
		t.Fatalf("known oversize wipe %d present %v", code, desktopKeyPresent(srv, "deepseek"))
	}
	code, _ = readCode(do(http.MethodPost, "/api/v1/security/panic-wipe", "application/json", bytes.NewReader(over), -1))
	if code != http.StatusRequestEntityTooLarge || !desktopKeyPresent(srv, "deepseek") {
		t.Fatalf("chunked wipe %d present %v", code, desktopKeyPresent(srv, "deepseek"))
	}
	code, _ = readCode(do(http.MethodDelete, "/api/v1/session/keys?provider=deepseek", "application/json", bytes.NewReader(over), int64(len(over))))
	if code != http.StatusRequestEntityTooLarge || !desktopKeyPresent(srv, "deepseek") {
		t.Fatalf("delete oversize %d", code)
	}
	code, _ = readCode(do(http.MethodPost, "/api/v1/autonomous/kill-all", "application/json", bytes.NewReader(over), -1))
	if code != http.StatusRequestEntityTooLarge || desktopPrivilegedDisabled(t, state) {
		t.Fatalf("kill-all oversize %d disabled %v", code, desktopPrivilegedDisabled(t, state))
	}
	code, _ = readCode(do(http.MethodPost, "/api/v1/security/panic-wipe", "application/json", bytes.NewReader(exact), int64(len(exact))))
	if code != http.StatusOK || desktopKeyPresent(srv, "deepseek") {
		t.Fatalf("exact wipe %d present %v", code, desktopKeyPresent(srv, "deepseek"))
	}
}

func desktopPostJSON(t *testing.T, client *http.Client, url, body string) int {
	t.Helper()
	resp, err := client.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func desktopKeyPresent(srv *desktopCoreServer, name string) bool {
	srv.app.studio.mu.RLock()
	defer srv.app.studio.mu.RUnlock()
	return srv.app.studio.creds[name].apiKey != ""
}

func desktopPrivilegedDisabled(t *testing.T, state string) bool {
	t.Helper()
	store, err := autonomousStoreForState(state)
	if err != nil {
		t.Fatal(err)
	}
	return store.PrivilegedDisabled
}

func TestDesktopBusinessZeroCallsStopAndEOF(t *testing.T) {
	var cliHits, httpHits atomic.Int32
	oldExec, oldHTTP := bladeExecStatus, newQuotaHTTPClient
	t.Cleanup(func() {
		bladeExecStatus = oldExec
		newQuotaHTTPClient = oldHTTP
	})
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
		cliHits.Add(1)
		return "", 0, nil
	}
	newQuotaHTTPClient = func(string, string) (*http.Client, error) {
		httpHits.Add(1)
		return &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
		})}, nil
	}
	state := testStateDir(t)
	var srv *desktopCoreServer
	ready, mkClient, _, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = state
		o.DrainTimeout = 3 * time.Second
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	base := "https://" + ready.ServerName
	client := mkClient()
	resp, err := client.Get(base + "/api/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	resp, err = client.Get(base + "/api/v1/quotas")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if cliHits.Load() != 0 || httpHits.Load() != 0 {
		t.Fatalf("calls cli %d http %d", cliHits.Load(), httpHits.Load())
	}
	idCtx := context.WithValue(context.Background(), webIdentityKey{}, webIdentity{
		session: srv.desktopSession, page: srv.desktopPage, life: srv.shutdownCtx, desktop: true,
	})
	runCtx, cancelRun := context.WithCancel(idCtx)
	var execCtx context.Context
	released := make(chan struct{})
	execCtx = srv.app.controls.register(runCtx, managedProcess{ID: "seat-1", RunID: "run-r2", Role: "lead", State: "running", ExitCode: -1}, func() {
		cancelRun()
		close(released)
	})
	defer func() {
		if e := currentExecution(execCtx); e != nil {
			e.hub.mu.Lock()
			e.finishLocked()
			e.hub.mu.Unlock()
		}
	}()
	stopResp, err := client.Post(base+"/api/v1/stream/stop", "application/json", strings.NewReader(`{"run_id":"run-r2","role":"lead"}`))
	if err != nil {
		t.Fatal(err)
	}
	stopRaw, _ := io.ReadAll(stopResp.Body)
	_ = stopResp.Body.Close()
	if stopResp.StatusCode == http.StatusNotFound || !bytes.Contains(stopRaw, []byte(`"ok":true`)) {
		t.Fatalf("stop %d %s", stopResp.StatusCode, stopRaw)
	}
	events, err := client.Get(base + "/api/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	if events.StatusCode != http.StatusOK || !strings.Contains(events.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("events %d %s", events.StatusCode, events.Header.Get("Content-Type"))
	}
	frame := make([]byte, 64)
	if _, err := io.ReadAtLeast(events.Body, frame, 12); err != nil || !bytes.Contains(frame, []byte("data:")) {
		t.Fatalf("frame %q %v", frame, err)
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel the seat")
	}
	if e := currentExecution(execCtx); e != nil {
		e.hub.mu.Lock()
		e.finishLocked()
		e.hub.mu.Unlock()
	}
	closeStdin()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("eof drain exceeded shared budget")
	}
	_ = events.Body.Close()
	client.CloseIdleConnections()
}

func TestDesktopWorktreeCanonicalAndRunnerInit(t *testing.T) {
	base, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp(base, ".tongtou-r2-home-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	root, err := os.MkdirTemp(base, ".tongtou-r2-cwd-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	t.Setenv("HOME", home)
	t.Chdir(root)
	if err := os.Mkdir(filepath.Join(root, "项目"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "项目"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("zh-CN", testStateDir(t), "~/项目"); err == nil {
		t.Fatal("tilde worktree bound")
	}
	stateInCWD := filepath.Join(root, "state-child")
	if err := os.MkdirAll(stateInCWD, 0o700); err != nil {
		t.Fatal(err)
	}
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", stateInCWD, ""); err != nil {
		t.Fatal(err)
	}
	if srv.app.worktree != "" || srv.app.studio.getWorkspace() != "" {
		t.Fatalf("auto bound %q %q", srv.app.worktree, srv.app.studio.getWorkspace())
	}
	if err := srv.bindDesktopBusiness("en", stateInCWD, root); err == nil {
		t.Fatal("explicit worktree overlapped its state directory")
	}
	outer, err := os.MkdirTemp(base, ".tongtou-r2-state-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(outer) })
	if err := os.Mkdir(filepath.Join(outer, "cwd"), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(outer, "cwd")
	t.Chdir(nested)
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", outer, ""); err != nil {
		t.Fatal(err)
	}
	if srv.app.worktree != "" || srv.app.studio.getWorkspace() != "" {
		t.Fatalf("cwd inside state bound %q", srv.app.worktree)
	}
	repo := realTemp(t, t.TempDir())
	gitInitRepo(t, repo)
	state := testStateDir(t)
	evidence := filepath.Join(state, "test-evidence")
	if err := os.Mkdir(evidence, 0o700); err != nil {
		t.Fatal(err)
	}
	var live *desktopCoreServer
	ready, mkClient, _, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "en"
		o.StateDir = state
		o.Worktree = repo
		o.DrainTimeout = 3 * time.Second
		o.OnServerReady = func(s *desktopCoreServer) { live = s }
	})
	if live.app.worktree != repo || live.app.studio.getWorkspace() != repo {
		t.Fatalf("canonical %q studio %q", live.app.worktree, live.app.studio.getWorkspace())
	}
	if live.app.runner == nil {
		t.Fatal("runner was not initialized")
	}
	client := mkClient()
	resp, err := client.Get("https://" + ready.ServerName + "/api/v1/tests/evidence")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("evidence %d %s", resp.StatusCode, body)
	}
	live.app.runner.command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "/bin/sh", "-c", "exit 0")
	}
	other := realTemp(t, t.TempDir())
	info, err := os.Stat(other)
	if err != nil {
		t.Fatal(err)
	}
	live.app.runner.rememberTab(other, info)
	if !live.app.runner.tabSelected(other) {
		t.Fatal("parallel tab was not bound")
	}
	runResp, err := client.Post("https://"+ready.ServerName+"/api/v1/tests/run", "application/json", strings.NewReader(`{"confirmed":true,"preset":"go_test","timeout_seconds":5}`))
	if err != nil {
		t.Fatal(err)
	}
	runRaw, _ := io.ReadAll(runResp.Body)
	_ = runResp.Body.Close()
	if runResp.StatusCode != http.StatusAccepted {
		t.Fatalf("run %d %s", runResp.StatusCode, runRaw)
	}
	var started struct {
		Process struct {
			ID string `json:"id"`
		} `json:"process"`
	}
	if json.Unmarshal(runRaw, &started) != nil || started.Process.ID == "" {
		t.Fatalf("process %s", runRaw)
	}
	listResp, err := client.Get("https://" + ready.ServerName + "/api/v1/processes")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, listResp.Body)
	_ = listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("processes %d", listResp.StatusCode)
	}
	killBody := `{"id":"` + started.Process.ID + `"}`
	killResp, err := client.Post("https://"+ready.ServerName+"/api/v1/processes/kill", "application/json", strings.NewReader(killBody))
	if err != nil {
		t.Fatal(err)
	}
	killRaw, _ := io.ReadAll(killResp.Body)
	_ = killResp.Body.Close()
	if killResp.StatusCode >= 400 || !bytes.Contains(killRaw, []byte(`"ok":true`)) {
		t.Fatalf("kill %d %s", killResp.StatusCode, killRaw)
	}
	client.CloseIdleConnections()
	closeStdin()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runner drain")
	}
}

func realTemp(t *testing.T, dir string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(real)
}

func gitInitRepo(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "desktop@example.com")
	run("config", "user.name", "desktop")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/desktop-r2\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ok_test.go"), []byte("package desktop\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "go.mod", "ok_test.go")
	run("commit", "-m", "init")
}
