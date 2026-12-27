//go:build windows

package ipc

import (
	"errors"
	"net"
	"os"
	"testing"
)

func TestEG18aWindowsPipeNoFallback(t *testing.T) {
	for _, endpoint := range []string{"", `\\.\pipe\tongtou`, "127.0.0.1:0", "[::1]:0", "local.sock"} {
		tr, err := ListenDesktopTransport(endpoint)
		if tr != nil || !errors.Is(err, ErrWindowsPipeUnverifiedEG18a) {
			t.Errorf("ListenDesktopTransport(%q) = %v, %v", endpoint, tr, err)
		}
	}
	for _, pid := range []int{0, os.Getpid()} {
		id, err := ReadProcessIdentity(pid)
		if id != (PeerIdentity{}) || !errors.Is(err, ErrWindowsPipeUnverifiedEG18a) {
			t.Errorf("ReadProcessIdentity(%d) = %v, %v", pid, id, err)
		}
	}
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	for _, c := range []net.Conn{nil, server} {
		id, err := InspectConnPeerIdentity(c)
		if id != (PeerIdentity{}) || !errors.Is(err, ErrWindowsPipeUnverifiedEG18a) {
			t.Errorf("InspectConnPeerIdentity(%T) = %v, %v", c, id, err)
		}
	}
}
