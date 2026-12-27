package ipc

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

type singlePipeListener struct {
	net.Listener
	conn net.Conn
}

func (l *singlePipeListener) Accept() (net.Conn, error) {
	if l.conn == nil {
		return nil, net.ErrClosed
	}
	c := l.conn
	l.conn = nil
	return c, nil
}

func TestEG18aUnverifiedPeerStopsBeforeTLS(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	raw := &singlePipeListener{conn: server}
	expected := PeerIdentity{PID: 1, StartTimeNS: 1}
	var rejected error
	ln := NewPeerCheckedTLSListener(raw, nil, expected, func(_ string, _ PeerIdentity, err error) {
		rejected = err
	})
	ln.checkPeer = func(net.Conn) (PeerIdentity, error) {
		return expected, ErrWindowsPipeUnverifiedEG18a
	}
	c, err := ln.Accept()
	if c != nil || !errors.Is(err, ErrWindowsPipeUnverifiedEG18a) || !errors.Is(rejected, ErrWindowsPipeUnverifiedEG18a) {
		t.Fatalf("expected terminal, audited denial; conn=%v err=%v audit=%v", c, err, rejected)
	}
	if _, err := client.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("peer did not close before TLS: %v", err)
	}
}
