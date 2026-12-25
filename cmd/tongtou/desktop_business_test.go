//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDesktopBusinessRoutesGuardsAndGitBoundary(t *testing.T) {
	state := testStateDir(t)
	var srv *desktopCoreServer
	ready, mkClient, _, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = state
		o.DrainTimeout = 5 * time.Second
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	base := "https://" + ready.ServerName
	bare := httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, bare)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing mTLS cert: %d", rec.Code)
	}
	client := mkClient()
	get := func(path string) (int, []byte) {
		t.Helper()
		resp, err := client.Get(base + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body
	}
	code, body := get("/api/v1/models")
	if code != http.StatusOK {
		t.Fatalf("models %d %s", code, body)
	}
	var models struct {
		Guidance []string `json:"guidance"`
	}
	if json.Unmarshal(body, &models) != nil || len(models.Guidance) != 3 {
		t.Fatalf("guidance %s", body)
	}
	for i, line := range sharedGuidanceLines() {
		if models.Guidance[i] != line {
			t.Fatalf("guidance line %d %q", i, models.Guidance[i])
		}
	}
	if code, body = get("/api/v1/quotas"); code != http.StatusOK || !bytes.Contains(body, []byte("{")) {
		t.Fatalf("quotas %d %s", code, body)
	}
	for _, path := range []string{"/api/v1/workspace", "/api/v1/threads", "/api/v1/worktrees"} {
		if code, body = get(path); code != http.StatusOK {
			t.Fatalf("%s %d %s", path, code, body)
		}
	}
	post := func(path, ctype, payload string) int {
		t.Helper()
		resp, err := client.Post(base+path, ctype, strings.NewReader(payload))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	keyBody := `{"provider":"deepseek","api_key":"sk-desktop-test","model":"deepseek-reasoner"}`
	if code := post("/api/v1/session/keys", "application/json", keyBody); code != http.StatusOK {
		t.Fatalf("set key %d", code)
	}
	del, err := http.NewRequest(http.MethodDelete, base+"/api/v1/session/keys?provider=deepseek", nil)
	if err != nil {
		t.Fatal(err)
	}
	delResp, err := client.Do(del)
	if err != nil || delResp.StatusCode != http.StatusOK {
		t.Fatalf("delete key %v %v", delResp, err)
	}
	_ = delResp.Body.Close()
	stop := post("/api/v1/stream/stop", "application/json", `{"run_id":"missing-run","role":"lead"}`)
	if stop != http.StatusNotFound && stop != http.StatusOK {
		t.Fatalf("stream stop %d", stop)
	}
	for _, path := range []string{"/api/v1/auth/logout", "/api/v1/auth/tab-ticket", "/api/v1/peer/dispatch", "/api/v1/not-a-route", "/api/v1/pair/start"} {
		if code, _ = get(path); code != http.StatusNotFound {
			t.Fatalf("%s %d", path, code)
		}
	}
	if code, _ = get("/api/v1/session/keys"); code != http.StatusMethodNotAllowed {
		t.Fatalf("method %d", code)
	}
	if code := post("/api/v1/stream/stop", "text/plain", `{"run_id":"x","role":"lead"}`); code != http.StatusUnsupportedMediaType {
		t.Fatalf("media %d", code)
	}
	huge := `{"provider":"deepseek","api_key":"` + strings.Repeat("k", 70<<10) + `","model":"deepseek-reasoner"}`
	if code := post("/api/v1/session/keys", "application/json", huge); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body %d", code)
	}
	override, err := http.NewRequest(http.MethodPost, base+"/api/v1/stream/stop", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	override.Header.Set("Content-Type", "application/json")
	override.Header.Set("X-HTTP-Method-Override", "GET")
	overResp, err := client.Do(override)
	if err != nil || overResp.StatusCode != http.StatusForbidden {
		t.Fatalf("override %v %v", overResp, err)
	}
	_ = overResp.Body.Close()
	probeResp, err := client.Post(base+"/api/v1/subprocess/probe", "application/json", strings.NewReader(`{"action":"git_version"}`))
	if err != nil {
		t.Fatal(err)
	}
	probeRaw, _ := io.ReadAll(probeResp.Body)
	_ = probeResp.Body.Close()
	if probeResp.StatusCode != http.StatusOK || !bytes.Contains(probeRaw, []byte("git version")) {
		t.Fatalf("git version probe %d %s", probeResp.StatusCode, probeRaw)
	}
	eventsResp, err := client.Get(base + "/api/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	readDone := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, eventsResp.Body); readDone <- err }()
	time.Sleep(100 * time.Millisecond)
	srv.Close()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight events request was not cancelled")
	}
	if srv.shutdownCtx == nil || srv.shutdownCtx.Err() == nil {
		t.Fatal("shutdown context stayed open")
	}
	_ = eventsResp.Body.Close()
	client.CloseIdleConnections()
	closeStdin()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("drain did not finish")
	}
}

func TestDesktopBusinessRejectsSymlinkWorktree(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "escape")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	srv := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	err := srv.bindDesktopBusiness("zh-CN", testStateDir(t), link)
	if err == nil || !strings.Contains(err.Error(), "worktree") {
		t.Fatalf("symlink worktree err=%v", err)
	}
	if err := runDesktopCore([]string{"--worktree", link, "--state-dir", testStateDir(t), "--locale", "zh-CN"}); err == nil || !strings.Contains(err.Error(), "worktree") {
		t.Fatalf("cli worktree err=%v", err)
	}
}
