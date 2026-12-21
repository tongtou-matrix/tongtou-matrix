package adapter

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestCustomGatewayURLPolicy(t *testing.T) {
	const self = "127.0.0.1:17788"
	for _, raw := range []string{
		"https://Relay.Example:443/api/v1", "https://relay.example./",
		"https://8.8.8.8", "https://[2606:4700:4700::1111]:1234/v1",
	} {
		if err := ValidateCustomGatewayURL(raw, false, self); err != nil {
			t.Errorf("public %q: %v", raw, err)
		}
		if err := ValidateCustomGatewayURL(raw, true, self); err == nil {
			t.Errorf("accepted nonlocal %q in local mode", raw)
		}
	}
	for _, raw := range []string{"http://127.0.0.1:11434/v1", "http://[::1]:8080", "https://127.0.0.1"} {
		if err := ValidateCustomGatewayURL(raw, true, self); err != nil {
			t.Errorf("local %q: %v", raw, err)
		}
		if err := ValidateCustomGatewayURL(raw, false, self); err == nil {
			t.Errorf("accepted local %q without opt-in", raw)
		}
	}
}

func TestCustomGatewayRejectsInvalidOrigins(t *testing.T) {
	const self = "127.0.0.1:17788"
	for _, raw := range []string{
		"", "/", "//relay.example", "file:///tmp/x", "http://relay.example", "https://K.example",
		"https://user:pass@relay.example", "https://relay.example/v1?token=secret",
		"https://relay.example#", "https://relay.example:0", "https://relay.example:",
		"https://relay.example:65536", "https://relay.example:15721", "https://relay.example:015721",
		"https://[relay.example]", "https://a..com", "https://relay.example/../x",
		"https://relay.example/%2f", "https://metadata.google.internal", "https://localhost.",
		"https://x.localhost", "https://example.local", "https://127.1", "https://2130706433",
		"https://[fe80::1%25en0]", "https://[::ffff:8.8.8.8]", "http://127.0.0.2:1234",
		"http://localhost:11434", "http://127.0.0.1:15721", "http://[::1]:17788",
		"http://127.0.0.1:017788", "http://127.0.0.1:17788", "https://[::1]:15721",
		"http://[0:0:0:0:0:0:0:1]", "http://[127.0.0.1]", "http://[::ffff:127.0.0.1]",
	} {
		for _, local := range []bool{false, true} {
			if _, err := NewHardenedGatewayClient(raw, local, self); err == nil {
				t.Errorf("accepted invalid %q (local=%t)", raw, local)
			}
		}
	}
	for _, self := range []string{"[::1]:80", ":80", "bad-addr", "localhost:080"} {
		if err := ValidateCustomGatewayURL("http://127.0.0.1", true, self); err == nil {
			t.Errorf("failed self-listener check for %s", self)
		}
	}
}

func TestCustomGatewayRejectsRedirectToPrivateIP(t *testing.T) {
	for _, code := range []int{300, 301, 302, 303, 304, 307, 308, 399} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			const raw = "http://127.0.0.1:11434/v1"
			c, err := NewHardenedGatewayClient(raw, true, "")
			if err != nil {
				t.Fatal(err)
			}
			if c.CheckRedirect == nil || c.CheckRedirect(nil, nil) == nil {
				t.Fatal("missing redirect guard")
			}
			var calls atomic.Int32
			tr := c.Transport.(*gatewayTransport)
			tr.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
				if calls.Add(1) != 1 || addr != "127.0.0.1:11434" {
					return nil, errors.New("unexpected dial")
				}
				client, server := net.Pipe()
				go func() {
					defer server.Close()
					server.SetDeadline(time.Now().Add(3 * time.Second))
					if _, e := http.ReadRequest(bufio.NewReader(server)); e != nil {
						return
					}
					fmt.Fprintf(server, "HTTP/1.1 %d Redirect\r\nLocation: http://169.254.169.254/\r\nContent-Length: 0\r\n\r\n", code)
				}()
				return client, nil
			}
			resp, err := c.Get(raw)
			if resp != nil {
				resp.Body.Close()
			}
			if !errors.Is(err, ErrRelaySSRFBlocked) || calls.Load() != 1 || resp != nil {
				t.Fatalf("status %d got resp=%v err=%v dials=%d", code, resp, err, calls.Load())
			}
		})
	}
}

func TestCustomGatewayDNSRebindingPinnedDialRejected(t *testing.T) {
	const raw = "https://relay.example:8443/v1"
	c, err := NewHardenedGatewayClient(raw, false, "")
	if err != nil {
		t.Fatal(err)
	}
	tr := c.Transport.(*gatewayTransport)
	if !tr.DisableKeepAlives || tr.Proxy != nil || tr.TLSClientConfig.ServerName != "relay.example" ||
		tr.TLSClientConfig.MinVersion < tls.VersionTLS12 || tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("missing TLS or transport hardening")
	}
	const target = "relay.example:8443"
	public := netip.MustParseAddr("8.8.8.8")
	answers := []netip.Addr{public}
	lookups, dials := 0, 0
	tr.lookup = func(_ context.Context, network, host string) ([]netip.Addr, error) {
		lookups++
		if host != "relay.example" || network != "ip" {
			t.Fatal("unexpected resolver request")
		}
		return answers, nil
	}
	tr.dial = func(_ context.Context, network, addr string) (net.Conn, error) {
		dials++
		if network != "tcp" || addr != "8.8.8.8:8443" {
			t.Fatal("dial target was not pinned to the validated IP")
		}
		return nil, io.EOF
	}
	ctx := context.Background()
	if _, err := tr.DialContext(ctx, "tcp", target); !errors.Is(err, io.EOF) || lookups != 1 || dials != 1 {
		t.Fatalf("initial dial: err=%v lookups=%d dials=%d", err, lookups, dials)
	}
	answers = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	if _, err := tr.DialContext(ctx, "tcp", target); !errors.Is(err, ErrRelaySSRFBlocked) || lookups != 2 || dials != 1 {
		t.Fatalf("rebound dial: err=%v lookups=%d dials=%d", err, lookups, dials)
	}
}

func TestCustomGatewayRejectsMixedDNSAndNonPublicLiterals(t *testing.T) {
	c, err := NewHardenedGatewayClient("https://relay.example", false, "")
	if err != nil {
		t.Fatal(err)
	}
	tr := c.Transport.(*gatewayTransport)
	tr.dial = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("dialed before validating all addresses")
		return nil, io.EOF
	}
	for _, s := range []string{
		"0.0.0.0", "10.0.0.1", "100.64.1.2", "127.0.0.1", "169.254.169.254", "168.63.129.16",
		"172.16.0.1", "192.168.1.1", "198.18.0.1", "203.0.113.5", "224.1.1.1", "255.255.255.255",
		"::", "::1", "::ffff:8.8.8.8", "fc00::1", "fe80::1", "64:ff9b::1", "64:ff9b:1::1",
		"2001:db8::1", "2002::1", "3fff::1", "fec0::1", "ff02::1",
	} {
		tr.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr(s)}, nil
		}
		if _, err := tr.DialContext(context.Background(), "tcp", "relay.example:443"); !errors.Is(err, ErrRelaySSRFBlocked) {
			t.Errorf("mixed DNS response with %s was not rejected before dialing", s)
		}
		if err := ValidateCustomGatewayURL("https://"+net.JoinHostPort(s, "443"), false, ""); err == nil {
			t.Errorf("literal %s accepted", s)
		}
	}
}

func TestCustomGatewayClientBoundToOrigin(t *testing.T) {
	c, err := NewHardenedGatewayClient("https://relay.example:8443/v1", false, "")
	if err != nil {
		t.Fatal(err)
	}
	tr := c.Transport.(*gatewayTransport)
	tr.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("origin mismatch must fail before DNS")
		return nil, io.EOF
	}
	for _, raw := range []string{"http://relay.example:8443/", "https://relay.example:15721/", "https://other.example/"} {
		if _, err := c.Get(raw); !errors.Is(err, ErrRelaySSRFBlocked) {
			t.Errorf("origin %s: %v", raw, err)
		}
	}
	for _, addr := range []string{"other.example:8443", "relay.example:15721", "127.0.0.1:8443"} {
		if _, err := tr.DialContext(context.Background(), "tcp", addr); !errors.Is(err, ErrRelaySSRFBlocked) {
			t.Errorf("unexpected dial %s: %v", addr, err)
		}
	}
}
