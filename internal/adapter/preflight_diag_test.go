package adapter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type fakeProbe struct {
	mu     sync.Mutex
	calls  int
	binary map[string]bool
	auth   map[string]bool
	loop   map[string]int
	hosts  map[string]bool
	http   map[string]int
}

func (f *fakeProbe) note() {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
}

func (f *fakeProbe) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeProbe) BinaryFound(context.Context, string) bool {
	f.note()
	return false
}

func (f *fakeProbe) CLILoginPresent(context.Context, string) bool {
	f.note()
	return false
}

func (f *fakeProbe) APIEnvPresent(context.Context, string) bool {
	f.note()
	return false
}

func (f *fakeProbe) LoopbackStatus(context.Context, string) (int, error) {
	f.note()
	return 0, errors.New("unused")
}

func (f *fakeProbe) HostReachable(context.Context, string) bool {
	f.note()
	return false
}

func (f *fakeProbe) EndpointStatus(context.Context, string) (int, error) {
	f.note()
	return 0, errors.New("unused")
}

type scriptProbe struct {
	fakeProbe
	found map[string]bool
	login map[string]bool
	api   map[string]bool
	loop  map[string]int
	host  map[string]bool
	code  map[string]int
	urls  []string
}

func (s *scriptProbe) BinaryFound(_ context.Context, cli string) bool {
	s.note()
	return s.found[cli]
}

func (s *scriptProbe) CLILoginPresent(_ context.Context, id string) bool {
	s.note()
	return s.login[id]
}

func (s *scriptProbe) APIEnvPresent(_ context.Context, id string) bool {
	s.note()
	return s.api[id]
}

func (s *scriptProbe) LoopbackStatus(_ context.Context, rawURL string) (int, error) {
	s.note()
	s.mu.Lock()
	s.urls = append(s.urls, rawURL)
	s.mu.Unlock()
	if code, ok := s.loop[rawURL]; ok {
		return code, nil
	}
	return 0, errors.New("missing loopback")
}

func (s *scriptProbe) HostReachable(_ context.Context, host string) bool {
	s.note()
	return s.host[host]
}

func (s *scriptProbe) EndpointStatus(_ context.Context, id string) (int, error) {
	s.note()
	if code, ok := s.code[id]; ok {
		return code, nil
	}
	return 0, errors.New("missing endpoint")
}

func TestPreflightRejectsSilentCheck(t *testing.T) {
	p := &fakeProbe{}
	_, err := RunUserTriggeredConnectivityCheck(context.Background(), CheckRequest{RouteID: "cli:grok", Seq: 1}, p)
	if !errors.Is(err, ErrUserConfirmationRequired) {
		t.Fatal(err)
	}
	if p.Calls() != 0 {
		t.Fatalf("silent calls %d", p.Calls())
	}
}

func TestPreflightLookPathIsNotEnough(t *testing.T) {
	p := &scriptProbe{found: map[string]bool{"grok": true}, host: map[string]bool{"api.x.ai": true}, code: map[string]int{"cli:grok": 200}}
	rep, err := RunUserTriggeredConnectivityCheck(context.Background(), CheckRequest{RouteID: "cli:grok", UserInitiated: true, Seq: 1}, p)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Segments[0].OK || rep.Segments[0].Code != "cli_unverified" {
		t.Fatalf("local %+v", rep.Segments[0])
	}
	if err := rep.Event.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightGstaticEnvironment(t *testing.T) {
	p := &scriptProbe{
		found: map[string]bool{"gemini": true},
		login: map[string]bool{"cli:gemini": true},
		host:  map[string]bool{"gstatic.com": false, "generativelanguage.googleapis.com": true},
	}
	rep, err := RunUserTriggeredConnectivityCheck(context.Background(), CheckRequest{RouteID: "cli:gemini", UserInitiated: true, Seq: 2}, p)
	if err != nil {
		t.Fatal(err)
	}
	if rep.SoftwareFault || rep.Segments[1].Code != "gstatic_environment" {
		t.Fatalf("%+v", rep.Segments[1])
	}
	if rep.Segments[1].DetailZH != "本次资源探测失败，原因未确定" || rep.AdvancedDetailZH != "高级排查可逐项核对回环绕过例外、TUN 分流与安全 DNS 策略（每次只对照一项并可还原）。" {
		t.Fatalf("detail %q advanced %q", rep.Segments[1].DetailZH, rep.AdvancedDetailZH)
	}
	if strings.Contains(rep.Segments[1].DetailZH, "DoH") || strings.Contains(rep.Segments[1].DetailZH, "Fake-IP") {
		t.Fatalf("neutral detail attributed a cause: %q", rep.Segments[1].DetailZH)
	}
	if rep.Segments[2].Code != "skipped" {
		t.Fatalf("endpoint %+v", rep.Segments[2])
	}
	if err := rep.Event.Validate(); err != nil || !rep.Event.UserInitiated {
		t.Fatal(err)
	}
}

func TestPreflightDomesticStatus(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		part   string
	}{
		{401, "coding_plan_mismatch", "可能原因："},
		{404, "endpoint_product_mismatch", "可能原因："},
		{403, "regional_key_isolation", "可能原因："},
	} {
		p := &scriptProbe{login: map[string]bool{"cli:qwen": true}, found: map[string]bool{"qwen": true}, host: map[string]bool{"dashscope.aliyuncs.com": true}, code: map[string]int{"cli:qwen": tc.status}}
		rep, err := RunUserTriggeredConnectivityCheck(context.Background(), CheckRequest{RouteID: "cli:qwen", UserInitiated: true, Seq: 3}, p)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Segments[2].Code != tc.code || !strings.Contains(rep.Segments[2].DetailZH, tc.part) {
			t.Fatalf("status %d %+v", tc.status, rep.Segments[2])
		}
		if err := rep.Event.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPreflightOllamaUsesNumericLoopback(t *testing.T) {
	raw := "http://127.0.0.1:11434/api/ps"
	p := &scriptProbe{loop: map[string]int{raw: 200}}
	rep, err := RunUserTriggeredConnectivityCheck(context.Background(), CheckRequest{RouteID: "local:ollama", UserInitiated: true, Seq: 4}, p)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Segments[0].OK || rep.Segments[0].Code != "ollama_ps" {
		t.Fatalf("%+v", rep.Segments[0])
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.urls) != 1 || p.urls[0] != raw || strings.Contains(p.urls[0], "localhost") {
		t.Fatal(p.urls)
	}
}

func TestPreflightClaudeIgnoresGstatic(t *testing.T) {
	claude, ok := FindRoute("cli:claude")
	if !ok || claude.ProbeGstatic {
		t.Fatal("claude must not probe gstatic")
	}
	gemini, ok := FindRoute("cli:gemini")
	if !ok || !gemini.ProbeGstatic {
		t.Fatal("gemini must probe gstatic")
	}
	p := &scriptProbe{
		found: map[string]bool{"claude": true},
		login: map[string]bool{"cli:claude": true},
		host:  map[string]bool{"gstatic.com": false, "api.anthropic.com": true},
		code:  map[string]int{"cli:claude": 200},
	}
	rep, err := RunUserTriggeredConnectivityCheck(context.Background(), CheckRequest{RouteID: "cli:claude", UserInitiated: true, Seq: 5}, p)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Segments[1].Code == "gstatic_environment" || rep.Segments[1].Code != "route_reachable" || rep.Segments[2].Code != "endpoint_ok" {
		t.Fatalf("%+v", rep.Segments)
	}
}

func TestPreflightAPIEnvIsNotCLILogin(t *testing.T) {
	p := &scriptProbe{
		found: map[string]bool{"grok": true},
		api:   map[string]bool{"cli:grok": true},
		host:  map[string]bool{"api.x.ai": true},
		code:  map[string]int{"cli:grok": 200},
	}
	rep, err := RunUserTriggeredConnectivityCheck(context.Background(), CheckRequest{RouteID: "cli:grok", UserInitiated: true, Seq: 6}, p)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Segments[0].OK || rep.Segments[0].Code != "cli_unverified" {
		t.Fatalf("%+v", rep.Segments[0])
	}
}

func TestPreflightHTTPDoesNotFollowRedirect(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "https://example.com/off-loopback", http.StatusFound)
	}))
	defer srv.Close()
	status, err := doStatus(context.Background(), srv.URL+"/api/ps")
	if err != nil {
		t.Fatal(err)
	}
	if status != http.StatusFound || hits != 1 {
		t.Fatalf("status %d hits %d", status, hits)
	}
	if _, err := (LiveRouteProber{}).LoopbackStatus(context.Background(), "http://localhost:11434/api/ps"); err == nil {
		t.Fatal("localhost loopback must fail")
	}
}

func TestHostReachableHonorsProxyEnv(t *testing.T) {
	if os.Getenv("TONGTOU_PROXY_CHILD") == "1" {
		if ok := (LiveRouteProber{}).HostReachable(context.Background(), "gstatic.com"); ok {
			t.Fatal("closed proxy tunnel must not look reachable")
		}
		return
	}
	var seen string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Method + " " + r.Host
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			return
		}
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		_ = conn.Close()
	}))
	defer proxy.Close()
	env := make([]string, 0, len(os.Environ())+4)
	for _, item := range os.Environ() {
		switch {
		case strings.HasPrefix(item, "HTTP_PROXY="), strings.HasPrefix(item, "HTTPS_PROXY="), strings.HasPrefix(item, "ALL_PROXY="), strings.HasPrefix(item, "NO_PROXY="),
			strings.HasPrefix(item, "http_proxy="), strings.HasPrefix(item, "https_proxy="), strings.HasPrefix(item, "all_proxy="), strings.HasPrefix(item, "no_proxy="):
			continue
		default:
			env = append(env, item)
		}
	}
	env = append(env, "TONGTOU_PROXY_CHILD=1", "HTTPS_PROXY="+proxy.URL, "HTTP_PROXY="+proxy.URL, "NO_PROXY=")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHostReachableHonorsProxyEnv$", "-test.v=false")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if seen != "CONNECT gstatic.com:443" {
		t.Fatalf("proxy saw %q", seen)
	}
}

// homeLoginProbe uses the production credential stat and a fixed PATH answer.
type homeLoginProbe struct {
	binary string
}

func (h homeLoginProbe) BinaryFound(_ context.Context, cli string) bool { return cli == h.binary }
func (h homeLoginProbe) CLILoginPresent(ctx context.Context, id string) bool {
	return (LiveRouteProber{}).CLILoginPresent(ctx, id)
}
func (h homeLoginProbe) APIEnvPresent(ctx context.Context, id string) bool {
	return (LiveRouteProber{}).APIEnvPresent(ctx, id)
}
func (homeLoginProbe) LoopbackStatus(context.Context, string) (int, error) { return 200, nil }
func (homeLoginProbe) HostReachable(context.Context, string) bool          { return true }
func (homeLoginProbe) EndpointStatus(context.Context, string) (int, error) { return 200, nil }

func TestCLILoginFileTrace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, name := range authEnv {
		t.Setenv(name, "")
	}
	if err := os.Mkdir(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	p := homeLoginProbe{binary: "codex"}
	assertCodexLogin(t, p, false, "需配置", "cli_unverified", true)

	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("model = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if (LiveRouteProber{}).CLILoginPresent(context.Background(), "cli:claude") {
		t.Fatal("settings.json must not count as a Claude login")
	}
	assertCodexLogin(t, p, false, "需配置", "cli_unverified", true)

	t.Setenv("OPENAI_API_KEY", "present")
	assertCodexLogin(t, p, false, "需配置", "cli_unverified", true)

	auth := filepath.Join(home, ".codex", "auth.json")
	for _, body := range []string{
		"",
		"x",
		"{}",
		`{"access_token":"","refresh_token":"","api_key":""}`,
		`{"tokens":{}}`,
	} {
		if err := os.WriteFile(auth, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		assertCodexLogin(t, p, false, "需配置", "cli_unverified", true)
	}
	const synthetic = `{"tokens":{"access_token":"synthetic-access","refresh_token":"synthetic-refresh"}}`
	if err := os.WriteFile(auth, []byte(synthetic), 0o600); err != nil {
		t.Fatal(err)
	}
	grok := filepath.Join(home, ".grok", "auth.json")
	if err := os.Mkdir(filepath.Join(home, ".grok"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(grok, []byte(synthetic), 0o600); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(home, ".claude", ".credentials.json")
	if err := os.WriteFile(claude, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"cli:codex", "cli:grok", "cli:claude"} {
		if (LiveRouteProber{}).CLILoginPresent(context.Background(), id) {
			t.Fatalf("%s login was reported from a credential file", id)
		}
	}
	assertCodexLogin(t, p, false, "需配置", "cli_unverified", true)
	if runtimeGOOSNotWindows() {
		fifo := filepath.Join(home, ".codex", "auth.json")
		if err := os.Remove(fifo); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("mkfifo", fifo).Run(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			_ = (LiveRouteProber{}).CLILoginPresent(context.Background(), "cli:codex")
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
			t.Fatal("CLILoginPresent blocked on a credential fifo")
		}
	}
}

func runtimeGOOSNotWindows() bool { return runtime.GOOS != "windows" }

func TestSharedGuidanceLiterals(t *testing.T) {
	got := []string{GuidanceLocalBlankZH, GuidanceAdvancedCheckZH, GuidanceNoAutoChangeZH}
	want := []string{
		"本地页面白屏先从应用重开本地地址，第三方登录页裂图或按钮无反应先在同一浏览器重试并核对代理分流与浏览器安全 DNS。",
		"高级排查可逐项核对回环绕过例外、TUN 分流与安全 DNS 策略（每次只对照一项并可还原）。",
		"本程序绝不会自动修改系统代理、hosts、DNS、证书或安全开关。",
	}
	if len(got) != len(want) {
		t.Fatal(len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("guidance %d %q", i, got[i])
		}
	}
}

func assertCodexLogin(t *testing.T, p homeLoginProbe, login bool, label, code string, configEntry bool) {
	t.Helper()
	if got := (LiveRouteProber{}).CLILoginPresent(context.Background(), "cli:codex"); got != login {
		t.Fatalf("login %v", got)
	}
	facts := LiveLocalFacts()
	facts.BinaryFound = func(cli string) bool { return p.BinaryFound(context.Background(), cli) }
	routes := ProjectLocalReadiness(DefaultCatalog(), facts)
	var codex CatalogRoute
	for _, r := range routes {
		if r.Entry.ID == "cli:codex" {
			codex = r
		}
		if r.Entry.Status == protocol.RouteAvailable && r.Entry.ID != "cli:codex" {
			t.Fatalf("unexpected available route %s", r.Entry.ID)
		}
	}
	if codex.Entry.LabelZH != label || codex.Entry.Verified || codex.Measured {
		t.Fatalf("codex %+v", codex.Entry)
	}
	view := BuildFirstScreen(routes)
	if view.ShowDirectConfigEntry != configEntry || (configEntry && (view.ConfigEntryLabelZH == "" || view.ConfigEntryTarget == "")) {
		t.Fatalf("config entry %+v", view)
	}
	if configEntry && len(view.AvailableRoutes) != 0 {
		t.Fatalf("available %+v", view.AvailableRoutes)
	}
	rep, err := RunUserTriggeredConnectivityCheck(context.Background(), CheckRequest{RouteID: "cli:codex", UserInitiated: true, Seq: 1}, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Segments) != 3 || rep.Segments[0].Code != code {
		t.Fatalf("%+v", rep.Segments)
	}
	if code == "local_ready" && (!rep.Segments[0].OK || !strings.Contains(rep.Segments[0].DetailZH, "凭据文件") || !strings.Contains(rep.Segments[0].DetailZH, "实测")) {
		t.Fatalf("detail %q", rep.Segments[0].DetailZH)
	}
	if code == "cli_unverified" && rep.Segments[0].OK {
		t.Fatalf("detail %+v", rep.Segments[0])
	}
}
