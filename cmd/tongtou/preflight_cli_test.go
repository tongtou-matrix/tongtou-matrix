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
func (c *countingProbe) AuthPresent(context.Context, string) bool {
	c.calls++
	return true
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
	var buf bytes.Buffer
	preflightOut = &buf
	if err := runPreflightCmd([]string{"--json"}); err != nil {
		t.Fatal(err)
	}
	if p.calls != 0 {
		t.Fatalf("inventory calls %d", p.calls)
	}
	out := buf.String()
	if !strings.Contains(out, "多厂商开放接入，已实核 0 条路线") || !strings.Contains(out, "立即配置路线") {
		t.Fatal(out)
	}
	if strings.Contains(out, "11 家已认证供应商") {
		t.Fatal(out)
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
