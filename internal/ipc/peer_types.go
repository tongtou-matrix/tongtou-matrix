package ipc

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
)

const (
	// MaxUnixSunPathBytes is the SP-04 / EG-17 hard UTF-8 byte ceiling for macOS/Linux UDS paths.
	MaxUnixSunPathBytes = 100
)

var (
	// ErrSunPathTooLong rejects UDS paths exceeding 100 UTF-8 bytes without truncation or TCP fallback.
	ErrSunPathTooLong = errors.New("ipc: unix domain socket path exceeds 100 UTF-8 bytes (SP-04 hard fail, no TCP fallback)")
	// ErrPeerIdentityMismatch rejects accepted connections whose OS PID/UID/StartTime != authoritative parent.
	ErrPeerIdentityMismatch = errors.New("ipc: OS peer PID/UID/StartTime mismatch before TLS handshake")
	// ErrWindowsPipeUnverifiedEG18a keeps Windows desktop transport fail-closed until Windows EG-18a SP-05..07 pass.
	ErrWindowsPipeUnverifiedEG18a = errors.New("ipc: Windows Named Pipe mTLS transport disabled pending native Windows EG-18a Spike (SP-05/06/07)")
	// ErrSocketInUse refuses to overwrite or unlink an already-listening local UDS endpoint (F6G-03).
	ErrSocketInUse = errors.New("ipc: unix domain socket path is already in use by an active listener")
)

// PeerIdentity is the Go-authoritative OS process identity triple (T-O1-05).
// Node never supplies timestamps; Go reads and caches all three fields from OS primitives.
// StartTimeNS stores kernel start time units (nanoseconds on macOS, jiffies/clock ticks on Linux);
// both expected and accepted sides always use the same OS reader.
type PeerIdentity struct {
	PID         int    `json:"pid"`
	UID         uint32 `json:"uid"`
	SID         string `json:"sid,omitempty"`
	StartTimeNS int64  `json:"start_time_ns"`
}

// Equal verifies exact 3-tuple identity equality (PID, UID/SID, and OS start time).
func (p PeerIdentity) Equal(other PeerIdentity) bool {
	return p.PID > 0 && p.PID == other.PID && p.UID == other.UID && p.SID == other.SID && p.StartTimeNS > 0 && p.StartTimeNS == other.StartTimeNS
}

// PeerCheckedTLSListener enforces OS peer identity verification AFTER Accept and BEFORE TLS 1.3 mTLS.
type PeerCheckedTLSListener struct {
	raw        net.Listener
	tlsCfg     *tls.Config
	expected   PeerIdentity
	checkPeer  func(net.Conn) (PeerIdentity, error)
	onRejected func(reason string, actual PeerIdentity, err error)
	closeOnce  sync.Once
}

// NewPeerCheckedTLSListener wraps a local UDS/Pipe listener with pre-TLS OS peer identity binding.
func NewPeerCheckedTLSListener(raw net.Listener, tlsCfg *tls.Config, expected PeerIdentity, onRejected func(string, PeerIdentity, error)) *PeerCheckedTLSListener {
	return &PeerCheckedTLSListener{
		raw:        raw,
		tlsCfg:     tlsCfg,
		expected:   expected,
		checkPeer:  InspectConnPeerIdentity,
		onRejected: onRejected,
	}
}

// Accept accepts raw local connections, immediately verifies OS PID/UID/StartTime BEFORE TLS,
// closes mismatched peers with audit callback, and wraps authorized peers in tls.Server.
func (l *PeerCheckedTLSListener) Accept() (net.Conn, error) {
	for {
		c, err := l.raw.Accept()
		if err != nil {
			return nil, err
		}
		actual, perr := l.checkPeer(c)
		if perr != nil || !l.expected.Equal(actual) {
			_ = c.Close()
			if l.onRejected != nil {
				reason := fmt.Sprintf("peer mismatch expected=(pid=%d uid=%d start=%d) actual=(pid=%d uid=%d start=%d)",
					l.expected.PID, l.expected.UID, l.expected.StartTimeNS, actual.PID, actual.UID, actual.StartTimeNS)
				l.onRejected(reason, actual, perr)
			}
			// An unverified transport cannot be fixed by accepting another peer.
			if errors.Is(perr, ErrWindowsPipeUnverifiedEG18a) {
				return nil, perr
			}
			continue
		}
		return tls.Server(c, l.tlsCfg), nil
	}
}

// Close closes the underlying local listener.
func (l *PeerCheckedTLSListener) Close() error {
	var err error
	l.closeOnce.Do(func() {
		err = l.raw.Close()
	})
	return err
}

// Addr returns the underlying listener address.
func (l *PeerCheckedTLSListener) Addr() net.Addr { return l.raw.Addr() }
