package adapter

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ValidateCustomGatewayURL checks the configured origin without DNS I/O.
// Hostnames must pass the same public-address policy at every actual dial.
func ValidateCustomGatewayURL(rawURL string, allowLocalHTTP bool, selfListenAddr string) error {
	_, _, err := parseGatewayURL(rawURL, allowLocalHTTP, selfListenAddr)
	return err
}

func parseGatewayURL(raw string, local bool, self string) (*url.URL, string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") ||
		strings.ContainsAny(raw, "?#%\\ \t\r\n") || u.EscapedPath() != u.Path {
		return nil, "", ErrRelaySSRFBlocked
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return nil, "", ErrRelaySSRFBlocked
		}
	}
	if !gatewayHostAllowed(u, local) {
		return nil, "", ErrRelaySSRFBlocked
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || n == 15721 || strconv.FormatUint(n, 10) != port {
		return nil, "", ErrRelaySSRFBlocked
	}
	if self != "" {
		_, p, splitErr := net.SplitHostPort(self)
		listenPort, parseErr := strconv.ParseUint(p, 10, 16)
		if splitErr != nil || parseErr != nil || listenPort == n {
			return nil, "", ErrRelaySSRFBlocked
		}
	}
	return u, port, nil
}

func gatewayHostAllowed(u *url.URL, local bool) bool {
	host := u.Hostname()
	if strings.HasPrefix(u.Host, "[") != strings.Contains(host, ":") {
		return false
	}
	if local {
		return (u.Scheme == "http" || u.Scheme == "https") && (host == "127.0.0.1" || host == "::1")
	}
	if u.Scheme != "https" {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return gatewayPublicIP(ip)
	}
	return gatewayDNSName(host)
}

func gatewayDNSName(host string) bool {
	for _, c := range host {
		if c > 127 {
			return false
		}
	}
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	if len(name) > 253 || !strings.Contains(name, ".") {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa"} {
		if strings.HasSuffix(name, suffix) {
			return false
		}
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	// Disallow ambiguous numeric hosts, including legacy inet_aton forms.
	tld := labels[len(labels)-1]
	return tld[0] >= 'a' && tld[0] <= 'z'
}

func gatewayPublicIP(ip netip.Addr) bool {
	// Limit IPv6 to native, allocated global unicast. Reject mapped addresses
	// before validatePublicIP can unmap them, and exclude Azure's platform VIP.
	if !ip.IsValid() || ip.Zone() != "" || ip.Is4In6() || ip == netip.AddrFrom4([4]byte{168, 63, 129, 16}) {
		return false
	}
	if ip.Is6() && ip.As16()[0]>>5 != 1 { // 2000::/3
		return false
	}
	return validatePublicIP(ip.AsSlice()) == nil
}

type gatewayTransport struct {
	*http.Transport
	origin *url.URL
	port   string
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
}

// NewHardenedGatewayClient binds one client to the exact requested origin.
// The request context controls stream duration independently of dial timeouts.
func NewHardenedGatewayClient(rawURL string, allowLocalHTTP bool, selfListenAddr string) (*http.Client, error) {
	u, port, err := parseGatewayURL(rawURL, allowLocalHTTP, selfListenAddr)
	if err != nil {
		return nil, err
	}
	t := &gatewayTransport{
		origin: u, port: port,
		lookup: net.DefaultResolver.LookupNetIP,
		dial:   (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		Transport: &http.Transport{
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()},
			DisableKeepAlives:     true,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 2 * time.Minute,
		},
	}
	t.DialContext = t.pinnedDial
	return &http.Client{
		Transport:     t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return ErrRelaySSRFBlocked },
	}, nil
}

func (t *gatewayTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != t.origin.Scheme || !strings.EqualFold(r.URL.Host, t.origin.Host) ||
		r.Host != "" && !strings.EqualFold(r.Host, t.origin.Host) || r.URL.User != nil || r.URL.Opaque != "" {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, ErrRelaySSRFBlocked
	}
	resp, err := t.Transport.RoundTrip(r)
	if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		return nil, ErrRelaySSRFBlocked
	}
	return resp, err
}

func (t *gatewayTransport) pinnedDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || network != "tcp" || !strings.EqualFold(host, t.origin.Hostname()) || port != t.port {
		return nil, ErrRelaySSRFBlocked
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// Only previously validated IP literals can bypass resolution, including
	// the two permitted local literals. Never ask the dialer to resolve a name.
	if ip, err := netip.ParseAddr(host); err == nil {
		return t.dial(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	ips, err := t.lookup(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, ErrRelaySSRFBlocked
	}
	for _, ip := range ips {
		if !gatewayPublicIP(ip) {
			return nil, ErrRelaySSRFBlocked
		}
	}
	for _, ip := range ips {
		var c net.Conn
		c, err = t.dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
	}
	return nil, err
}
