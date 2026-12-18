package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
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
	app, err := newConfiguredWebApp("en", testStateDir(t), "", false)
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
	if audit["valid"] != true || audit["count"].(float64) != 0 || audit["latest_hash"] != "" {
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
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/", "/index.html", "/logo.jpg",
		"/css/tokens.css", "/css/base.css", "/css/onboarding.css", "/css/layout.css", "/css/pane.css", "/css/markdown.css",
		"/js/main.js", "/js/store.js", "/js/api.js", "/js/i18n.js", "/js/dom.js", "/js/markdown.js",
		"/js/utils/seats.js", "/js/utils/files.js", "/js/utils/export.js",
		"/js/views/onboarding.js", "/js/views/provider_card.js", "/js/views/custom_provider.js",
		"/js/views/sidebar.js", "/js/views/toolbar.js", "/js/views/workspace_grid.js",
		"/js/views/pane.js", "/js/views/seat_picker.js", "/js/views/stream.js",
		"/js/views/autonomous.js", "/js/views/drawers.js", "/js/views/palette.js",
	} {
		got := webRequest(app, path, "", "127.0.0.1:5000", "")
		csp := got.Header().Get("Content-Security-Policy")
		cc := got.Header().Get("Cache-Control")
		if got.Code != 200 || got.Body.Len() == 0 || !strings.Contains(csp, "script-src 'self';") || !strings.Contains(cc, "no-store") {
			t.Fatalf("static %s: %d, CSP %q, Cache-Control %q", path, got.Code, csp, cc)
		}
		cleanPath := strings.Split(path, "?")[0]
		if typ := got.Header().Get("Content-Type"); strings.HasSuffix(cleanPath, ".js") && typ != "text/javascript; charset=utf-8" {
			t.Errorf("static %s: unexpected MIME %q", path, typ)
		}
	}
	for _, path := range []string{"/embed.go", "/unknown.js", "/web/", "/modules/app.js"} {
		if got := webRequest(app, path, "", "127.0.0.1:5000", ""); got.Code != http.StatusNotFound {
			t.Errorf("unexpected static entry %s: %d", path, got.Code)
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

func workbenchRequest(app *webApp, method, name, body, token, host, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1/"+name, strings.NewReader(body))
	r.Host = host
	r.Header.Set("X-Tongtou-Token", token)
	r.Header.Set("Origin", origin)
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, r)
	return w
}

func TestWorkbenchAuthAndMethods(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	const host, origin = "[::1]", "http://[::1]"
	for _, tc := range []struct{ method, name, body, field string }{
		{"POST", "demo/run", "", "checks"},
		{"POST", "demo/tamper", `{"tamper":true}`, "original_sha256"},
		{"POST", "redact", `{"text":"password=synthetic-sample /Users/example/log"}`, "redacted"},
		{"POST", "provenance/check", `{"mode":"solo","author":{"name":"codex","provider":"openai","route_type":"official_cli"}}`, "grade"},
		{"GET", "mcp-snippet", "", "codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, auth := range []struct {
				token, host, origin string
				status              int
			}{
				{"", host, origin, 401}, {strings.Repeat("x", 64), host, origin, 401},
				{app.token, "example.org", origin, 403}, {app.token, host, "https://example.org", 403},
				{app.token, host, "http://example.org@localhost", 403}, {app.token, host, "null", 403},
				{app.token, host, origin, 200},
			} {
				w := workbenchRequest(app, tc.method, tc.name, tc.body, auth.token, auth.host, auth.origin)
				if w.Code != auth.status {
					t.Fatalf("got %d want %d", w.Code, auth.status)
				}
				if auth.status == 200 {
					var data map[string]any
					if json.Unmarshal(w.Body.Bytes(), &data) != nil || data[tc.field] == nil || w.Header().Get("Cache-Control") != "no-store" {
						t.Fatal("missing response field or cache control")
					}
				}
			}
			if w := workbenchRequest(app, "PUT", tc.name, "", app.token, host, origin); w.Code != 405 {
				t.Fatalf("wrong method: %d", w.Code)
			}
			if tc.method == "POST" {
				if w := workbenchRequest(app, tc.method, tc.name, tc.body+strings.Repeat(" ", 65537), app.token, host, origin); w.Code != 413 {
					t.Fatalf("oversize: %d", w.Code)
				}
			}
		})
	}
}

func TestWorkbenchRejectsInvalidPayloads(t *testing.T) {
	app, err := newConfiguredWebApp("en", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, body string }{
		{"demo/run", "{}{}"}, {"demo/tamper", "{}"}, {"demo/tamper", `{"tamper":null}`},
		{"demo/tamper", `{"tamper":false,"tamper":true}`},
		{"redact", `{"text":1}`}, {"redact", `{"text":"x","api_key":"synthetic-value"}`},
		{"provenance/check", `{"mode":"solo","author":{"api_key":"synthetic-value"}}`},
	} {
		w := workbenchRequest(app, "POST", tc.name, tc.body, app.token, "localhost", "http://localhost")
		if w.Code != 400 || strings.Contains(w.Body.String(), "synthetic-value") {
			t.Errorf("%s: %d", tc.name, w.Code)
		}
	}
}

func TestWorkbenchRedactionAndLimits(t *testing.T) {
	app, err := newConfiguredWebApp("en", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	scan := func(body string) *httptest.ResponseRecorder {
		return workbenchRequest(app, "POST", "redact", body, app.token, "localhost", "http://localhost")
	}
	body := `{"text":"password=synthetic-value /Users/example/private.txt"}`
	w := scan(body + strings.Repeat(" ", 65536-len(body)))
	var data struct {
		Redacted string
		Changed  bool
		Counts   map[string]int
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || !data.Changed || data.Counts["secrets"] != 1 || data.Counts["paths"] != 1 ||
		strings.Contains(w.Body.String(), "synthetic-value") || strings.Contains(w.Body.String(), "private.txt") {
		t.Fatal("redaction or counts failed at 64 KiB")
	}
	if w := scan(`{"text":"unchanged"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"changed":false`) {
		t.Fatal("unchanged input")
	}
}

func TestWorkbenchMCPAndSnapshot(t *testing.T) {
	app, err := newConfiguredWebApp("en", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	w := webRequest(app, "/api/v1/mcp-snippet", app.token, "[::1]", "http://[::1]")
	var configs map[string]json.RawMessage
	if json.Unmarshal(w.Body.Bytes(), &configs) != nil {
		t.Fatal("missing configs")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for client, root := range map[string]string{"claude": "mcpServers", "cursor": "mcpServers", "codex": "mcp_servers"} {
		var config map[string]map[string]struct {
			Command string
			Args    []string
		}
		if json.Unmarshal(configs[client], &config) != nil {
			t.Fatal(client)
		}
		tool := config[root]["tongtou"]
		if tool.Command != exe || len(tool.Args) != 3 || tool.Args[0] != "mcp" || tool.Args[1] != "--state-dir" || tool.Args[2] != app.state.dir {
			t.Fatal(client)
		}
	}
	t.Setenv("TONGTOU_OPENAI_API_KEY", "sentinel-do-not-return")
	if err := app.state.record("sample", "test", "{}"); err != nil {
		t.Fatal(err)
	}
	snapshot, err := app.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil || strings.Contains(string(raw), "sentinel-do-not-return") {
		t.Fatal("snapshot leaked env")
	}
	audit := snapshot["audit"].(map[string]any)
	if !hexDigest.MatchString(audit["latest_hash"].(string)) || audit["valid"] != true {
		t.Fatal("invalid audit report")
	}
}

func TestWebStructuredLogs(t *testing.T) {
	input := `{"password":"synthetic-test","lines":["\u002fUsers/example/private"],"id":9007199254740993}`
	clean, err := cleanWebLog(input)
	if err != nil || !json.Valid([]byte(clean)) || !strings.Contains(clean, "[REDACTED]") || !strings.Contains(clean, "[PATH]") ||
		!strings.Contains(clean, "9007199254740993") || strings.Contains(clean, "private") || strings.Contains(clean, "synthetic-test") {
		t.Fatal("structured redaction failed")
	}
	if clean, err := cleanWebLog(`{ "id": 42 }`); err != nil || clean != `{ "id": 42 }` {
		t.Fatal("changed clean input")
	}
}
