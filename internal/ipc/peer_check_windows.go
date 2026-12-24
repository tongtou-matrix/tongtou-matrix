//go:build windows

package ipc

import "net"

// ReadProcessIdentity fails closed on Windows until native Windows EG-18a Spike (SP-05/06/07) closes.
func ReadProcessIdentity(_ int) (PeerIdentity, error) {
	return PeerIdentity{}, ErrWindowsPipeUnverifiedEG18a
}

// InspectConnPeerIdentity fails closed on Windows until native Windows EG-18a Spike (SP-05/06/07) closes.
func InspectConnPeerIdentity(_ net.Conn) (PeerIdentity, error) {
	return PeerIdentity{}, ErrWindowsPipeUnverifiedEG18a
}
