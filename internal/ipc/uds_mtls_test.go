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
	// F6G-03: Overlong path under nonexistent dir must NOT create dir; pre-existing dir perm must NOT be mutated!
	overDir := filepath.Join(baseDir, strings.Repeat("b", 95))
	if _, err := ListenDesktopTransport(filepath.Join(overDir, "x.sock")); !errors.Is(err, ErrSunPathTooLong) {
		t.Fatalf("expected ErrSunPathTooLong for overlong path")
	}
	if _, serr := os.Stat(overDir); !os.IsNotExist(serr) {
		t.Fatal("F6G-03 failed: overlong path created parent directory before validating length")
	}
	if err := os.Chmod(baseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tr, err := ListenDesktopTransport(path100)
	if err != nil {
		t.Fatalf("SP-04 failed: 100-byte path must succeed, got %v", err)
	}
	defer tr.Cleanup()
	if st, err := os.Stat(baseDir); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("F6G-03 failed: pre-existing caller dir mode was mutated to %v", st.Mode().Perm())
	}
	// F6G-03: Active/in-use socket MUST be refused with ErrSocketInUse and left intact!
	if _, err := ListenDesktopTransport(path100); !errors.Is(err, ErrSocketInUse) {
		t.Fatalf("F6G-03 failed: active socket must fail ErrSocketInUse, got %v", err)
	}
	if st, err := os.Stat(tr.Endpoint); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 UDS socket still intact, got %v err=%v", st, err)
	}
	// Default auto-created dir MUST be 0700 and Cleanup must NOT delete foreign files added inside!
	autoTr, err := ListenDesktopTransport("")
	if err != nil {
		t.Fatal(err)
	}
	autoDir := filepath.Dir(autoTr.Endpoint)
	if st, err := os.Stat(autoDir); err != nil || st.Mode().Perm() != 0o700 {
		autoTr.Cleanup()
		t.Fatalf("expected auto-created UDS dir 0700, got %v err=%v", st, err)
	}
	foreignFile := filepath.Join(autoDir, "keep-me.txt")
	if err := os.WriteFile(foreignFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	autoTr.Cleanup()
	if _, serr := os.Stat(foreignFile); serr != nil {
		t.Fatalf("F6G-03 failed: Cleanup recursively deleted foreign file: %v", serr)
	}
	_ = os.Remove(foreignFile)
	_ = os.Remove(autoDir)

	// F6G-03: If socket at Endpoint is replaced before Cleanup, Cleanup MUST NOT unlink replacement!
	repDir, err := os.MkdirTemp("/tmp", "ttrp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(repDir) })
	repSock := filepath.Join(repDir, "r.sock")
	trRep, err := ListenDesktopTransport(repSock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(repSock); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repSock, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	trRep.Cleanup()
	if got, rerr := os.ReadFile(repSock); rerr != nil || string(got) != "replacement" {
		t.Fatalf("F6G-03 failed: Cleanup unlinked replaced endpoint: got=%q err=%v", got, rerr)
	}

	// F6G-03: If auto-created ownedDir is renamed and replaced by another empty dir OR regular file,
	// Cleanup MUST verify dir identity and preserve the replacement!
	for _, replaceWithFile := range []bool{false, true} {
		trDir, err := ListenDesktopTransport("")
		if err != nil {
			t.Fatal(err)
		}
		origDir := filepath.Dir(trDir.Endpoint)
		movedDir := origDir + "-moved"
		if err := os.Rename(origDir, movedDir); err != nil {
			trDir.Cleanup()
			t.Fatal(err)
		}
		if replaceWithFile {
			if err := os.WriteFile(origDir, []byte("file-replacement"), 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := os.Mkdir(origDir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		trDir.Cleanup()
		if _, serr := os.Lstat(origDir); serr != nil {
			t.Fatalf("F6G-03 failed (file=%v): Cleanup deleted replaced ownedDir path: %v", replaceWithFile, serr)
		}
		_ = os.Remove(origDir)
		_ = os.RemoveAll(movedDir)
	}
	// F6G-03: Caller-specified missing parent dir created via MkdirAll MUST be preserved on Cleanup!
	callerBase, err := os.MkdirTemp("/tmp", "ttcb-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(callerBase) })
	callerSub := filepath.Join(callerBase, "nested")
	trCaller, err := ListenDesktopTransport(filepath.Join(callerSub, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	trCaller.Cleanup()
	if st, serr := os.Stat(callerSub); serr != nil || !st.IsDir() {
		t.Fatalf("F6G-03 failed: Cleanup removed caller-supplied directory %q: %v", callerSub, serr)
	}

	// F6G-03: Two real sockets with DIFFERENT inodes -> removeIfSameSocket MUST preserve socket B!
	sockA := filepath.Join(callerBase, "a.sock")
	sockB := filepath.Join(callerBase, "b.sock")
	lnA, err := net.Listen("unix", sockA)
	if err != nil {
		t.Fatal(err)
	}
	defer lnA.Close()
	lnB, err := net.Listen("unix", sockB)
	if err != nil {
		t.Fatal(err)
	}
	defer lnB.Close()
	infoA, _ := os.Lstat(sockA)
	if removed, rerr := removeIfSameSocket(sockB, infoA); removed || rerr != nil {
		t.Fatalf("F6G-03 failed: mismatched socket inode must not unlink: removed=%v err=%v", removed, rerr)
	}
	if _, serr := os.Lstat(sockB); serr != nil {
		t.Fatalf("F6G-03 failed: socket B deleted on inode mismatch: %v", serr)
	}

	// F6G-03: Stale-probe replacement & chmod-failure replacement MUST preserve replacement!
	stalePath := filepath.Join(callerBase, "stale.sock")
	lnStale, err := net.Listen("unix", stalePath)
	if err != nil {
		t.Fatal(err)
	}
	lnStale.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = lnStale.Close()
	if _, err := listenDesktopTransportWithHooks(stalePath, func(p string) {
		_ = os.Remove(p)
		_ = os.WriteFile(p, []byte("stale-replaced"), 0o600)
	}, nil); !errors.Is(err, ErrSocketInUse) {
		t.Fatalf("F6G-03 stale replacement expected ErrSocketInUse, got %v", err)
	}
	if got, rerr := os.ReadFile(stalePath); rerr != nil || string(got) != "stale-replaced" {
		t.Fatalf("F6G-03 stale replacement deleted: got=%q err=%v", got, rerr)
	}
	chmodPath := filepath.Join(callerBase, "chmod.sock")
	if _, err := listenDesktopTransportWithHooks(chmodPath, nil, func(p string) {
		_ = os.Remove(p)
		// Replace with broken symlink so os.Chmod fails AND replacement must stay untouched!
		_ = os.Symlink(filepath.Join(callerBase, "does-not-exist"), p)
	}); err == nil {
		t.Fatal("F6G-03 chmod replacement expected chmod failure")
	}
	if lst, lerr := os.Lstat(chmodPath); lerr != nil || lst.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("F6G-03 chmod error path deleted replacement symlink: lst=%v err=%v", lst, lerr)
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
	beforeRej := rejectedCount.Load()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperDialUDSChild$")
	cmd.Env = append(os.Environ(), "TONGTOU_TEST_UDS_DIAL="+tr.Endpoint)
	if runErr := cmd.Run(); runErr != nil {
		t.Fatalf("helper child failed to run: %v", runErr)
	}
	if rejectedCount.Load() <= beforeRej {
		t.Fatalf("T-O1-05 failed: separate OS process was not rejected before TLS (before=%d after=%d)", beforeRej, rejectedCount.Load())
	}
}

func TestHelperDialUDSChild(t *testing.T) {
	sock := strings.TrimSpace(os.Getenv("TONGTOU_TEST_UDS_DIAL"))
	if sock == "" {
		return
	}
	c, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	var buf [16]byte
	_, _ = c.Read(buf[:])
}
