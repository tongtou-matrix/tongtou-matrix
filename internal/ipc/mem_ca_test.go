package ipc

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"
	"time"
)

func marshalPubPEM(t *testing.T, pub any) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func TestMemoryCABundleOfflineChainAndPinning(t *testing.T) {
	// Reject RSA and malformed keys.
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewMemoryCABundle(marshalPubPEM(t, &rsaKey.PublicKey), time.Hour); !errors.Is(err, ErrInvalidClientPubKey) {
		t.Fatalf("RSA client key must be rejected, got %v", err)
	}
	if _, err := NewMemoryCABundle("not-a-pem", time.Hour); !errors.Is(err, ErrInvalidClientPubKey) {
		t.Fatalf("malformed PEM must be rejected, got %v", err)
	}

	// Accept Ed25519 and ECDSA P-256, verify offline X.509 chain & TLS 1.3 no-resumption settings.
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		pubPEM string
	}{
		{"ed25519", marshalPubPEM(t, edPub)},
		{"p256", marshalPubPEM(t, &ecKey.PublicKey)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := NewMemoryCABundle(tc.pubPEM, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if len(b.RootCASPKISHA256) != 64 || len(b.ServerCertFingerprint) != 64 || len(b.ClientCertFingerprint) != 64 {
				t.Fatalf("unexpected hash lengths in bundle")
			}
			if b.ServerTLSConfig.MinVersion != tls.VersionTLS13 || !b.ServerTLSConfig.SessionTicketsDisabled {
				t.Fatalf("TLS config must enforce TLS 1.3 and SessionTicketsDisabled")
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM([]byte(b.RootCACertPEM)) {
				t.Fatal("failed to load root CA PEM")
			}
			srvCert, err := x509.ParseCertificate(b.ServerCertDER)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := srvCert.Verify(x509.VerifyOptions{
				Roots:     pool,
				DNSName:   DesktopServerName,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			}); err != nil {
				t.Fatalf("server cert offline verify failed: %v", err)
			}
			cliCert, err := x509.ParseCertificate(b.SignedClientCertDER)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cliCert.Verify(x509.VerifyOptions{
				Roots:     pool,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			}); err != nil {
				t.Fatalf("client cert offline verify failed: %v", err)
			}
			// VerifyPeerCertificate accepts exact client DER and rejects forged/different DER!
			if err := b.ServerTLSConfig.VerifyPeerCertificate([][]byte{b.SignedClientCertDER}, nil); err != nil {
				t.Fatalf("exact client DER rejected: %v", err)
			}
			if err := b.ServerTLSConfig.VerifyPeerCertificate([][]byte{b.ServerCertDER}, nil); !errors.Is(err, ErrClientCertMismatch) {
				t.Fatalf("wrong cert DER must fail ErrClientCertMismatch, got %v", err)
			}
		})
	}
}
