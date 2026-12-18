package adapter

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("::ffff:0:0:0/96"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

func validatePublicIP(ip net.IP) error {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return ErrRelaySSRFBlocked
	}
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return ErrRelaySSRFBlocked
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(a) {
			return ErrRelaySSRFBlocked
		}
	}
	return nil
}

func boundedDialTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 || timeout > 5*time.Second {
		return 5 * time.Second
	}
	return timeout
}

func pinnedDialer(registeredHost string, resolver *net.Resolver, timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialer := &net.Dialer{Timeout: boundedDialTimeout(timeout)}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port == "" || port == "15721" || registeredHost != "" && !strings.EqualFold(host, registeredHost) {
			return nil, ErrRelaySSRFBlocked
		}
		if isLoopbackHost(host) {
			if registeredHost != "" {
				return nil, ErrRelaySSRFBlocked
			}
			return dialer.DialContext(ctx, network, address)
		}
		ips, err := resolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, ErrRelaySSRFBlocked
		}
		for _, ip := range ips {
			if err := validatePublicIP(ip.IP); err != nil {
				return nil, err
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
	}
}

func applyTransportHardening(t *http.Transport, timeout time.Duration, allowFixture bool) error {
	var fixtureDial func(context.Context, string, string) (net.Conn, error)
	if allowFixture {
		fixtureDial = t.DialContext
	}
	if t.TLSClientConfig != nil && t.TLSClientConfig.InsecureSkipVerify {
		return fmt.Errorf("insecure TLS forbidden")
	}
	if t.TLSClientConfig == nil {
		t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		t.TLSClientConfig = t.TLSClientConfig.Clone()
		if t.TLSClientConfig.MinVersion < tls.VersionTLS12 {
			t.TLSClientConfig.MinVersion = tls.VersionTLS12
		}
	}
	t.TLSClientConfig.VerifyConnection = nil
	t.TLSClientConfig.VerifyPeerCertificate = nil
	t.Proxy = nil
	t.Dial = nil
	t.DialTLS = nil
	t.DialTLSContext = nil
	if fixtureDial == nil {
		t.DialContext = pinnedDialer("", nil, timeout)
	} else {
		// An explicitly supplied dialer may serve a local TLS fixture only.
		// It cannot redirect a provider request to another network address.
		t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			bounded, cancel := context.WithTimeout(ctx, boundedDialTimeout(timeout))
			defer cancel()
			conn, err := fixtureDial(bounded, network, address)
			if err != nil {
				return nil, err
			}
			if conn == nil {
				return nil, ErrRelaySSRFBlocked
			}
			if conn.RemoteAddr() == nil {
				_ = conn.Close()
				return nil, ErrRelaySSRFBlocked
			}
			host, _, err := net.SplitHostPort(conn.RemoteAddr().String())
			if err != nil || !isLoopbackHost(host) {
				_ = conn.Close()
				return nil, ErrRelaySSRFBlocked
			}
			return conn, nil
		}
	}
	t.TLSHandshakeTimeout = boundedDialTimeout(timeout)
	t.ResponseHeaderTimeout = boundedDialTimeout(timeout)
	return nil
}

func controlledProxyTransport(t *http.Transport, rawURL, token string, timeout time.Duration) error {
	if rawURL == "" && token == "" {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u == nil {
		return fmt.Errorf("invalid controlled proxy binding")
	}
	proxyIP := net.ParseIP(u.Hostname())
	if u.Scheme != "http" || u.Host == "" || u.Port() == "" || proxyIP == nil || !proxyIP.IsLoopback() || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || token == "" || strings.ContainsAny(token, "\r\n \t") {
		return fmt.Errorf("invalid controlled proxy binding")
	}
	t.Proxy = http.ProxyURL(u)
	t.ProxyConnectHeader = http.Header{"Proxy-Authorization": []string{"Bearer " + token}}
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != u.Host {
			return nil, ErrRelaySSRFBlocked
		}
		return (&net.Dialer{Timeout: boundedDialTimeout(timeout)}).DialContext(ctx, network, address)
	}
	return nil
}

var cloudMetadataPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.169.254/32"),
	netip.MustParsePrefix("169.254.170.2/32"),
	netip.MustParsePrefix("fd00:ec2::254/128"),
	netip.MustParsePrefix("100.100.100.200/32"),
}

func isCloudMetadataIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	for _, p := range cloudMetadataPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// NewProviderHTTPClient builds a hardened http.Client respecting the provider's trust,
// SSRF policy, redirect block, TLS 1.2+ requirement, and proxy mode.
func NewProviderHTTPClient(spec ProviderSpec, timeout time.Duration, base *http.Client) (*http.Client, error) {
	return NewProviderHTTPClientWithResolver(spec, timeout, base, nil)
}

// NewProviderHTTPClientWithResolver is like NewProviderHTTPClient with an injectable DNS resolver.
func NewProviderHTTPClientWithResolver(spec ProviderSpec, timeout time.Duration, base *http.Client, resolver *net.Resolver) (*http.Client, error) {
	spec = NormalizeProviderSpec(spec)
	var copyClient http.Client
	if base != nil {
		copyClient = *base
	}
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if timeout > 0 {
		copyClient.Timeout = timeout
	}
	var tr *http.Transport
	if base != nil && base.Transport != nil {
		bt, ok := base.Transport.(*http.Transport)
		if !ok {
			return nil, fmt.Errorf("unsupported HTTP transport")
		}
		tr = bt.Clone()
	} else {
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}
	if tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify {
		return nil, fmt.Errorf("insecure TLS forbidden")
	}
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		tr.TLSClientConfig = tr.TLSClientConfig.Clone()
		if tr.TLSClientConfig.MinVersion < tls.VersionTLS12 {
			tr.TLSClientConfig.MinVersion = tls.VersionTLS12
		}
	}
	tr.Dial = nil
	tr.DialTLS = nil
	tr.DialTLSContext = nil
	dialTimeout := boundedDialTimeout(timeout)
	if dialTimeout < 10*time.Second && (timeout == 0 || timeout >= 10*time.Second) {
		dialTimeout = 10 * time.Second
	}
	tr.TLSHandshakeTimeout = dialTimeout
	// Do not clamp ResponseHeaderTimeout to 5s because reasoning models may pause before first token.
	tr.ResponseHeaderTimeout = 0

	switch spec.ProxyMode {
	case ProxyModeEnv:
		tr.Proxy = http.ProxyFromEnvironment
		tr.DialContext = (&net.Dialer{Timeout: dialTimeout}).DialContext
	case ProxyModeExplicit:
		pu, err := url.Parse(spec.ProxyURL)
		if err != nil || pu == nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Hostname() == "" {
			return nil, fmt.Errorf("invalid proxy URL")
		}
		tr.Proxy = http.ProxyURL(pu)
		tr.DialContext = (&net.Dialer{Timeout: dialTimeout}).DialContext
	default:
		tr.Proxy = nil
		tr.DialContext = providerDialer(spec, resolver, dialTimeout)
	}
	copyClient.Transport = tr
	return &copyClient, nil
}

func providerDialer(spec ProviderSpec, resolver *net.Resolver, timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialer := &net.Dialer{Timeout: timeout}
	allowLocal := spec.Trust == TrustCustomLocal
	allowPrivate := spec.AllowPrivateIP
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port == "" || port == "15721" {
			return nil, ErrRelaySSRFBlocked
		}
		if isLoopbackHost(host) {
			if !allowLocal && !allowPrivate {
				return nil, ErrRelaySSRFBlocked
			}
			return dialer.DialContext(ctx, network, address)
		}
		if ip := net.ParseIP(host); ip != nil {
			if isCloudMetadataIP(ip) {
				return nil, ErrRelaySSRFBlocked
			}
			if !allowPrivate {
				if err := validatePublicIP(ip); err != nil {
					return nil, err
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		ips, err := resolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, ErrRelaySSRFBlocked
		}
		for _, ip := range ips {
			if isCloudMetadataIP(ip.IP) {
				return nil, ErrRelaySSRFBlocked
			}
			if !allowPrivate {
				if err := validatePublicIP(ip.IP); err != nil {
					return nil, err
				}
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
	}
}
