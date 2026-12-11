package adapter

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestAdapter_HardenedClientEnforcesTLS12DialTimeoutAndNAT64Block(t *testing.T) {
	defaultClient, err := hardenedClient(nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defaultTransport := defaultClient.(*http.Client).Transport.(*http.Transport)
	if _, err := defaultTransport.DialContext(context.Background(), "tcp", "198.18.0.1:443"); !errors.Is(err, ErrRelaySSRFBlocked) {
		t.Fatalf("default transport did not validate public destination: %v", err)
	}
	for _, ip := range []string{"64:ff9b::127.0.0.1", "64:ff9b:1::1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "2001:db8::1", "2002::1", "3fff::1"} {
		if err := ValidateRelayPublicIP(net.ParseIP(ip)); !errors.Is(err, ErrRelaySSRFBlocked) {
			t.Errorf("reserved IP admitted: %s: %v", ip, err)
		}
	}
	if _, err := hardenedClient(&http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}, time.Second); err == nil {
		t.Fatal("insecure TLS transport accepted")
	}
	c, err := hardenedClient(&http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS10}}}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tr := c.(*http.Client).Transport.(*http.Transport)
	if tr.TLSClientConfig.MinVersion != tls.VersionTLS12 || tr.DialContext == nil || tr.ResponseHeaderTimeout <= 0 || tr.TLSHandshakeTimeout <= 0 {
		t.Fatalf("transport limits missing: %+v", tr)
	}
	var proxyHits atomic.Int64
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		if r.Method != http.MethodConnect || r.Header.Get("Proxy-Authorization") != "Bearer test-token" {
			t.Errorf("unbound proxy request: %s %q", r.Method, r.Header.Get("Proxy-Authorization"))
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	a, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "fixture", APIKeyEnv: "TONGTOU_KEY", RequiresAPIKey: true, MaxRisk: protocol.RiskR0, EnvLookup: func(string) (string, bool) { return "key", true }, ControlledProxyURL: proxy.URL, ControlledProxyToken: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("proxy-bound")); err == nil || proxyHits.Load() != 1 {
		t.Fatalf("controlled proxy was bypassed: %v hits=%d", err, proxyHits.Load())
	}
	if _, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "fixture", APIKeyEnv: "TONGTOU_KEY", RequiresAPIKey: true, MaxRisk: protocol.RiskR0, ControlledProxyURL: "http://example.com:8000", ControlledProxyToken: "x"}); err == nil {
		t.Fatal("nonloopback controlled proxy accepted")
	}
}

func TestW2V3_ReservedIPv6PrefixesBlockBeforeDefaultDial(t *testing.T) {
	c, err := hardenedClient(nil, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	tr := c.(*http.Client).Transport.(*http.Transport)
	for _, raw := range []string{"2002:7f00:1::", "2002:a9fe:a9fe::", "2002:c0a8:1::", "3fff::1", "::ffff:0:127.0.0.1"} {
		if err := ValidateRelayPublicIP(net.ParseIP(raw)); !errors.Is(err, ErrRelaySSRFBlocked) {
			t.Errorf("public IP admitted %s: %v", raw, err)
		}
		conn, err := tr.DialContext(context.Background(), "tcp", net.JoinHostPort(raw, "443"))
		if conn != nil {
			_ = conn.Close()
		}
		if !errors.Is(err, ErrRelaySSRFBlocked) {
			t.Errorf("default dial attempted reserved IP %s: %v", raw, err)
		}
	}
}

func TestW2V3_UnmodifiedDefaultTransportCloneCannotReachPrivateOrRelayLoopback(t *testing.T) {
	base := http.DefaultTransport.(*http.Transport).Clone()
	c, err := hardenedClient(&http.Client{Transport: base}, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	tr := c.(*http.Client).Transport.(*http.Transport)
	if conn, err := tr.DialContext(context.Background(), "tcp", "10.0.0.1:443"); conn != nil || !errors.Is(err, ErrRelaySSRFBlocked) {
		if conn != nil {
			_ = conn.Close()
		}
		t.Fatalf("clone reached private IP: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	relay, err := NewRelayHardenedTransport("relay.example.com", base, nil)
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := relay.DialContext(context.Background(), "tcp", listener.Addr().String()); conn != nil || !errors.Is(err, ErrRelaySSRFBlocked) {
		if conn != nil {
			_ = conn.Close()
		}
		t.Fatalf("relay clone reached loopback: %v", err)
	}
	if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if conn != nil {
		_ = conn.Close()
		t.Fatal("loopback listener accepted a connection")
	}
	if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
		t.Fatalf("unexpected listener result: %v", err)
	}
}

func TestW2R2_ExternalDialersAndTLSCallbacksAreDiscarded(t *testing.T) {
	var dialHits atomic.Int64
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.DialContext = func(context.Context, string, string) (net.Conn, error) {
		dialHits.Add(1)
		return nil, errors.New("called")
	}
	base.Dial = func(string, string) (net.Conn, error) { dialHits.Add(1); return nil, errors.New("called") }
	base.DialTLS = func(string, string) (net.Conn, error) { dialHits.Add(1); return nil, errors.New("called") }
	base.DialTLSContext = func(context.Context, string, string) (net.Conn, error) {
		dialHits.Add(1)
		return nil, errors.New("called")
	}
	base.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS13, VerifyConnection: func(tls.ConnectionState) error { dialHits.Add(1); return nil }, VerifyPeerCertificate: func([][]byte, [][]*x509.Certificate) error { dialHits.Add(1); return nil }}
	c, err := hardenedClient(&http.Client{Transport: base}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tr := c.(*http.Client).Transport.(*http.Transport)
	if tr.Dial != nil || tr.DialTLS != nil || tr.DialTLSContext != nil || tr.TLSClientConfig.VerifyConnection != nil || tr.TLSClientConfig.VerifyPeerCertificate != nil || tr.TLSClientConfig.MinVersion != tls.VersionTLS13 {
		t.Fatal("unsafe transport hooks retained or TLS minimum downgraded")
	}
	if _, err := tr.DialContext(context.Background(), "tcp", "198.18.0.1:443"); !errors.Is(err, ErrRelaySSRFBlocked) || dialHits.Load() != 0 {
		t.Fatalf("external dialer reached: err=%v hits=%d", err, dialHits.Load())
	}
}

func TestW2R2_RelayRejectsEscapedJSONPayload(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "p0"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := NewRelayArtifactRegistry([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	for i, raw := range []string{`{"level":"\u00503"}`, `{"tag":"core_\u00703"}`, `{"api_key":"\u0073k-test12345678"}`, `{"safe":1,"Safe":2}`} {
		name := fmt.Sprintf("bad%d", i)
		if err := os.WriteFile(filepath.Join(root, "p0", name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := r.RegisterP0P1File(name, root, "p0/"+name); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
			t.Errorf("registered %s: %v", raw, err)
		}
	}
}

func TestW2R2_RelayArrayJSONDecodedAtRegisterAndBind(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "p0"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := NewRelayArtifactRegistry([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`[null,{"note":"\u0073k-ant-abc123456789"}]`)
	if err := os.WriteFile(filepath.Join(root, "p0", "array.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterP0P1File("array", root, "p0/array.json"); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
		t.Fatalf("array credential registered: %v", err)
	}
	hash := sha256.Sum256(raw)
	r.artifacts["injected"] = relayArtifact{Class: protocol.DataClassP0, Bytes: raw, SHA: hex.EncodeToString(hash[:])}
	if _, err := r.BoundPayload([]string{"injected"}, protocol.DataClassP0); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
		t.Fatalf("array credential bound: %v", err)
	}
	markdown := []byte("[SEC-01] safe evidence")
	if err := os.WriteFile(filepath.Join(root, "p0", "note.md"), markdown, 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterP0P1File("markdown", root, "p0/note.md"); err != nil {
		t.Fatalf("Markdown rejected: %v", err)
	}
}

func TestW2V3_RelayMixedTextJSONLinesRejected(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "p0"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := NewRelayArtifactRegistry([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	for i, raw := range []string{
		"[SEC-01] ok\n{\"note\":\"\\u0073k-ant-abc123456789\"}",
		"[SEC-01] ok\n{\"safe\":1,\"Safe\":2}",
		"[SEC-01] ok\n{\"level\":\"\\u00503\"}",
		"[SEC-01] ok\n{\"tag\":\"core_\\u00703\"}",
		"[SEC-01] ok {\"level\":\"\\u00503\"}",
		"[SEC-01] ok {\"note\":\"\\u0073k-ant-abc123456789\"}",
		"note:\r{\"level\":\"\\u00503\"}",
		`"P3 secret"`,
	} {
		name := fmt.Sprintf("mixed-%d", i)
		if err := os.WriteFile(filepath.Join(root, "p0", name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := r.RegisterP0P1File(name, root, "p0/"+name); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
			t.Errorf("registered mixed payload %q: %v", raw, err)
		}
		hash := sha256.Sum256([]byte(raw))
		r.artifacts[name] = relayArtifact{Class: protocol.DataClassP0, Bytes: []byte(raw), SHA: hex.EncodeToString(hash[:])}
		if _, err := r.BoundPayload([]string{name}, protocol.DataClassP0); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
			t.Errorf("bound mixed payload %q: %v", raw, err)
		}
	}
}

func TestW2R2_AnthropicControlledProxyAndRelayHooks(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer proxy.Close()
	cfg := DefaultAnthropicAPIConfig()
	cfg.ControlledProxyURL, cfg.ControlledProxyToken = proxy.URL, "test-token"
	a, err := NewAnthropicAPIAdapter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tr := a.client.(*http.Client).Transport.(*http.Transport)
	if tr.Proxy == nil || tr.ProxyConnectHeader.Get("Proxy-Authorization") != "Bearer test-token" {
		t.Fatal("Anthropic proxy not bound")
	}
	base := &http.Transport{Dial: func(string, string) (net.Conn, error) { t.Fatal("unsafe dial called"); return nil, nil }, DialTLS: func(string, string) (net.Conn, error) { t.Fatal("unsafe TLS dial called"); return nil, nil }, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, VerifyConnection: func(tls.ConnectionState) error { t.Fatal("unsafe verification called"); return nil }}}
	relay, err := NewRelayHardenedTransport("relay.example.com", base, nil)
	if err != nil {
		t.Fatal(err)
	}
	if relay.Dial != nil || relay.DialTLS != nil || relay.DialTLSContext != nil || relay.TLSClientConfig.VerifyConnection != nil || relay.TLSClientConfig.MinVersion != tls.VersionTLS13 {
		t.Fatal("relay hooks retained or TLS minimum changed")
	}
}

func TestRelay_DetectsNewTokenFamilies(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "p0"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := NewRelayArtifactRegistry([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	for i, secret := range []string{"xai-abc123456789", "AIzaABCDEF123456789", "gho_abc123456789", "github_pat_abc123456789", "npm_abc123456789", "pypi-abc123456789", "core_p3"} {
		name := "file" + string(rune('a'+i))
		if err := os.WriteFile(filepath.Join(root, "p0", name), []byte("safe "+secret), 0600); err != nil {
			t.Fatal(err)
		}
		if err := r.RegisterP0P1File(name, root, "p0/"+name); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
			t.Errorf("token %q registered: %v", secret, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "p0", "safe"), []byte(strings.Repeat("a", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterP0P1File("safe", root, "p0/safe"); err != nil {
		t.Fatal(err)
	}
}
