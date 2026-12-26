package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

// The CLI starts a byte relay on its stdin/stdout. Only the host owns
// the server, the execution record and access to the ledger.
func listenPeer(dir string) (*ipc.DesktopTransportListener, error) {
	if runtime.GOOS != "windows" {
		return ipc.ListenDesktopTransport("")
	}
	return listenWindowsPeer(dir)
}

func listenWindowsPeer(dir string) (*ipc.DesktopTransportListener, error) {
	// Windows AF_UNIX stream in a private directory. No named pipe or TCP.
	name := filepath.Join(dir, "p-"+rand.Text()[:16]+".sock")
	if len(name) > ipc.MaxUnixSunPathBytes || checkPrivateDirectory(dir, false) != nil {
		return nil, errPeerBinding
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		return nil, errPeerBinding
	}
	// Windows cannot unlink the socket while the listener handle is open.
	l.SetUnlinkOnClose(false)
	return &ipc.DesktopTransportListener{
		Transport: "uds", Endpoint: name, Listener: l,
		Cleanup: func() {
			_ = l.Close()
			_ = os.Remove(name)
		},
	}, nil
}

func (b *peerBinding) startStdio(ctx context.Context) (string, func(), error) {
	if err := b.Check(ctx); err != nil {
		return "", nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		clear(key)
		return "", nil, errPeerBinding
	}
	t, err := listenPeer(b.round.app.b02Dir())
	if err != nil {
		clear(key)
		return "", nil, errPeerBinding
	}
	binding := hex.EncodeToString(key) + "@" + t.Endpoint
	live, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer clear(key)
		closed := make(chan struct{})
		stop := context.AfterFunc(live, func() {
			_ = t.Listener.Close()
			close(closed)
		})
		defer t.Cleanup()
		b.servePeerConnection(live, t.Listener, key)
		if !stop() {
			// A second Close may return before the first releases the handle.
			<-closed
		}
	}()
	return binding, func() { cancel(); <-done }, nil
}

func (b *peerBinding) servePeerConnection(ctx context.Context, l net.Listener, key []byte) {
	for ctx.Err() == nil {
		c, err := l.Accept()
		if err != nil {
			return
		}
		stop := context.AfterFunc(ctx, func() { _ = c.Close() })
		if authenticatePeer(c, key, true) && b.Check(ctx) == nil {
			// Single use. No rebinding or replay after disconnect.
			_ = l.Close()
			_ = b.server.Serve(ctx, c, c)
			stop()
			_ = c.Close()
			return
		}
		stop()
		_ = c.Close()
	}
}

// Each side proves possession of the one-use key over a fresh challenge.
// Distinct tags prevent a reflected proof being used in the other direction.
func peerProof(key []byte, role byte, challenge []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte{role})
	h.Write(challenge)
	return h.Sum(nil)
}

func authenticatePeer(c net.Conn, key []byte, host bool) bool {
	if len(key) != 32 || c.SetDeadline(time.Now().Add(3*time.Second)) != nil {
		return false
	}
	prove := func(role byte) bool {
		challenge := make([]byte, 32)
		if _, err := io.ReadFull(c, challenge); err != nil {
			return false
		}
		_, err := c.Write(peerProof(key, role, challenge))
		return err == nil
	}
	verify := func(role byte) bool {
		challenge, proof := make([]byte, 32), make([]byte, 32)
		if _, err := rand.Read(challenge); err != nil {
			return false
		}
		if _, err := c.Write(challenge); err != nil {
			return false
		}
		_, err := io.ReadFull(c, proof)
		return err == nil && hmac.Equal(proof, peerProof(key, role, challenge))
	}
	if host {
		if !verify('C') || !prove('H') {
			return false
		}
	} else if !prove('C') || !verify('H') {
		return false
	}
	return c.SetDeadline(time.Time{}) == nil
}

func relayPeerStdio(in io.Reader, out io.Writer) error {
	binding := os.Getenv(adapter.PeerBindingEnv)
	_ = os.Unsetenv(adapter.PeerBindingEnv)
	return relayPeer(binding, in, out)
}

func relayPeer(binding string, in io.Reader, out io.Writer) error {
	secret, path, ok := strings.Cut(binding, "@")
	if !ok || len(secret) != 64 || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		len(path) > ipc.MaxUnixSunPathBytes || !strings.HasSuffix(path, ".sock") || strings.HasPrefix(path, `\\`) {
		return errPeerBinding
	}
	key, err := hex.DecodeString(secret)
	if err != nil {
		return errPeerBinding
	}
	defer clear(key)
	c, err := net.DialTimeout("unix", path, 3*time.Second)
	if err != nil {
		return errPeerBinding
	}
	defer c.Close()
	if !authenticatePeer(c, key, false) {
		return errPeerBinding
	}
	clear(key)
	go func() {
		if _, err := io.Copy(c, in); err != nil {
			_ = c.Close()
			return
		}
		_ = c.(*net.UnixConn).CloseWrite()
	}()
	if _, err = io.Copy(out, c); err != nil {
		return errPeerBinding
	}
	return nil
}
