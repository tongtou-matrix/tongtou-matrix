package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestConfirmedJSONNoticeBeforeProbe(t *testing.T) {
	p := &countingProbe{}
	prevP, prevO, prevN, prevRun := preflightProbe, preflightOut, preflightNoticeOut, runConfirmedProbe
	t.Cleanup(func() {
		preflightProbe, preflightOut, preflightNoticeOut, runConfirmedProbe = prevP, prevO, prevN, prevRun
	})
	var out, notice bytes.Buffer
	preflightOut, preflightNoticeOut, preflightProbe = &out, &notice, p
	const noticeText = "不向目标站发送模型密钥、登录凭据或业务内容；已配置代理可能执行其自身认证"
	p.first = func() {
		if !strings.Contains(notice.String(), noticeText) || !strings.Contains(notice.String(), "destination=api.anthropic.com") {
			t.Fatal(notice.String())
		}
	}
	if err := runPreflightCmd([]string{"--check-route", "cli:claude", "--user-confirm", "--json"}); err != nil || p.calls == 0 {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	var payload map[string]any
	if dec.Decode(&payload) != nil || dec.More() {
		t.Fatal(out.String())
	}
	disc, _ := payload["disclosure"].(map[string]any)
	if disc["egress_ip_visibility"] != "destination_sees_egress_ip_not_recorded_by_app" || disc["notice"] != noticeText {
		t.Fatal(out.String())
	}

	before := p.calls
	preflightNoticeOut = failWriter{}
	if err := runPreflightCmd([]string{"--check-route", "cli:claude", "--user-confirm", "--json"}); err == nil || p.calls != before {
		t.Fatalf("notice fail err=%v calls=%d", err, p.calls)
	}
	preflightOut = failWriter{}
	if err := runPreflightCmd([]string{"--check-route", "cli:claude", "--user-confirm"}); err == nil || p.calls != before {
		t.Fatalf("text fail err=%v calls=%d", err, p.calls)
	}

	preflightOut, preflightNoticeOut = &out, &notice
	out.Reset()
	runConfirmedProbe = func(context.Context, adapter.CheckRequest, adapter.RouteProber) (adapter.DiagReport, error) {
		return adapter.DiagReport{}, errors.New("boom")
	}
	err := runPreflightCmd([]string{"--check-route", "cli:claude", "--user-confirm", "--json"})
	if err == nil || err.Error() != "preflight: probe failed" {
		t.Fatal(err)
	}
	outDec := json.NewDecoder(&out)
	payload = map[string]any{}
	if outDec.Decode(&payload) != nil || outDec.More() || payload["error"] != "preflight: probe failed" {
		t.Fatal(out.String())
	}
	if _, ok := payload["disclosure"].(map[string]any); !ok {
		t.Fatal(out.String())
	}
	before = p.calls
	err = runPreflightCmd([]string{"--check-route", "cli:claude", "--json"})
	if !errors.Is(err, adapter.ErrUserConfirmationRequired) || p.calls != before {
		t.Fatalf("unconfirmed err=%v calls=%d", err, p.calls)
	}
}
