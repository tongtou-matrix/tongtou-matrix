package adapter

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestV014RelayPublicIPAndTLSFailClosed(t *testing.T) {
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "100.64.0.1", "::1", "fd00::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1"} {
		if err := ValidateRelayPublicIP(net.ParseIP(raw)); !errors.Is(err, ErrRelaySSRFBlocked) {
			t.Fatalf("%s admitted: %v", raw, err)
		}
	}
	if err := ValidateRelayPublicIP(net.ParseIP("8.8.8.8")); err != nil {
		t.Fatal(err)
	}
	base := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "wrong", VerifyConnection: func(tls.ConnectionState) error { return nil }, VerifyPeerCertificate: func([][]byte, [][]*x509.Certificate) error { return nil }}}
	transport, err := NewRelayHardenedTransport("relay.example.com", base, nil)
	if err != nil {
		t.Fatal(err)
	}
	if transport.Proxy != nil || transport.TLSClientConfig.ServerName != "relay.example.com" || transport.TLSClientConfig.InsecureSkipVerify || transport.TLSClientConfig.VerifyConnection != nil || transport.TLSClientConfig.VerifyPeerCertificate != nil || transport.TLSClientConfig.MinVersion == 0 {
		t.Fatalf("unsafe relay transport: %+v", transport.TLSClientConfig)
	}
	if _, err := NewRelayHardenedTransport("127.0.0.1", base, nil); !errors.Is(err, ErrRelaySSRFBlocked) {
		t.Fatal("loopback relay admitted")
	}
}

func TestV014RelayP0P1BoundReadAndCrossClassSymlink(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"p0", "p1"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "p0", "public.txt"), []byte("public"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "p1", "internal.txt"), []byte("internal"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := NewRelayArtifactRegistry([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if err := r.RegisterP0P1File("a", root, "p0/public.txt"); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
			t.Fatalf("non-Unix relay admitted: %v", err)
		}
		return
	}
	if err := r.RegisterP0P1File("a", root, "p0/public.txt"); err != nil {
		t.Fatal(err)
	}
	if b, err := r.BoundPayload([]string{"a"}, protocol.DataClassP0); err != nil || string(b) != "public" {
		t.Fatalf("bound bytes: %q %v", b, err)
	}
	if _, err := r.BoundPayload([]string{"a"}, protocol.DataClassP1); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
		t.Fatal("class spoof admitted")
	}
	if err := os.Symlink("../p1", filepath.Join(root, "p0", "link")); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterP0P1File("b", root, "p0/link/internal.txt"); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
		t.Fatalf("cross-class symlink admitted: %v", err)
	}
}

func TestV014RelayMissingPricingProofZeroHTTP(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) { calls++; return nil, errors.New("unexpected HTTP") })}
	_, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "relay", BaseURL: "https://relay.example.com", Model: "m", APIKeyEnv: "TONGTOU_RELAY_KEY", RequiresAPIKey: true, Pricing: &OpenAICompatPricing{1, 1}, MaxRisk: protocol.RiskR0, EnvLookup: func(string) (string, bool) { return "secret", true }, Client: client})
	if err == nil {
		t.Fatal("unhardenable HTTP client admitted")
	}
	a, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "relay", BaseURL: "https://relay.example.com", Model: "m", APIKeyEnv: "TONGTOU_RELAY_KEY", RequiresAPIKey: true, Pricing: &OpenAICompatPricing{1, 1}, MaxRisk: protocol.RiskR0, EnvLookup: func(string) (string, bool) { return "secret", true }})
	if err != nil {
		t.Fatal(err)
	}
	if err := checkRelayCostGate(a, 32); !errors.Is(err, ErrRelayPricingRequired) {
		t.Fatalf("pricing bypass: %v", err)
	}
	if _, err := a.Dispatch(authorizedContext(context.Background()), testEnvelope("relay-test")); !errors.Is(err, ErrRelayUnboundPayloadDenied) || calls != 0 {
		t.Fatalf("unbound text sent: %v calls=%d", err, calls)
	}
}

func TestV014RelayACKAndCredentialBindingPersist(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	st := NewMemoryDispatchStore()
	if err := st.CreateTask("task", "relay", "agy", "Prep", 1000, 10, 600); err != nil {
		t.Fatal(err)
	}
	if err := st.ConsumeRelayACKTx("approval", "task", "grok", "digest"); err != nil {
		t.Fatal(err)
	}
	if err := st.BindRelayCredSeatTx("task", "fingerprint", "grok", false); err != nil {
		t.Fatal(err)
	}
	// Reuse the same in-memory ledger across dispatcher instances.
	if err := st.ConsumeRelayACKTx("approval", "task", "grok", "digest"); !errors.Is(err, ErrRelayACKReplayed) {
		t.Fatalf("ACK replay admitted: %v", err)
	}
	if err := st.BindRelayCredSeatTx("task", "fingerprint", "codex", false); !errors.Is(err, ErrRelaySharedCredential) {
		t.Fatalf("shared credential admitted: %v", err)
	}
	if _, err := st.VerifyAuditChain(); err != nil {
		t.Fatal(err)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func relayFixture(t *testing.T) (*Dispatcher, *OpenAICompatAdapter, DispatchRequest, *int) {
	t.Helper()
	d, _ := v013Dispatcher(t)
	a, err := NewOpenAICompatAdapter(OpenAICompatConfig{Provider: "relay", BaseURL: "https://relay.example.com", Model: "m", APIKeyEnv: "TONGTOU_RELAY_KEY", RequiresAPIKey: true, Pricing: &OpenAICompatPricing{1, 1}, MaxRisk: protocol.RiskR1, EnvLookup: func(string) (string, bool) { return "fixture", true }})
	if err != nil {
		t.Fatal(err)
	}
	calls := new(int)
	a.client.(*http.Client).Transport = roundTripperFunc(func(*http.Request) (*http.Response, error) { *calls++; return nil, errors.New("unexpected send") })
	cap, err := a.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err = d.BindSeat("relay", a, cap); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err = os.Mkdir(filepath.Join(root, "p0"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "p0", "a"), []byte("public"), 0600); err != nil {
		t.Fatal(err)
	}
	d.RelayRegistry, err = NewRelayArtifactRegistry([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.RelayRegistry.RegisterP0P1File("a", root, "p0/a"); err != nil {
		t.Fatal(err)
	}
	env := testEnvelope("relay-negative")
	env.TaskID = "task"
	env.ToSeat = "relay"
	env.Summary = "public"
	env.DataClass = protocol.DataClassP0
	return d, a, DispatchRequest{Envelope: env, Risk: protocol.RiskR0, RelayArtifactIDs: []string{"a"}, RelayMaxCompletionTokens: 32,
		Provenance: provenance.Record{NestedStatus: provenance.NestedUnknown}}, calls
}
func TestV014RelayDispatcherGates(t *testing.T) {
	d, _, req, calls := relayFixture(t)
	ctx := context.Background()
	check := func(r DispatchRequest, want error) {
		t.Helper()
		_, err := d.Dispatch(ctx, r)
		if !errors.Is(err, want) {
			t.Fatalf("want %v got %v", want, err)
		}
		if *calls != 0 {
			t.Fatal("HTTP emitted")
		}
	}
	check(req, ErrRelayDisabled)
	token, err := d.AcquireSwitchCheckpoint("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err = d.EnableUnverifiedRelayWithCheckpoint(ctx, token, "task", "relay", "ack"); !errors.Is(err, ErrRelayACKRequired) {
		t.Fatal(err)
	}
	d.OwnerACKVerifier = func(context.Context, string, string, string) error { return nil }
	if err = d.EnableUnverifiedRelayWithCheckpoint(ctx, token, "task", "relay", "ack"); err != nil {
		t.Fatal(err)
	}
	check(req, ErrRelayPricingRequired)
	for _, risk := range []protocol.RiskLevel{protocol.RiskR1, protocol.RiskR2} {
		r := req
		r.Risk = risk
		check(r, ErrRelayRiskDenied)
	}
	r := req
	r.Risk = protocol.RiskR1
	d.R1WriteGate = func() error { return nil }
	d.RelayR1SandboxAuthVerifier = func(context.Context, string) error { return nil }
	check(r, ErrRelayRiskDenied) // Missing ID with both verifiers available.
	r.RelayR1SandboxAuthID = "auth"
	d.RelayR1SandboxAuthVerifier = nil
	check(r, ErrRelayRiskDenied) // Missing sandbox verifier with valid ID and write gate.
	d.RelayR1SandboxAuthVerifier = func(context.Context, string) error { return nil }
	check(r, ErrRelayPricingRequired) // All R1 checks pass; billing proof still denies HTTP.
	r = req
	r.RequireIndependentReview = true
	check(r, ErrRelayRiskDenied)
	r = req
	r.Provenance.NestedStatus = "none"
	check(r, ErrRelayRiskDenied)
	r = req
	r.Envelope.Summary = "unbound"
	check(r, ErrRelayUnboundPayloadDenied)
	r = req
	r.RelayArtifactIDs = nil
	check(r, ErrRelayUnboundPayloadDenied)
	token, err = d.AcquireSwitchCheckpoint("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err = d.EnableUnverifiedRelayWithCheckpoint(ctx, token, "task", "relay", "ack"); !errors.Is(err, ErrRelayACKReplayed) {
		t.Fatal(err)
	}
}
func TestV014RelayFrozenBodyAndCost(t *testing.T) {
	d, a, req, calls := relayFixture(t)
	body, err := makeRelayOutboundBody("m", 32, []byte("public"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := bindRelayOutboundBody(authorizedContext(context.Background()), body)
	for _, mutate := range []func(*relayBodyBinding){func(b *relayBodyBinding) { b.SHA = "bad" }, func(b *relayBodyBinding) { b.Body = []byte("tamper") }} {
		b := ctx.Value(relayBodyContextKey{}).(relayBodyBinding)
		mutate(&b)
		if _, err = a.Dispatch(context.WithValue(ctx, relayBodyContextKey{}, b), req.Envelope); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
			t.Fatal(err)
		}
	}
	if *calls != 0 {
		t.Fatal("tamper sent")
	}
	a.client.(*http.Client).Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		got, _ := io.ReadAll(r.Body)
		if string(got) != string(body) {
			t.Fatalf("body changed %s", got)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`))}, nil
	})
	result, err := a.Dispatch(ctx, req.Envelope)
	if err != nil || result.Receipt.CostKnown {
		t.Fatalf("%+v %v", result, err)
	}
	if err = d.Store.(*MemoryDispatchStore).ReserveBudgetTx("task", "cost", "relay", "brief", "idem", 100); err != nil {
		t.Fatal(err)
	}
	if err = d.Store.SettleBudgetTx("cost", 0, false); err != nil {
		t.Fatal(err)
	}
	task, err := d.Store.GetTask("task")
	if err != nil || !task.UnknownCostLocked {
		t.Fatal("unknown cost unlocked", err)
	}
	a.cfg.EnvLookup = func(string) (string, bool) { return "rotated", true }
	if _, err = a.Dispatch(ctx, req.Envelope); !errors.Is(err, ErrCredentialRevoked) {
		t.Fatal(err)
	}
}

func TestV014RelayRealTLSIdentity(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	tr, err := NewRelayHardenedTransport("example.com", &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, InsecureSkipVerify: true, ServerName: "bad"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The isolated loopback handshake tests the resulting TLS policy.
	conn, err := tls.Dial("tcp", server.Listener.Addr().String(), tr.TLSClientConfig)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	wrong := tr.TLSClientConfig.Clone()
	wrong.ServerName = "wrong.example"
	if c, err := tls.Dial("tcp", server.Listener.Addr().String(), wrong); err == nil {
		c.Close()
		t.Fatal("wrong TLS hostname accepted")
	}
}
func TestV014RelayDNSPrivateAnswers(t *testing.T) {
	for _, ip := range []net.IP{net.ParseIP("10.0.0.1").To4(), net.ParseIP("::ffff:127.0.0.1")} {
		t.Run(ip.String(), func(t *testing.T) {
			sock, err := net.ListenPacket("udp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer sock.Close()
			var queries atomic.Int32
			go func() {
				buf := make([]byte, 1500)
				for {
					n, addr, err := sock.ReadFrom(buf)
					if err != nil {
						return
					}
					queries.Add(1)
					q := append([]byte(nil), buf[:n]...)
					end := 12
					for end < len(q) && q[end] != 0 {
						end += int(q[end]) + 1
					}
					end += 5
					if end > len(q) {
						continue
					}
					q = q[:end]
					q[2] = 0x81
					q[3] = 0x80
					binary.BigEndian.PutUint16(q[6:8], 1)
					q[10] = 0
					q[11] = 0
					typ := byte(1)
					if len(ip) == 16 {
						typ = 28
					}
					q = append(q, 0xc0, 0x0c, 0, typ, 0, 1, 0, 0, 0, 0, 0, byte(len(ip)))
					q = append(q, ip...)
					// Include a public address before the private answer: every answer must be checked.
					if len(ip) == 4 {
						binary.BigEndian.PutUint16(q[6:8], 2)
						q = append(q, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4, 8, 8, 8, 8)
					}
					_, _ = sock.WriteTo(q, addr)
				}
			}()
			resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "udp", sock.LocalAddr().String())
			}}
			tr, err := NewRelayHardenedTransport("relay.example.com", nil, resolver)
			if err != nil {
				t.Fatal(err)
			}
			if c, err := tr.DialContext(context.Background(), "tcp", "relay.example.com:443"); !errors.Is(err, ErrRelaySSRFBlocked) {
				if c != nil {
					c.Close()
				}
				t.Fatal(err)
			}
			if queries.Load() == 0 {
				t.Fatal("resolver not exercised")
			}
		})
	}
}
func TestV014RelayDLPAndDestinations(t *testing.T) {
	for _, url := range []string{"http://relay.example.com", "https://127.0.0.1:15721", "https://relay.example.com:15721"} {
		if err := validateRelayDestination(url); !errors.Is(err, ErrRelaySSRFBlocked) {
			t.Fatal(url, err)
		}
	}
	d, a, req, _ := relayFixture(t)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "p0"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "p0", "secret"), []byte("password=fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := NewRelayArtifactRegistry([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.RegisterP0P1File("secret", root, "p0/secret"); !errors.Is(err, ErrRelayUnboundPayloadDenied) {
		t.Fatal(err)
	}
	_ = d
	body, err := makeRelayOutboundBody("m", 32, []byte("public"))
	if err != nil {
		t.Fatal(err)
	}
	a.client.(*http.Client).Transport = roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://other.example.com"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if _, err = a.Dispatch(bindRelayOutboundBody(authorizedContext(context.Background()), body), req.Envelope); !errors.Is(err, ErrRedirectForbidden) {
		t.Fatal(err)
	}
}

func TestV014RelayReopenedDispatcherACKAndSharedCredential(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	st := NewMemoryDispatchStore()
	if err := st.CreateTask("task", "relay", "agy", "Prep", 1000, 10, 600); err != nil {
		t.Fatal(err)
	}
	d, a, req, _ := relayFixture(t)
	d.Store = st
	d.OwnerACKVerifier = func(context.Context, string, string, string) error { return nil }
	token, err := d.AcquireSwitchCheckpoint("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err = d.EnableUnverifiedRelayWithCheckpoint(context.Background(), token, "task", "relay", "persist-ack"); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Dispatch(context.Background(), req); !errors.Is(err, ErrRelayPricingRequired) {
		t.Fatal(err)
	}
	firstCap, err := a.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.BindRelayCredSeatTx("task", firstCap.CredFingerprint, "relay", false); err != nil {
		t.Fatal(err)
	}
	// Reuse the same in-memory ledger across dispatcher instances.
	restarted := NewDispatcher(st)
	restarted.RelayRegistry = d.RelayRegistry
	restarted.OwnerACKVerifier = d.OwnerACKVerifier
	cap, err := a.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, seat := range []string{"relay", "other"} {
		if err = restarted.BindSeat(seat, a, cap); err != nil {
			t.Fatal(err)
		}
		token, err = restarted.AcquireSwitchCheckpoint(seat)
		if err != nil {
			t.Fatal(err)
		}
		ack := "persist-ack"
		if seat == "other" {
			ack = "new-ack"
		}
		err = restarted.EnableUnverifiedRelayWithCheckpoint(context.Background(), token, "task", seat, ack)
		if seat == "relay" {
			if !errors.Is(err, ErrRelayACKReplayed) {
				t.Fatal(err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			req.Envelope.ToSeat = seat
			if _, err = restarted.Dispatch(context.Background(), req); !errors.Is(err, ErrRelaySharedCredentialDenied) {
				t.Fatal(err)
			}
		}
	}
}
