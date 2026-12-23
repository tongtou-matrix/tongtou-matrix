package adapter

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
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

func (f *fakeProbe) AuthPresent(context.Context, string) bool {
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
	cred  map[string]bool
	loop  map[string]int
	host  map[string]bool
	code  map[string]int
	urls  []string
}

func (s *scriptProbe) BinaryFound(_ context.Context, cli string) bool {
	s.note()
	return s.found[cli]
}

func (s *scriptProbe) AuthPresent(_ context.Context, id string) bool {
	s.note()
	return s.cred[id]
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
		cred:  map[string]bool{"cli:gemini": true},
		host:  map[string]bool{"gstatic.com": false, "generativelanguage.googleapis.com": true},
	}
	rep, err := RunUserTriggeredConnectivityCheck(context.Background(), CheckRequest{RouteID: "cli:gemini", UserInitiated: true, Seq: 2}, p)
	if err != nil {
		t.Fatal(err)
	}
	if rep.SoftwareFault || rep.Segments[1].Code != "gstatic_environment" {
		t.Fatalf("%+v", rep.Segments[1])
	}
	if rep.Segments[1].DetailZH == "" || rep.AdvancedDetailZH == "" {
		t.Fatal("missing environment detail")
	}
	for _, part := range []string{"gstatic.com", "网络", "代理", "DoH"} {
		if !strings.Contains(rep.Segments[1].DetailZH, part) {
			t.Fatalf("detail %q missing %s", rep.Segments[1].DetailZH, part)
		}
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
		{401, "coding_plan_mismatch", "Coding Plan"},
		{404, "endpoint_product_mismatch", "普通按量端点"},
		{403, "regional_key_isolation", "区域密钥"},
	} {
		p := &scriptProbe{cred: map[string]bool{"cli:qwen": true}, found: map[string]bool{"qwen": true}, host: map[string]bool{"dashscope.aliyuncs.com": true}, code: map[string]int{"cli:qwen": tc.status}}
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
