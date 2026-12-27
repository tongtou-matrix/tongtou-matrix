package ipc

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"time"
)

const (
	// DesktopServerName is the non-.local DNS SAN for mTLS pinning (avoids macOS mDNS popup).
	DesktopServerName = "tongtou-core.internal"
	// DesktopClientCN is the pinned CommonName on the memory-CA-issued client certificate.
	DesktopClientCN = "tongtou-electron-main"
	// DefaultDesktopCertTTL caps ephemeral certificate lifetime to one instance session.
	DefaultDesktopCertTTL = 24 * time.Hour
)

var (
	// ErrInvalidClientPubKey rejects missing, malformed, or unsupported client public keys.
	ErrInvalidClientPubKey = errors.New("ipc: invalid client public key PEM (Ed25519 or ECDSA P-256 required)")
	// ErrClientCertMismatch rejects any mTLS peer whose leaf DER differs from the issued client cert.
	ErrClientCertMismatch = errors.New("ipc: client certificate DER/fingerprint mismatch")
)

// MemoryCABundle holds ephemeral in-memory mTLS credentials (ZERO files written to disk).
type MemoryCABundle struct {
	RootCACertPEM         string
	RootCASPKISHA256      string
	ServerCertPEM         string
	ServerCertDER         []byte
	ServerCertFingerprint string
	SignedClientCertPEM   string
	SignedClientCertDER   []byte
	ClientCertFingerprint string
	ServerTLSConfig       *tls.Config
}

// ParseDesktopClientPubKey parses a PKIX PEM public key, allowing ONLY Ed25519 or ECDSA P-256.
func ParseDesktopClientPubKey(pubPEM string) (crypto.PublicKey, error) {
	block, _ := pem.Decode([]byte(pubPEM))
	if block == nil || (block.Type != "PUBLIC KEY" && block.Type != "EC PUBLIC KEY") {
		return nil, ErrInvalidClientPubKey
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidClientPubKey, err)
	}
	switch k := pub.(type) {
	case ed25519.PublicKey:
		if len(k) != ed25519.PublicKeySize {
			return nil, ErrInvalidClientPubKey
		}
		return k, nil
	case *ecdsa.PublicKey:
		if k.Curve != elliptic.P256() {
			return nil, fmt.Errorf("%w: only P-256 ECDSA allowed", ErrInvalidClientPubKey)
		}
		return k, nil
	default:
		return nil, ErrInvalidClientPubKey
	}
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, err
	}
	if n.Sign() == 0 {
		n.SetInt64(1)
	}
	return n, nil
}

// NewMemoryCABundle generates an ephemeral in-memory Root CA, issues a server certificate
// (DNS SAN tongtou-core.internal) and a client certificate binding clientPubKeyPEM, and
// constructs a TLS 1.3-only mTLS server tls.Config with session resumption disabled (§4.2).
func NewMemoryCABundle(clientPubKeyPEM string, ttl time.Duration) (*MemoryCABundle, error) {
	clientPub, err := ParseDesktopClientPubKey(clientPubKeyPEM)
	if err != nil {
		return nil, err
	}
	if ttl <= 0 || ttl > DefaultDesktopCertTTL {
		ttl = DefaultDesktopCertTTL
	}
	now := time.Now().UTC()
	notBefore := now.Add(-1 * time.Minute)
	notAfter := now.Add(ttl)

	// 1. Ephemeral in-memory Root CA (ECDSA P-256).
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	caSerial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "tongtou-memory-ca"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}
	caSPKI, err := x509.MarshalPKIXPublicKey(&caKey.PublicKey)
	if err != nil {
		return nil, err
	}
	caSPKISum := sha256.Sum256(caSPKI)
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))

	// 2. Ephemeral Server Certificate (DNS SAN tongtou-core.internal, NEVER .local).
	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	srvSerial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	srvTmpl := &x509.Certificate{
		SerialNumber:          srvSerial,
		Subject:               pkix.Name{CommonName: DesktopServerName},
		DNSNames:              []string{DesktopServerName},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	srvSum := sha256.Sum256(srvDER)
	srvPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}))

	// 3. Ephemeral Client Certificate binding the main process's public key.
	cliSerial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	cliTmpl := &x509.Certificate{
		SerialNumber:          cliSerial,
		Subject:               pkix.Name{CommonName: DesktopClientCN},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	cliDER, err := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, clientPub, caKey)
	if err != nil {
		return nil, err
	}
	cliSum := sha256.Sum256(cliDER)
	cliPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cliDER}))

	// 4. Build strict TLS 1.3 mTLS server config (no session tickets / resumption, exact leaf pin).
	rootPool := x509.NewCertPool()
	rootPool.AddCert(caCert)
	expectedCliDER := append([]byte(nil), cliDER...)
	expectedCliSum := cliSum

	srvTLSCert := tls.Certificate{
		Certificate: [][]byte{srvDER},
		PrivateKey:  srvKey,
	}
	tlsCfg := &tls.Config{
		MinVersion:             tls.VersionTLS13,
		MaxVersion:             tls.VersionTLS13,
		SessionTicketsDisabled: true,
		Certificates:           []tls.Certificate{srvTLSCert},
		ClientAuth:             tls.RequireAndVerifyClientCert,
		ClientCAs:              rootPool,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return ErrClientCertMismatch
			}
			gotSum := sha256.Sum256(rawCerts[0])
			if !bytes.Equal(rawCerts[0], expectedCliDER) || gotSum != expectedCliSum {
				return ErrClientCertMismatch
			}
			return nil
		},
	}

	return &MemoryCABundle{
		RootCACertPEM:         caPEM,
		RootCASPKISHA256:      hex.EncodeToString(caSPKISum[:]),
		ServerCertPEM:         srvPEM,
		ServerCertDER:         srvDER,
		ServerCertFingerprint: hex.EncodeToString(srvSum[:]),
		SignedClientCertPEM:   cliPEM,
		SignedClientCertDER:   cliDER,
		ClientCertFingerprint: hex.EncodeToString(cliSum[:]),
		ServerTLSConfig:       tlsCfg,
	}, nil
}
