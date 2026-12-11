package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebRejectsPublicBind(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.0.2.1:80", ":8080", "[::]:0", "localhost:bad"} {
		if _, err := validListenAddr(addr); err == nil {
			t.Fatalf("accepted %q", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:0", "[::1]:0", "localhost:8080"} {
		if _, err := validListenAddr(addr); err != nil {
			t.Fatalf("rejected %q: %v", addr, err)
		}
	}
	if code, _, _ := captureRun(t, "web", "--addr", "0.0.0.0:0"); code != 1 {
		t.Fatalf("public bind exit: %d", code)
	}
}

func webRequest(app *webApp, path, token, host, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if host != "" {
		r.Host = host
	}
	if token != "" {
		r.Header.Set("X-Tongtou-Token", token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, r)
	return w
}

func TestWebCapabilityAndSnapshot(t *testing.T) {
	app, err := newWebApp("en")
	if err != nil {
		t.Fatal(err)
	}
	if len(app.token) != 64 {
		t.Fatal("token length")
	}
	if got := webRequest(app, "/api/v1/snapshot", "", "127.0.0.1:5000", ""); got.Code != 401 {
		t.Fatalf("missing token: %d", got.Code)
	}
	if got := webRequest(app, "/api/v1/unknown", "", "127.0.0.1:5000", ""); got.Code != 401 {
		t.Fatalf("unknown API without token: %d", got.Code)
	}
	if got := webRequest(app, "/api/v1/snapshot", "wrong", "127.0.0.1:5000", ""); got.Code != 401 {
		t.Fatalf("wrong token: %d", got.Code)
	}
	if got := webRequest(app, "/api/v1/snapshot", app.token, "attacker.example", ""); got.Code != 403 {
		t.Fatalf("host rebinding: %d", got.Code)
	}
	if got := webRequest(app, "/api/v1/snapshot", app.token, "127.0.0.1:5000", "https://attacker.example"); got.Code != 403 {
		t.Fatalf("origin: %d", got.Code)
	}
	good := webRequest(app, "/api/v1/snapshot", app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if good.Code != 200 {
		t.Fatalf("snapshot: %d %q", good.Code, good.Body.String())
	}
	var data map[string]any
	if err := json.Unmarshal(good.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if data["snapshot_id"] == "" || data["seats_readiness"] == nil || data["audit"] == nil {
		t.Fatalf("incomplete snapshot: %v", data)
	}
	audit := data["audit"].(map[string]any)
	if audit["valid"] != true || audit["count"].(float64) < 1 {
		t.Fatalf("audit: %v", audit)
	}
	if got := webRequest(app, "/api/v1/diff?snapshot_id=stale", app.token, "127.0.0.1:5000", ""); got.Code != 409 {
		t.Fatalf("stale diff: %d", got.Code)
	}
	path := "/api/v1/diff?snapshot_id=" + data["snapshot_id"].(string)
	if got := webRequest(app, path, app.token, "127.0.0.1:5000", ""); got.Code != 200 || !strings.Contains(got.Body.String(), `"items":[]`) {
		t.Fatalf("diff: %d %q", got.Code, got.Body.String())
	}
}

func TestWebStaticAndEventStream(t *testing.T) {
	app, err := newWebApp("zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/app.css", "/app.js"} {
		got := webRequest(app, path, "", "127.0.0.1:5000", "")
		if got.Code != 200 || got.Body.Len() == 0 || got.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("static %s: %d", path, got.Code)
		}
	}
	server := httptest.NewServer(app.handler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+app.token)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("event status: %d", resp.StatusCode)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "event: snapshot\n" {
		t.Fatalf("event frame: %q %v", line, err)
	}
}
