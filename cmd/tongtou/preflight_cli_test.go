package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

var _ adapter.RouteProber = (*countingProbe)(nil)

type countingProbe struct {
	calls int
}

func (c *countingProbe) BinaryFound(context.Context, string) bool {
	c.calls++
	return true
}
func (c *countingProbe) CLILoginPresent(context.Context, string) bool {
	c.calls++
	return true
}
func (c *countingProbe) APIEnvPresent(context.Context, string) bool {
	c.calls++
	return false
}
func (c *countingProbe) LoopbackStatus(context.Context, string) (int, error) {
	c.calls++
	return 200, nil
}
func (c *countingProbe) HostReachable(context.Context, string) bool {
	c.calls++
	return true
}
func (c *countingProbe) EndpointStatus(context.Context, string) (int, error) {
	c.calls++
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
	t.Setenv("HTTP_PROXY", "http://user:secret-token@203.0.113.9:9")
	for _, key := range []string{"http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(key, "")
	}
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
		`"desktop_loopback":"managed_by_app"`, `"loopback_ipv4":"not_checked"`, `"loopback_ipv6":"not_applicable"`,
		`"env_alone_is_fault":false`, adapter.GuidanceLocalBlankZH, adapter.GuidanceAdvancedCheckZH, adapter.GuidanceNoAutoChangeZH,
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
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(key, "")
	}
	var buf bytes.Buffer
	preflightOut = &buf
	if code := run([]string{"doctor"}); code != 0 {
		t.Fatalf("doctor %d", code)
	}
	out := buf.String()
	for _, part := range []string{"proxy http=absent https=absent all=absent", "NO_PROXY=absent no_proxy=absent desktop_loopback=not_managed", "loopback ipv4=not_checked ipv6=not_applicable", adapter.GuidanceNoAutoChangeZH} {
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
		if !strings.Contains(out, adapter.ProbeDisclosureNoticeZH) || !strings.Contains(out, `"method":"GET"`) || !strings.Contains(out, `"egress_ip_visibility":"not_recorded"`) || !strings.Contains(out, `"cost":"zero"`) {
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
	if !errors.Is(err, adapter.ErrPreflightProberMissing) {
		t.Fatal(err)
	}
}
