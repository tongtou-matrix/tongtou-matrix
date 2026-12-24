package ipc

import (
	"bufio"
	"bytes"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

const (
	// DesktopProtoV1 is the frozen Contract L handshake protocol version (§4.3).
	DesktopProtoV1 = "desktop-core.v1"
	// MaxInitFrameBytes bounds Contract L stdin first frame size.
	MaxInitFrameBytes = 16 * 1024
	// MinBootstrapTokenHexLen enforces >= 256-bit (32-byte) CSPRNG hex token (§4.3).
	MinBootstrapTokenHexLen = 64
	// MaxBootstrapFailures locks out after 5 consecutive bad token attempts (§4.3 / T-O1-06).
	MaxBootstrapFailures = 5
)

var (
	// ErrInvalidInitFrame rejects malformed, oversized, unknown-field, or wrong-version init frames (T-LL-02).
	ErrInvalidInitFrame = errors.New("ipc: invalid Contract L desktop-core init frame")
	// ErrParentPIDMismatch rejects init frames whose parent_pid != os.Getppid() (T-O1-05).
	ErrParentPIDMismatch = errors.New("ipc: init frame parent_pid does not match authoritative os.Getppid()")
	// ErrBootstrapReplay rejects reuse of a consumed one-time bootstrap token (T-O1-06 / T-LL-04).
	ErrBootstrapReplay = errors.New("ipc: bootstrap token already consumed or invalid")
	// ErrBootstrapLocked signals 5 consecutive token failures locked the guard (HTTP 423).
	ErrBootstrapLocked = errors.New("ipc: bootstrap token verification locked after 5 failures")
)

// DesktopInitFrame is the Contract L Frame 1 sent by Electron main on stdin (§4.2/§4.3).
// Node NEVER sends process creation timestamps; DisallowUnknownFields rejects them fail-closed.
type DesktopInitFrame struct {
	ProtoVer        string `json:"proto_ver"`
	ClientPubKeyPEM string `json:"client_pubkey_pem"`
	BootstrapToken  string `json:"bootstrap_token"`
	ParentPID       int    `json:"parent_pid"`
}

// DesktopReadyFrame is the single JSON line emitted by Go desktop-core on stdout (§4.2/§4.3).
type DesktopReadyFrame struct {
	Status                string `json:"status"`
	ProtoVer              string `json:"proto_ver"`
	Transport             string `json:"transport"`
	Endpoint              string `json:"endpoint"`
	ServerName            string `json:"server_name"`
	RootCACertPEM         string `json:"root_ca_cert_pem"`
	RootCASPKISHA256      string `json:"root_ca_spki_sha256"`
	ServerCertPEM         string `json:"server_cert_pem"`
	ServerCertFingerprint string `json:"server_cert_fingerprint"`
	SignedClientCertPEM   string `json:"signed_client_cert_pem"`
}

// ReadDesktopInitFrame reads and strictly validates a single Contract L JSON line from r
// without closing r (stdin stays open for the entire Contract L lifeline!).
func ReadDesktopInitFrame(r *bufio.Reader, expectedParentPID int) (DesktopInitFrame, error) {
	line, err := readDesktopInitLine(r, MaxInitFrameBytes)
	if err != nil {
		return DesktopInitFrame{}, fmt.Errorf("%w: %v", ErrInvalidInitFrame, err)
	}
	var f DesktopInitFrame
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return DesktopInitFrame{}, fmt.Errorf("%w: %v", ErrInvalidInitFrame, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return DesktopInitFrame{}, fmt.Errorf("%w: trailing tokens after JSON object", ErrInvalidInitFrame)
	}
	if strings.TrimSpace(f.ProtoVer) != DesktopProtoV1 {
		return DesktopInitFrame{}, fmt.Errorf("%w: unsupported proto_ver %q", ErrInvalidInitFrame, f.ProtoVer)
	}
	tok := strings.TrimSpace(f.BootstrapToken)
	if len(tok) < MinBootstrapTokenHexLen {
		return DesktopInitFrame{}, fmt.Errorf("%w: bootstrap_token must be >= %d hex chars (>=256-bit)", ErrInvalidInitFrame, MinBootstrapTokenHexLen)
	}
	if _, herr := hex.DecodeString(tok); herr != nil {
		return DesktopInitFrame{}, fmt.Errorf("%w: bootstrap_token must be valid hex", ErrInvalidInitFrame)
	}
	f.BootstrapToken = tok
	if _, kerr := ParseDesktopClientPubKey(f.ClientPubKeyPEM); kerr != nil {
		return DesktopInitFrame{}, fmt.Errorf("%w: %v", ErrInvalidInitFrame, kerr)
	}
	if f.ParentPID <= 0 || (expectedParentPID > 0 && f.ParentPID != expectedParentPID) {
		return DesktopInitFrame{}, fmt.Errorf("%w: frame=%d actual=%d", ErrParentPIDMismatch, f.ParentPID, expectedParentPID)
	}
	return f, nil
}

func readDesktopInitLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var out []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		out = append(out, chunk...)
		if len(out) > maxBytes {
			return nil, errors.New("init frame exceeds max size")
		}
		if !isPrefix {
			return out, nil
		}
	}
}

// WriteDesktopReadyFrame serializes a single JSON line READY frame to w.
func WriteDesktopReadyFrame(w io.Writer, f DesktopReadyFrame) error {
	f.Status = "READY"
	if f.ProtoVer == "" {
		f.ProtoVer = DesktopProtoV1
	}
	if f.ServerName == "" {
		f.ServerName = DesktopServerName
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = w.Write(append(raw, '\n'))
	return err
}

// BootstrapTokenGuard enforces one-time token consumption and 5-failure lockout (§4.3 / T-O1-06).
// On Contract L, the init frame already consumes the token at handshake time (consumedAtInit=true)
// so any subsequent HTTP replay of that token is rejected with ErrBootstrapReplay and locks after 5 tries.
type BootstrapTokenGuard struct {
	mu       sync.Mutex
	expected []byte
	consumed bool
	failures int
	locked   bool
}

// NewBootstrapTokenGuard initializes a guard; pass consumedAtInit=true when Contract L init
// frame already consumed the bootstrap token for this instance.
func NewBootstrapTokenGuard(token string, consumedAtInit bool) *BootstrapTokenGuard {
	return &BootstrapTokenGuard{
		expected: []byte(strings.TrimSpace(token)),
		consumed: consumedAtInit,
	}
}

// VerifyAndConsume checks candidate in constant time. After 5 failures, returns ErrBootstrapLocked.
func (g *BootstrapTokenGuard) VerifyAndConsume(candidate string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.locked {
		return ErrBootstrapLocked
	}
	cand := []byte(strings.TrimSpace(candidate))
	match := len(cand) == len(g.expected) && subtle.ConstantTimeCompare(cand, g.expected) == 1
	if !g.consumed && match {
		g.consumed = true
		g.failures = 0
		return nil
	}
	g.failures++
	if g.failures >= MaxBootstrapFailures {
		g.locked = true
		if g.failures > MaxBootstrapFailures {
			return ErrBootstrapLocked
		}
	}
	return ErrBootstrapReplay
}

// State reports whether the token is consumed, locked, and how many consecutive failures occurred.
func (g *BootstrapTokenGuard) State() (consumed bool, locked bool, failures int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.consumed, g.locked, g.failures
}
