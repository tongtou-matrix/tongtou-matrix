//go:build !windows

package ipc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUDSHard100ByteLimitAndPeerCheckedMTLS(t *testing.T) {
	// SP-04: exact 100-byte path passes validation; 101-byte path fails closed with ErrSunPathTooLong!
	baseDir, err := os.MkdirTemp("/tmp", "ttsp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })

	padLen100 := MaxUnixSunPathBytes - len(baseDir) - 1 - len(".sock")
	if padLen100 <= 0 {
		t.Fatalf("unexpected short temp baseDir %q", baseDir)
	}
	path100 := filepath.Join(baseDir, strings.Repeat("a", padLen100)+".sock")
	path101 := filepath.Join(baseDir, strings.Repeat("a", padLen100+1)+".sock")
	if len([]byte(path100)) != 100 || len([]byte(path101)) != 101 {
		t.Fatalf("unexpected path byte lengths: %d / %d", len([]byte(path100)), len([]byte(path101)))
	}
	if _, err := ListenDesktopTransport(path101); !errors.Is(err, ErrSunPathTooLong) {
		t.Fatalf("SP-04 failed: 101-byte path must fail ErrSunPathTooLong, got %v", err)
	}
	tr, err := ListenDesktopTransport(path100)
	if err != nil {
		t.Fatalf("SP-04 failed: 100-byte path must succeed, got %v", err)
	}
	defer tr.Cleanup()

	// Verify 0700 dir and 0600 socket permissions (T-O1-04).
	if st, err := os.Stat(filepath.Dir(tr.Endpoint)); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 UDS dir, got %v err=%v", st, err)
	}
	if st, err := os.Stat(tr.Endpoint); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 UDS socket, got %v err=%v", st, err)
	}

	// Build ephemeral memory CA + PeerCheckedTLSListener bound to CURRENT process identity!
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := NewMemoryCABundle(marshalPubPEM(t, edPub), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	selfIdent, err := ReadProcessIdentity(os.Getpid())
	if err != nil {
		t.Fatalf("ReadProcessIdentity(self): %v", err)
	}
	var rejectedCount atomic.Int32
	tlsLn := NewPeerCheckedTLSListener(tr.Listener, bundle.ServerTLSConfig, selfIdent, func(string, PeerIdentity, error) {
		rejectedCount.Add(1)
	})
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("mtls-ok:" + r.TLS.PeerCertificates[0].Subject.CommonName))
		}),
	}
	go func() { _ = srv.Serve(tlsLn) }()
	defer srv.Close()

	// Authorized client (same PID + signed client cert + pinned server cert) succeeds!
	rootPool := x509.NewCertPool()
	rootPool.AppendCertsFromPEM([]byte(bundle.RootCACertPEM))
	cliCert := tls.Certificate{Certificate: [][]byte{bundle.SignedClientCertDER}, PrivateKey: edPriv}
	client := &http.Client{
		Transport: &http.Transport{
			DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				raw, derr := (&net.Dialer{}).DialContext(ctx, "unix", tr.Endpoint)
				if derr != nil {
					return nil, derr
				}
				tc := tls.Client(raw, &tls.Config{
					MinVersion:             tls.VersionTLS13,
					MaxVersion:             tls.VersionTLS13,
					ServerName:             DesktopServerName,
					RootCAs:                rootPool,
					Certificates:           []tls.Certificate{cliCert},
					SessionTicketsDisabled: true,
				})
				if herr := tc.HandshakeContext(ctx); herr != nil {
					_ = raw.Close()
					return nil, herr
				}
				return tc, nil
			},
		},
	}
	resp, err := client.Get("https://" + DesktopServerName + "/ping")
	if err != nil {
		t.Fatalf("authorized UDS mTLS request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "mtls-ok:"+DesktopClientCN {
		t.Fatalf("unexpected mTLS response: %d %q", resp.StatusCode, body)
	}

	// T-O1-02: Client WITHOUT certificate rejected!
	noCertClient := &http.Client{
		Transport: &http.Transport{
			DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				raw, derr := (&net.Dialer{}).DialContext(ctx, "unix", tr.Endpoint)
				if derr != nil {
					return nil, derr
				}
				tc := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS13, ServerName: DesktopServerName, RootCAs: rootPool})
				if herr := tc.HandshakeContext(ctx); herr != nil {
					_ = raw.Close()
					return nil, herr
				}
				return tc, nil
			},
		},
	}
	if _, err := noCertClient.Get("https://" + DesktopServerName + "/ping"); err == nil {
		t.Fatal("no-cert mTLS client must be rejected")
	}

	// T-O1-05: A SEPARATE OS child process connecting to the UDS MUST be rejected BEFORE TLS!
	if py, lookErr := exec.LookPath("python3"); lookErr == nil {
		cmd := exec.Command(py, "-c",
			`import socket, sys; s=socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); s.connect(sys.argv[1]); s.settimeout(2); d=s.recv(16); print(len(d))`,
			tr.Endpoint)
		_ = cmd.Run()
		if rejectedCount.Load() < 1 {
			t.Fatalf("T-O1-05 failed: separate OS process was not rejected before TLS (rejected=%d)", rejectedCount.Load())
		}
	}
}
