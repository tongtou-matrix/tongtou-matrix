package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Existing brief and mesh wire fixtures inject a briefTransport. Only test
// binaries may substitute that fixture after the origin checks succeed.
func init() {
	hardened := newGatewayClient
	newGatewayClient = func(endpoint string, local bool, self string) (*http.Client, error) {
		c, err := hardened(endpoint, local, self)
		if fixture, ok := http.DefaultTransport.(briefTransport); err == nil && ok {
			c.Transport = fixture
		}
		return c, err
	}
}

func gatewayRequest(t *testing.T, a *webApp, method string, payload any, status int) []byte {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, "/api/v1/models/gateways", strings.NewReader(string(raw)))
	r.Host = a.listenAddr
	r.Header.Set("Origin", a.listenOrigin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Tongtou-Token", a.token)
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	out, _ := io.ReadAll(w.Result().Body)
	if w.Code != status {
		t.Fatalf("%s returned %d, want %d", method, w.Code, status)
	}
	return out
}

const gatewayTestKey = "example-session-value"

func gatewayApp(t *testing.T) *webApp {
	t.Helper()
	a := makeBriefTestApp(t)
	a.execSeatHook = nil
	a.studio.stateDir = a.state.dir
	return a
}

func addGateway(t *testing.T, a *webApp, protocol, base, model string) customGateway {
	t.Helper()
	raw := gatewayRequest(t, a, "POST", map[string]any{
		"protocol": protocol, "base_url": base, "name": "relay", "model": model, "api_key": gatewayTestKey,
	}, 200)
	var reply struct {
		Gateway customGateway
		Models  []studioModel
	}
	if json.Unmarshal(raw, &reply) != nil || bytes.Contains(raw, []byte(gatewayTestKey)) || bytes.Contains(raw, []byte(`"api_key"`)) {
		t.Fatal("invalid or sensitive response")
	}
	for _, m := range reply.Models {
		if m.Route == reply.Gateway.route() && !m.HasLocalTools && m.Ready && m.KeySource == "session" && m.ActiveModel == gatewayModelChoice(model) && m.ProviderTrust == "unverified_relay" {
			return reply.Gateway
		}
	}
	t.Fatal("missing custom model")
	return customGateway{}
}

func TestCustomGatewayLifecycle(t *testing.T) {
	a := gatewayApp(t)
	g := addGateway(t, a, gatewayOpenAI, "https://relay.example/v1", "model")
	path := filepath.Join(a.state.dir, gatewayFile)
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("incorrect permissions")
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("api_key")) || bytes.Contains(raw, []byte(gatewayTestKey)) {
		t.Fatal("plaintext key on disk")
	}
	other := newStudioState("", a.state.dir)
	if _, key, ok := other.customGateway(g.route()); !ok || key != "" {
		t.Fatal("key survived restart")
	}
	if a.studio.scrubText(gatewayTestKey) != "[REDACTED]" {
		t.Fatal("missing redaction")
	}
	w := httptest.NewRecorder()
	a.serveSecuritySelfCheck(w, nil)
	if !strings.Contains(w.Body.String(), g.route()) || !strings.Contains(w.Body.String(), "relay.example") || strings.Contains(w.Body.String(), gatewayTestKey) {
		t.Fatal("invalid self-check")
	}
	if a.studio.panicWipeAllKeys() != 1 || slices.Contains(a.studio.activeSecretValues(), gatewayTestKey) {
		t.Fatal("wipe failed")
	}
	if a.briefCatalog()[g.route()].Ready {
		t.Fatal("remote without credential is ready")
	}
	legacy := bytes.Replace(raw, []byte("{"), []byte(`{"api_key":"never-import-this",`), 1)
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(gatewayRequest(t, a, "GET", nil, 200), []byte("never-import-this")) {
		t.Fatal("read back legacy key")
	}
	if _, k, _ := a.studio.customGateway(g.route()); k != "" {
		t.Fatal("imported a legacy key")
	}
	if _, code := a.studio.putGateway(g, gatewayTestKey, a.listenAddr); code != 200 {
		t.Fatal(code)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, raw) {
		t.Fatal("unexpected fields persisted")
	}
	gatewayRequest(t, a, "DELETE", map[string]string{"id": g.ID}, 200)
	if _, _, ok := a.studio.customGateway(g.route()); ok || slices.Contains(a.studio.activeSecretValues(), gatewayTestKey) {
		t.Fatal("delete failed")
	}
}

func TestCustomGatewayWriteGuard(t *testing.T) {
	a := gatewayApp(t)
	for _, method := range []string{"POST", "DELETE"} {
		r := httptest.NewRequest(method, "/api/v1/models/gateways", strings.NewReader("{}"))
		r.Host = a.listenAddr
		r.Header.Set("X-Tongtou-Token", a.token)
		r.Header.Set("Origin", "http://127.0.0.1:1234")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("unexpected %s status %d", method, w.Code)
		}
	}
	g := customGateway{Name: "local", Model: "demo", Protocol: gatewayOpenAI, AllowLocalHTTP: true}
	for _, base := range []string{"http://" + a.listenAddr, "http://[::1]:17788", "http://169.254.169.254", "http://localhost", "http://127.0.0.1:15721"} {
		g.BaseURL = base
		gatewayRequest(t, a, "POST", g, 400)
	}
	g.BaseURL = "http://127.0.0.1:8080/v1"
	gatewayRequest(t, a, "POST", g, 200)
	g = addGateway(t, a, gatewayAnthropic, "https://gateway.example", "model")
	g.BaseURL = "https://different.example"
	gatewayRequest(t, a, "POST", g, 400)
	g.Name = gatewayTestKey
	g.ID = ""
	if _, code := a.studio.putGateway(g, "fresh-value", a.listenAddr); code == 200 {
		t.Fatal("copied an active key into metadata")
	}
}

func TestCustomGatewayConcurrentWriteAndTamper(t *testing.T) {
	a := gatewayApp(t)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			g := customGateway{Name: "first", Model: "demo", Protocol: gatewayOpenAI, BaseURL: "https://relay.example"}
			saved, code := a.studio.putGateway(g, gatewayTestKey, a.listenAddr)
			if code != 200 {
				t.Error(code)
				return
			}
			if _, key, ok := a.studio.customGateway(saved.route()); !ok || key != gatewayTestKey {
				t.Error("lost update")
			}
		})
	}
	wg.Wait()
	list, err := a.studio.gateways()
	if err != nil || len(list) != 5 {
		t.Fatal("missing gateway")
	}
	list[0].BaseURL = "https://different.example"
	raw, _ := json.Marshal(list)
	if err := os.WriteFile(filepath.Join(a.state.dir, gatewayFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := a.studio.customGateway(list[0].route()); ok {
		t.Fatal("route redirected after disk edit")
	}
}

const anthropicFixture = `event: message_start
data: {"type":"message_start","message":{"usage":{"input_tokens":7,"cache_read_input_tokens":3}}}

data: {"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"why"}}

data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"answer"}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}

data: {"type":"message_stop"}

`

func TestCustomGatewayAnthropicChat(t *testing.T) {
	a := gatewayApp(t)
	g := addGateway(t, a, gatewayAnthropic, "https://relay.example/v1", "claude-test")
	b := &peerBridgeSession{app: a, callerRole: "lead"}
	var usage seatUsage
	spec := seatExecSpec{Role: "lead", Route: g.route(), Prompt: gatewayTestKey, System: "review", OnUsage: func(u seatUsage) { usage = u }}
	b.augmentLeadSpec(a.listenAddr, &spec)
	if spec.PeerTool != nil || spec.MeshLine == "" || strings.Contains(spec.MeshLine, "tongtou_peer") {
		t.Fatal("misleading tools")
	}
	spec.PeerTool = func(context.Context, string, string, bool) (string, error) { t.Fatal("called peer"); return "", nil }
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != gatewayTestKey || r.Header.Get("anthropic-version") == "" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect Anthropic request")
		}
		for _, word := range []string{gatewayTestKey, "tongtou_peer", `"tools"`} {
			if bytes.Contains(body, []byte(word)) {
				t.Error("unexpected outbound field")
			}
		}
		if !bytes.Contains(body, []byte("[REDACTED]")) {
			t.Error("missing prompt redaction")
		}
		io.WriteString(w, anthropicFixture)
	}))
	var answer, thinking string
	err := a.execSeatStream(t.Context(), spec, func(s string, r bool) {
		if r {
			thinking += s
		} else {
			answer += s
		}
	})
	if err != nil || answer != "answer" || thinking != "why" || usage.InputTokens != 10 || usage.CachedTokens != 3 || usage.OutputTokens != 5 {
		t.Fatalf("stream mismatch %v %+v", err, usage)
	}
	for _, bad := range []string{"data: {", `data: {"type":"error"}`,
		`data: {"type":"content_block_start","content_block":{"type":"tool_use"}}`, strings.Split(anthropicFixture, `data: {"type":"message_stop"}`)[0]} {
		if parseAnthropicSSEStream(strings.NewReader(bad), func(string, bool) {}, nil) == nil {
			t.Error("accepted invalid stream")
		}
	}
}

func TestCustomGatewayOpenAIMesh(t *testing.T) {
	for _, reject := range []bool{true, false} {
		a := gatewayApp(t)
		g := addGateway(t, a, gatewayOpenAI, "https://relay.example/v1", "relay-chat")
		b := &peerBridgeSession{app: a, callerRole: "lead"}
		spec := seatExecSpec{Role: "lead", Route: g.route(), Prompt: gatewayTestKey, System: "review"}
		b.augmentLeadSpec(a.listenAddr, &spec)
		if spec.PeerTool == nil || !strings.Contains(spec.MeshLine, "tongtou_peer") || spec.Permission != "read_only" {
			t.Fatal("missing peer tool")
		}
		calls, rounds := 0, 0
		spec.PeerTool = func(_ context.Context, _, task string, _ bool) (string, error) {
			if task != "inspect" {
				t.Error("bad task")
			}
			calls++
			return "assessment", nil
		}
		meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+gatewayTestKey || bytes.Contains(body, []byte(gatewayTestKey)) {
				t.Error("bad OpenAI dispatch")
			}
			rounds++
			tools := bytes.Contains(body, []byte(`"tools"`))
			if (rounds == 1 || !reject) != tools || tools != bytes.Contains(body, []byte("tongtou_peer")) {
				t.Error("tool withdrawal mismatch")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			if rounds == 1 {
				if reject {
					http.Error(w, "unsupported tools", 400)
					return
				}
				io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"id":"one","index":0,"function":{"name":"tongtou_peer","arguments":"{\"task\":\"inspect\"}"}}]},"finish_reason":"tool_calls"}]}
data: [DONE]

`)
				return
			}
			a.studio.panicWipeAllKeys()
			io.WriteString(w, `data: {"choices":[{"delta":{"content":"example-session-"}}]}
data: {"choices":[{"delta":{"content":"value"},"finish_reason":"stop"}]}
data: [DONE]

`)
		}))
		var answer string
		err := a.execSeatStream(t.Context(), spec, func(s string, r bool) {
			if !r {
				answer += s
			}
		})
		if err != nil || rounds != 2 || reject && calls != 0 || !reject && calls != 1 || answer != "[REDACTED]" {
			t.Fatalf("OpenAI mesh error %v, rounds=%d calls=%d", err, rounds, calls)
		}
	}
}

func TestCustomGatewayOriginGrouping(t *testing.T) {
	a := gatewayApp(t)
	g1 := addGateway(t, a, gatewayOpenAI, "https://RELAY.Example.:8443/v1", "model-a")
	g2 := addGateway(t, a, gatewayAnthropic, "https://relay.example", "model-b")
	for _, g := range []customGateway{g1, g2} {
		p, ok := lookupStudioHTTPPreset(g.route(), a.studio)
		if !ok || p.Provider != "custom:relay.example" || p.APIKeyEnv != "" {
			t.Fatal("wrong gateway identity")
		}
		if _, ok := lookupStudioHTTPPreset(g.route()); ok {
			t.Fatal("leaked into official catalog")
		}
	}
}

func TestGatewayBriefStoreLockAndReplace(t *testing.T) {
	base := briefTestDir(t)
	briefTestRequireStore(t, base)
	root := filepath.Join(base, "locked")
	first, err := openBriefStore(root, "ws", true)
	if err != nil {
		t.Fatal(err)
	}
	defer first.close()
	second, err := openBriefStore(root, "ws", false)
	if err != nil {
		t.Fatal(err)
	}
	defer second.close()
	if ok, err := first.tryLock(); !ok || err != nil {
		t.Fatal(err)
	}
	func() {
		defer first.unlock()
		if ok, err := second.tryLock(); ok || err != nil {
			t.Fatal("lock not exclusive", err)
		}
		if err := first.replaceLocked("abc", []byte("new")); err == nil {
			t.Fatal("replaced missing leaf")
		}
		if err := first.writeLocked("abc", []byte("old")); err != nil {
			t.Fatal(err)
		}
		if err := first.replaceLocked("abc", []byte("new")); err != nil {
			t.Fatal(err)
		}
	}()
	if ok, err := second.tryLock(); !ok || err != nil {
		t.Fatal(err)
	}
	defer second.unlock()
	if data, err := second.read("abc"); err != nil || string(data) != "new" {
		t.Fatal("publication mismatch", err)
	}
	if err := os.Link(filepath.Join(root, "ws", "abc.json"), filepath.Join(base, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := second.replaceLocked("abc", []byte("bad")); err == nil {
		t.Fatal("replaced hard-linked leaf")
	}
}

func TestCustomGatewayBlindReview(t *testing.T) {
	a := gatewayApp(t)
	briefTestRequireStore(t, a.state.dir)
	t.Setenv("TONGTOU_DISABLE_BRIEF_REVIEW", "0")
	a.briefs.reviewRunner = a.runStudioBriefSeat
	first := addGateway(t, a, gatewayOpenAI, "https://relay.example/v1", "gpt-example")
	second := addGateway(t, a, gatewayAnthropic, "https://Relay.example:443", "claude-example")
	seats := []streamSeatReq{{Role: "lead", Route: first.route(), Model: first.Model}, {Role: "deputy_a", Route: second.route(), Model: second.Model}}
	in := streamRequest{Seats: seats}
	if err := in.validateRoster(); err != nil {
		t.Fatal(err)
	}
	if grade := evaluateProvenanceGrade(a.studio.models(), in.Seats); grade != "same_vendor_warning" {
		t.Fatal(grade)
	}
	preview := reviewPreview(t, a, in.Seats, 2)
	calls := 0
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte("tongtou_peer")) || bytes.Contains(body, []byte(`"tools"`)) || bytes.Contains(body, []byte("private reply")) || !bytes.Contains(body, []byte("Independent phase-1")) {
			t.Error("unsafe blind review request")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch r.URL.Path {
		case "/v1/chat/completions":
			io.WriteString(w, `data: {"choices":[{"delta":{"content":"private reply"},"finish_reason":"stop"}]}

`)
		case "/v1/messages":
			if !bytes.Contains(body, []byte(`"model":"claude-example"`)) {
				t.Error("unexpected model alias on wire")
			}
			io.WriteString(w, anthropicFixture)
		default:
			t.Error("wrong endpoint")
		}
	}))
	got := reviewResult(t, reviewCommit(a, preview))
	if got.State != "done" || got.ReviewGrade != "same_vendor_warning" || calls != 2 || len(got.AuthorizedProviders) != 1 {
		t.Fatal(got.State, got.StopReason, got.ReviewGrade, calls)
	}
}

func TestCustomGatewayWipeStopsRetryAndBlocksBriefLeak(t *testing.T) {
	a := gatewayApp(t)
	g := addGateway(t, a, gatewayOpenAI, "HTTPS://relay.example/v1", "demo")
	w := recordBrief(a, briefPreviewReq(a, "inbound", "copied "+gatewayTestKey))
	if w.Code != 422 || strings.Contains(w.Body.String(), gatewayTestKey) || len(a.briefs.previews) != 0 {
		t.Fatal("sensitive preview accepted")
	}
	calls := 0
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		a.studio.panicWipeAllKeys()
		http.Error(w, "unsupported tools", 400)
	}))
	spec := seatExecSpec{Route: g.route(), Prompt: "review", PeerTool: func(context.Context, string, string, bool) (string, error) {
		t.Fatal("unexpected tool invocation")
		return "", nil
	}}
	if err := a.execSeatStream(t.Context(), spec, func(string, bool) {}); err == nil || calls != 1 {
		t.Fatal("request continued after wipe", calls)
	}
}

func TestCustomGatewayMixedTrustGrades(t *testing.T) {
	models := []studioModel{
		{Route: "api:one", Provider: "openai"},
		{Route: "api:two", Provider: "google"},
		{Route: "custom:a", Provider: "custom:a.example", ProviderTrust: "unverified_relay"},
		{Route: "custom:b", Provider: "custom:b.example"},
		{Route: "custom:c", Provider: "custom:a.example"},
		{Route: "api:relay", Provider: "relay", ProviderTrust: "unverified_relay"},
	}
	for _, m := range models[2:] {
		for _, alias := range []string{"claude-sonnet", "sonnet", "opus", "haiku"} {
			if got := effectiveSeatProvider(m, alias); got != m.Provider {
				t.Errorf("%s %s mapped to %s", m.Route, alias, got)
			}
		}
	}
	for _, tc := range []struct {
		name          string
		indices       []int
		studio, brief string
	}{
		{"same host", []int{2, 4}, "same_vendor_warning", "same_vendor_warning"},
		{"two hosts", []int{2, 3}, "assisted_review", "assisted_review"},
		{"mixed", []int{0, 2}, "assisted_review", "assisted_review"},
		{"relay lead", []int{3, 0}, "assisted_review", "assisted_review"},
		{"trust alone", []int{0, 5}, "assisted_review", "assisted_review"},
		{"late relay", []int{0, 1, 2}, "assisted_review", "assisted_review"},
		{"duplicate reviewers", []int{0, 2, 4}, "same_vendor_warning", "same_vendor_warning"},
		{"official", []int{0, 1}, "cross_vendor_independent", "cross_vendor_blind"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seats []streamSeatReq
			var frozen []briefSeat
			catalog := map[string]studioModel{}
			for i, idx := range tc.indices {
				m := models[idx]
				model := []string{"gpt-test", "gemini-test", "claude-sonnet", "alternative", "alternative", "claude-sonnet"}[idx]
				m.ModelChoices, m.Ready = []string{model}, true
				catalog[m.Route] = m
				s := streamSeatReq{Role: []string{"lead", "deputy_a", "deputy_b"}[i], Route: m.Route, Model: model}
				seats = append(seats, s)
				frozen = append(frozen, briefSeat{s, "read_only"})
			}
			if got := evaluateProvenanceGrade(models, seats); got != tc.studio {
				t.Errorf("studio %s, want %s", got, tc.studio)
			}
			var p briefPreview
			p.destinations, p.authorizedProviders = freezeBriefDestinations(frozen, nil, catalog)
			var tx briefReview
			tx.prepare(briefReceipt{ReadonlySeats: frozen}, p, catalog)
			if got := briefGrade(tx.requests); len(tx.requests) != len(seats) || got != tc.brief {
				t.Errorf("brief %s (%s), want %s", got, tx.refusal, tc.brief)
			}
		})
	}
}
