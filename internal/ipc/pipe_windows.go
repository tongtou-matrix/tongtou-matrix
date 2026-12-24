//go:build windows

package ipc

import "net"

// DesktopTransportListener holds an opened local transport listener and cleanup hook.
type DesktopTransportListener struct {
	Transport string
	Endpoint  string
	Listener  net.Listener
	Cleanup   func()
}

// ListenDesktopTransport fails closed on Windows until native Windows EG-18a (SP-05/06/07) closes.
// Never falls back to TCP (Plan V3.6 §4.2 / T-O1-07).
func ListenDesktopTransport(_ string) (*DesktopTransportListener, error) {
	return nil, ErrWindowsPipeUnverifiedEG18a
}
