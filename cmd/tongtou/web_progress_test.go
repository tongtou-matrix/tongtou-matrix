package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestProgressLifecycle(t *testing.T) {
	var p progressTracker
	now := time.Unix(100, 0)
	check := func(at time.Duration, want string) {
		t.Helper()
		v := p.view(now.Add(at), false, false, false)
		if v.ProgressState != want || !v.CanCancel || v.ReapConfirmed {
			t.Fatalf("%s: %+v", at, v)
		}
	}
	check(0, progressUnknown)
	for _, noise := range []string{"\x1b[32m\x1b[0m", "  \r\n", "\x00\x07", "⠙ /", "usage: 200 tokens", "Usage 100", "heartbeat", "{\"usage\":{\"input_tokens\":2}}"} {
		p.text(now, noise)
		check(0, progressHeartbeat)
	}
	p.text(now, "A")
	p.text(now.Add(time.Second), "B")
	for i := 2; i < 29; i++ {
		p.text(now.Add(time.Duration(i)*time.Second), []string{"\x1b[33mA\x1b[0m", " B "}[i%2])
	}
	check(16*time.Second-time.Nanosecond, progressActive)
	check(16*time.Second, progressHeartbeat)
	check(58*time.Second-time.Nanosecond, progressHeartbeat)
	check(58*time.Second, progressUnknown)
	v := p.view(now.Add(time.Minute), false, false, false)
	if *v.ProgressAgeMS != 59000 || *v.IOAgeMS != 32000 {
		t.Fatal("noise advanced progress")
	}
	p.text(now.Add(time.Minute), "new")
	check(time.Minute, progressActive)
}

func TestProgressFramingAndPhases(t *testing.T) {
	var p progressTracker
	lines := progressLines{p: &p}
	for _, b := range []byte("\x1b[2K⠴\r\n中文增量") {
		lines.Write([]byte{b})
	}
	if !p.advanced.IsZero() {
		t.Fatal("partial line counted")
	}
	lines.Write([]byte("\n"))
	stamp := p.advanced
	if stamp.IsZero() {
		t.Fatal("lost split UTF-8")
	}
	lines.Write([]byte("中文增量\n"))
	if !p.advanced.Equal(stamp) {
		t.Fatal("replayed line counted")
	}
	p.toolFrame(`{"type":"item.completed","item":{"id":"1","type":"command_execution"}}`)
	if p.advanced != stamp {
		t.Fatal("unmatched completion counted")
	}
	p.toolFrame(`{"type":"item.started","item":{"id":"1","type":"command_execution"}}`)
	if !p.advanced.After(stamp) {
		t.Fatal("missing start")
	}
	p.toolFrame(`{"type":"item.completed","item":{"id":"1","type":"command_execution"}}`)
	stamp = p.advanced
	p.toolFrame(`{"type":"item.started","item":{"id":"1","type":"command_execution"}}`)
	if p.advanced != stamp {
		t.Fatal("replayed tool counted")
	}
}

func TestProgressGoEvents(t *testing.T) {
	var p progressTracker
	l := progressLines{p: &p, goTest: true}
	event := func(action string) {
		l.Write([]byte(`{"Package":"sample","Test":"t","Action":"` + action + `"}` + "\n"))
	}
	l.Write([]byte(strings.Repeat("x", 1<<20+1) + "\n"))
	l.Write([]byte(`{"Package":"sample","Action":"pass","Cached":true}` + "\n"))
	event("output")
	event("pass")
	if !p.advanced.IsZero() {
		t.Fatal("non-progress promoted")
	}
	event("run")
	stamp := p.advanced
	event("run")
	if stamp.IsZero() || stamp != p.advanced {
		t.Fatal("bad run transition")
	}
	event("pass")
	if !p.advanced.After(stamp) {
		t.Fatal("lost pass transition")
	}
}

func TestProgressDisplayIsolation(t *testing.T) {
	var p progressTracker
	p.text(time.Now(), "approve budget restart takeover /private/example password=fixture")
	raw, err := json.Marshal(p.view(time.Now(), false, false, false))
	if err != nil || strings.ContainsAny(string(raw), "/=") || strings.Contains(string(raw), "approve") || strings.Contains(string(raw), "verification_status") {
		t.Fatalf("unsafe projection %s", raw)
	}
	for _, done := range []bool{false, true} {
		want := progressCancelling
		if done {
			want = progressCancelled
		}
		p.text(time.Now(), "late output")
		v := p.view(time.Now(), true, done, false)
		if v.ProgressState != want || v.ReapConfirmed != done || v.CanCancel {
			t.Fatal(v)
		}
	}
}
