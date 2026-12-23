package main

import (
	"bytes"
	"context"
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
