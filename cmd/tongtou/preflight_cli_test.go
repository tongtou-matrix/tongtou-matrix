package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

var _ adapter.RouteProber = (*countingProbe)(nil)

type countingProbe struct {
	calls int
	first func()
}

func (c *countingProbe) hit() {
	if c.calls == 0 && c.first != nil {
		c.first()
	}
	c.calls++
}
func (c *countingProbe) BinaryFound(context.Context, string) bool {
	c.hit()
	return true
}
func (c *countingProbe) CLILoginPresent(context.Context, string) bool {
	c.hit()
	return true
}
func (c *countingProbe) APIEnvPresent(context.Context, string) bool {
	c.hit()
	return false
}
func (c *countingProbe) LoopbackStatus(context.Context, string) (int, error) {
	c.hit()
	return 200, nil
}
func (c *countingProbe) HostReachable(context.Context, string) bool {
	c.hit()
	return true
}
func (c *countingProbe) EndpointStatus(context.Context, string) (int, error) {
	c.hit()
	return 200, nil
}

func TestPreflightInventoryDoesNotProbe(t *testing.T) {
	p := &countingProbe{}
	prevP, prevO := preflightProbe, preflightOut
	t.Cleanup(func() { preflightProbe, preflightOut = prevP, prevO })
	preflightProbe = p
	prevF := preflightFacts
	preflightFacts = func() adapter.LocalFacts { return adapter.LocalFacts{} }
	t.Cleanup(func() { preflightFacts = prevF })
	var buf bytes.Buffer
	preflightOut = &buf
	if err := runPreflightCmd([]string{"--json"}); err != nil {
		t.Fatal(err)
	}
	if p.calls != 0 {
		t.Fatalf("inventory calls %d", p.calls)
	}
	out := buf.String()
	if !strings.Contains(out, "多厂商开放接入（路线核验待执行）") || strings.Contains(out, "已实核") {
		t.Fatal(out)
	}
	if !strings.Contains(out, "立即配置路线") || !strings.Contains(out, "tongtou seats / settings:routes") {
		t.Fatal(out)
	}
	if strings.Contains(out, "11 家已认证供应商") {
		t.Fatal(out)
	}
}

func TestPreflightTextListsDisclosures(t *testing.T) {
	prevO := preflightOut
	prevF := preflightFacts
	t.Cleanup(func() {
		preflightOut = prevO
		preflightFacts = prevF
	})
	preflightFacts = func() adapter.LocalFacts { return adapter.LocalFacts{} }
	var buf bytes.Buffer
	preflightOut = &buf
	if err := runPreflightCmd(nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, part := range []string{"cli:claude", "需配置", "不可用", "读本地=是", "外发=是", "计费=是", "外发=否", "计费=否", "tongtou seats / settings:routes"} {
		if !strings.Contains(out, part) {
			t.Fatalf("missing %s in %s", part, out)
		}
	}
}

func TestPreflightHelpAndEqualsRoute(t *testing.T) {
	prevO, prevP := preflightOut, preflightProbe
	t.Cleanup(func() { preflightOut, preflightProbe = prevO, prevP })
	var buf bytes.Buffer
	preflightOut = &buf
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		buf.Reset()
		if err := runPreflightCmd(args); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), "--check-route=ID") {
			t.Fatal(buf.String())
		}
	}
	p := &countingProbe{}
	preflightProbe = p
	buf.Reset()
	if err := runPreflightCmd([]string{"--check-route=cli:grok", "--user-confirm", "--json"}); err != nil {
		t.Fatal(err)
	}
	if p.calls == 0 || !strings.Contains(buf.String(), "preflight.connectivity_checked") {
		t.Fatalf("calls %d out %s", p.calls, buf.String())
	}
}

func TestPreflightCheckRequiresConfirm(t *testing.T) {
	p := &countingProbe{}
	prevP, prevO := preflightProbe, preflightOut
	t.Cleanup(func() { preflightProbe, preflightOut = prevP, prevO })
	preflightProbe = p
	preflightOut = &bytes.Buffer{}
	if err := runPreflightCmd([]string{"--check-route", "cli:grok"}); err == nil {
		t.Fatal("missing confirmation")
	}
	if p.calls != 0 {
		t.Fatalf("unconfirmed calls %d", p.calls)
	}
}

func TestPreflightCheckUsesConfirmedProber(t *testing.T) {
	p := &countingProbe{}
	prevP, prevO := preflightProbe, preflightOut
	t.Cleanup(func() { preflightProbe, preflightOut = prevP, prevO })
	preflightProbe = p
	var buf bytes.Buffer
	preflightOut = &buf
	if err := runPreflightCmd([]string{"--check-route", "cli:grok", "--user-confirm", "--json"}); err != nil {
		t.Fatal(err)
	}
	if p.calls == 0 {
		t.Fatal("confirmed check did not probe")
	}
	if !strings.Contains(buf.String(), "preflight.connectivity_checked") {
		t.Fatal(buf.String())
	}
}

func TestDoctorMatchesPreflightInventory(t *testing.T) {
	prevO, prevF := preflightOut, preflightFacts
	t.Cleanup(func() { preflightOut, preflightFacts = prevO, prevF })
	preflightFacts = func() adapter.LocalFacts { return adapter.LocalFacts{} }
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy", desktopManagedLoopbackKey} {
		t.Setenv(key, "")
	}
	t.Setenv("HTTP_PROXY", "http://user:secret-token@203.0.113.9:9")
	t.Setenv("NO_PROXY", desktopNoProxyValue)
	t.Setenv("no_proxy", desktopNoProxyValue)
	var doctor, pre bytes.Buffer
	preflightOut = &doctor
	if code := run([]string{"doctor", "--json"}); code != 0 {
		t.Fatalf("doctor %d", code)
	}
	preflightOut = &pre
	if code := run([]string{"preflight", "--json"}); code != 0 {
		t.Fatalf("preflight %d", code)
	}
	if doctor.String() != pre.String() {
		t.Fatalf("doctor diverged\n%s\n%s", doctor.String(), pre.String())
	}
	out := doctor.String()
	for _, part := range []string{
		`"http_proxy":"present"`, `"https_proxy":"absent"`, `"NO_PROXY":"match"`, `"no_proxy":"match"`,
		`"desktop_loopback":"not_managed"`, `"loopback_ipv4":"not_checked"`, `"loopback_ipv6":"not_checked"`,
		`"env_alone_is_fault":false`,
		"本地页面白屏先从应用重开本地地址，第三方登录页裂图或按钮无反应先在同一浏览器重试并核对代理分流与浏览器安全 DNS。",
		"高级排查可逐项核对回环绕过例外、TUN 分流与安全 DNS 策略（每次只对照一项并可还原）。",
		"本程序绝不会自动修改系统代理、hosts、DNS、证书或安全开关。",
	} {
		if !strings.Contains(out, part) {
			t.Fatalf("missing %s in %s", part, out)
		}
	}
	if strings.Contains(out, "secret-token") || strings.Contains(out, "203.0.113.9") {
		t.Fatal(out)
	}
	if code, help, _ := captureRun(t, "--help"); code != 0 || !strings.Contains(help, "preflight | doctor") {
		t.Fatalf("usage %d %q", code, help)
	}
	doctor.Reset()
	preflightOut = &doctor
	if code := run([]string{"doctor", "--help"}); code != 0 || !strings.Contains(doctor.String(), "preflight | doctor") {
		t.Fatalf("doctor help %d %q", code, doctor.String())
	}
}

func TestDoctorMissingProxyIsNotAFault(t *testing.T) {
	prevO, prevF := preflightOut, preflightFacts
	t.Cleanup(func() { preflightOut, preflightFacts = prevO, prevF })
	preflightFacts = func() adapter.LocalFacts { return adapter.LocalFacts{} }
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy", desktopManagedLoopbackKey} {
		t.Setenv(key, "")
	}
	var buf bytes.Buffer
	preflightOut = &buf
	if code := run([]string{"doctor"}); code != 0 {
		t.Fatalf("doctor %d", code)
	}
	out := buf.String()
	for _, part := range []string{"proxy http=absent https=absent all=absent", "NO_PROXY=absent no_proxy=absent desktop_loopback=not_managed", "loopback ipv4=not_checked ipv6=not_checked", "本程序绝不会自动修改系统代理、hosts、DNS、证书或安全开关。"} {
		if !strings.Contains(out, part) {
			t.Fatalf("missing %s in %s", part, out)
		}
	}
	buf.Reset()
	t.Setenv("NO_PROXY", desktopNoProxyValue)
	if err := runPreflightCmd([]string{"--json"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"desktop_loopback":"not_managed"`) || !strings.Contains(buf.String(), `"env_alone_is_fault":false`) {
		t.Fatal(buf.String())
	}
	folded := map[string]string{
		strings.ToUpper(desktopManagedLoopbackKey): "1",
		"NO_PROXY": desktopNoProxyValue,
	}
	fold := func(k string) string { return folded[strings.ToUpper(k)] }
	if buildLocalTransportReport(fold, nil, nil).DesktopLoopback != "managed_by_app" {
		t.Fatal("folded parent marker")
	}
	folded[strings.ToUpper(desktopManagedLoopbackKey)] = ""
	if buildLocalTransportReport(fold, nil, nil).DesktopLoopback != "not_managed" {
		t.Fatal("case-folded managed marker survived clear")
	}
}

func TestConfirmedDisclosure(t *testing.T) {
	p := &countingProbe{}
	prevP, prevO := preflightProbe, preflightOut
	t.Cleanup(func() { preflightProbe, preflightOut = prevP, prevO })
	preflightProbe = p
	check := func(cmd, id string, allowGstatic bool) string {
		t.Helper()
		var buf bytes.Buffer
		preflightOut = &buf
		if code := run([]string{cmd, "--check-route", id, "--user-confirm", "--json"}); code != 0 {
			t.Fatalf("%s %s: %d %s", cmd, id, code, buf.String())
		}
		out := buf.String()
		if !strings.Contains(out, "不向目标站发送模型密钥、登录凭据或业务内容；已配置代理可能执行其自身认证") || !strings.Contains(out, `"method":"GET"`) || !strings.Contains(out, `"egress_ip_visibility":"destination_sees_egress_ip_not_recorded_by_app"`) || !strings.Contains(out, `"cost":"zero"`) {
			t.Fatal(out)
		}
		if strings.Contains(out, "gstatic.com") != allowGstatic {
			t.Fatalf("gstatic=%v out=%s", allowGstatic, out)
		}
		return out
	}
	claude := check("doctor", "cli:claude", false)
	if !strings.Contains(claude, `"destination":"api.anthropic.com"`) || !strings.Contains(claude, `"extra_host":""`) {
		t.Fatal(claude)
	}
	gemini := check("preflight", "cli:gemini", true)
	if !strings.Contains(gemini, `"destination":"generativelanguage.googleapis.com"`) || !strings.Contains(gemini, `"extra_host":"gstatic.com"`) {
		t.Fatal(gemini)
	}
	check("doctor", "api:glm", false)
	if p.calls == 0 {
		t.Fatal("confirmed check did not probe")
	}
}

func TestProbeFailureHidesRawError(t *testing.T) {
	prevRun, prevO, prevP := runConfirmedProbe, preflightOut, preflightProbe
	t.Cleanup(func() { runConfirmedProbe, preflightOut, preflightProbe = prevRun, prevO, prevP })
	const secret = "http://user:secret-token@203.0.113.9:9"
	runConfirmedProbe = func(context.Context, adapter.CheckRequest, adapter.RouteProber) (adapter.DiagReport, error) {
		return adapter.DiagReport{}, errors.New("proxy " + secret + " Proxy-Authorization leaked")
	}
	var buf bytes.Buffer
	preflightOut = &buf
	err := runPreflightCmd([]string{"--check-route", "cli:claude", "--user-confirm"})
	if err == nil || err.Error() != "preflight: probe failed" || strings.Contains(err.Error()+buf.String(), "secret-token") || strings.Contains(err.Error()+buf.String(), "203.0.113.9") {
		t.Fatalf("err=%v out=%s", err, buf.String())
	}
	runConfirmedProbe = prevRun
	preflightProbe = nil
	err = runPreflightCmd([]string{"--check-route", "cli:claude", "--user-confirm"})
	if err != adapter.ErrPreflightProberMissing || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

func TestLocalTransportDecouplesManagedFlag(t *testing.T) {
	same := map[string]string{
		"HTTP_PROXY": "http://user:secret-token@203.0.113.9:9",
		"NO_PROXY":   desktopNoProxyValue,
		"no_proxy":   desktopNoProxyValue,
	}
	lookup := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	rep := buildLocalTransportReport(lookup(same), nil, nil)
	if rep.DesktopLoopback != "not_managed" || rep.HTTPProxy != "present" || rep.NOProxy != "match" || rep.EnvAloneIsFault {
		t.Fatalf("%+v", rep)
	}
	same[desktopManagedLoopbackKey] = "1"
	rep = buildLocalTransportReport(lookup(same), nil, nil)
	if rep.DesktopLoopback != "managed_by_app" || strings.Contains(fmt.Sprint(rep), "secret-token") {
		t.Fatalf("%+v", rep)
	}
	on, off := true, false
	rep = buildLocalTransportReport(lookup(nil), &on, &off)
	if rep.LoopbackIPv4 != "listening" || rep.LoopbackIPv6 != "not_applicable" {
		t.Fatalf("ipv4 %+v", rep)
	}
	rep = buildLocalTransportReport(lookup(nil), &off, &on)
	if rep.LoopbackIPv4 != "not_applicable" || rep.LoopbackIPv6 != "listening" {
		t.Fatalf("ipv6 %+v", rep)
	}
	folded := map[string]string{}
	folded[strings.ToUpper("http_proxy")] = ""
	rep = buildLocalTransportReport(func(k string) string { return folded[strings.ToUpper(k)] }, nil, nil)
	if rep.HTTPProxy != "absent" || rep.HTTPSProxy != "absent" {
		t.Fatalf("folded %+v", rep)
	}
}

func TestDisclosureOrderCancelAndRepeat(t *testing.T) {
	p := &countingProbe{}
	prevP, prevO, prevC, prevRun := preflightProbe, preflightOut, preflightBaseCtx, runConfirmedProbe
	t.Cleanup(func() {
		preflightProbe, preflightOut, preflightBaseCtx, runConfirmedProbe = prevP, prevO, prevC, prevRun
	})
	var buf bytes.Buffer
	preflightOut = &buf
	preflightProbe = p
	p.first = func() {
		if !strings.Contains(buf.String(), "不向目标站发送模型密钥、登录凭据或业务内容；已配置代理可能执行其自身认证") {
			t.Fatal(buf.String())
		}
	}
	if err := runPreflightCmd([]string{"--check-route", "cli:claude", "--user-confirm"}); err != nil || p.calls == 0 {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "destination_sees_egress_ip_not_recorded_by_app") {
		t.Fatal(buf.String())
	}
	buf.Reset()
	before := p.calls
	err := runPreflightCmd([]string{"--check-route", "local:ollama", "--json"})
	if !errors.Is(err, adapter.ErrUserConfirmationRequired) || p.calls != before {
		t.Fatal(err, p.calls)
	}
	if !strings.Contains(buf.String(), "127.0.0.1:11434") || !strings.Contains(buf.String(), "loopback_only_no_egress") || strings.Contains(buf.String(), "gstatic.com") {
		t.Fatal(buf.String())
	}
	err = runPreflightCmd([]string{"--check-route", "cli:claude", "--check-route=cli:gemini", "--user-confirm"})
	if err == nil || !strings.Contains(err.Error(), "repeated --check-route") || p.calls != before {
		t.Fatal(err, p.calls)
	}
	parent, cancel := context.WithCancel(context.Background())
	cancel()
	preflightBaseCtx = func() context.Context { return parent }
	buf.Reset()
	err = runPreflightCmd([]string{"--check-route", "cli:claude", "--user-confirm", "--json"})
	if err == nil || err.Error() != "preflight: probe canceled" || p.calls != before || !strings.Contains(buf.String(), "api.anthropic.com") {
		t.Fatalf("cancel err=%v calls=%d out=%s", err, p.calls, buf.String())
	}
	preflightBaseCtx = prevC
	runConfirmedProbe = func(context.Context, adapter.CheckRequest, adapter.RouteProber) (adapter.DiagReport, error) {
		return adapter.DiagReport{}, fmt.Errorf("wrapped secret: %w", adapter.ErrUserConfirmationRequired)
	}
	buf.Reset()
	err = runPreflightCmd([]string{"--check-route", "cli:claude", "--user-confirm", "--json"})
	if err != adapter.ErrUserConfirmationRequired || strings.Contains(err.Error()+buf.String(), "wrapped secret") || !strings.Contains(buf.String(), `"disclosure"`) {
		t.Fatalf("sentinel err=%v out=%s", err, buf.String())
	}
}

func TestGuidanceLiteralsReachModelsAndConnect(t *testing.T) {
	want := []string{
		"本地页面白屏先从应用重开本地地址，第三方登录页裂图或按钮无反应先在同一浏览器重试并核对代理分流与浏览器安全 DNS。",
		"高级排查可逐项核对回环绕过例外、TUN 分流与安全 DNS 策略（每次只对照一项并可还原）。",
		"本程序绝不会自动修改系统代理、hosts、DNS、证书或安全开关。",
	}
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/models", nil)
	signTestRequest(app, req)
	rec := httptest.NewRecorder()
	app.handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var body struct {
		Guidance []string `json:"guidance"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &body) != nil || len(body.Guidance) != len(want) {
		t.Fatal(rec.Body.String())
	}
	for i := range want {
		if body.Guidance[i] != want[i] {
			t.Fatalf("models guidance %d %q", i, body.Guidance[i])
		}
	}
	src, err := os.ReadFile(repoFile("web/connect.js"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	for _, line := range want {
		if strings.Contains(text, line) {
			t.Fatalf("connect.js hardcodes guidance")
		}
	}
	start := strings.Index(text, "function renderReadOnlyGuidance")
	end := strings.Index(text, "export function renderModelsDrawer")
	if start < 0 || end < start || strings.Contains(text[start:end], "api(") || strings.Contains(text[start:end], "fetch(") {
		t.Fatal("guidance render is not offline")
	}
	if !strings.Contains(text, "ctx.guidance") || strings.Contains(text, "凭据迹象") {
		t.Fatal("connect copy")
	}
}
