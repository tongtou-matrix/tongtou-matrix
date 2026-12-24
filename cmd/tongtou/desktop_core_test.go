//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

func TestDesktopCoreContractLHandshakeMTLSSSELockoutAndStdinEOFDrain(t *testing.T) {
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(edPub)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	tok := strings.Repeat("5a", 32)

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderrBuf bytes.Buffer

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- runDesktopCoreWithIO(ctx, desktopCoreRuntimeOpts{
			Stdin:          stdinR,
			Stdout:         stdoutW,
			Stderr:         &stderrBuf,
			ExpectedParent: os.Getpid(),
			InitTimeout:    3 * time.Second,
			DrainTimeout:   2 * time.Second,
		})
	}()

	initBytes, _ := json.Marshal(ipc.DesktopInitFrame{
		ProtoVer:        ipc.DesktopProtoV1,
		ClientPubKeyPEM: pubPEM,
		BootstrapToken:  tok,
		ParentPID:       os.Getpid(),
	})
	if _, err := stdinW.Write(append(initBytes, '\n')); err != nil {
		t.Fatal(err)
	}

	// Read READY frame from stdout while keeping stdinW OPEN (T-LL-03)!
	line, err := bufio.NewReader(stdoutR).ReadBytes('\n')
	if err != nil {
		t.Fatalf("failed reading READY frame: %v (stderr=%s)", err, stderrBuf.String())
	}
	var ready ipc.DesktopReadyFrame
	if err := json.Unmarshal(line, &ready); err != nil || ready.Status != "READY" || ready.ServerName != ipc.DesktopServerName {
		t.Fatalf("unexpected READY frame: %+v err=%v", ready, err)
	}

	// Build pinned TLS 1.3 mTLS client.
	rootPool := x509.NewCertPool()
	if !rootPool.AppendCertsFromPEM([]byte(ready.RootCACertPEM)) {
		t.Fatal("failed parsing root CA")
	}
	cliBlk, _ := pem.Decode([]byte(ready.SignedClientCertPEM))
	cliCert := tls.Certificate{Certificate: [][]byte{cliBlk.Bytes}, PrivateKey: edPriv}
	srvBlk, _ := pem.Decode([]byte(ready.ServerCertPEM))
	wantSrvSum := sha256.Sum256(srvBlk.Bytes)
	if hex.EncodeToString(wantSrvSum[:]) != ready.ServerCertFingerprint {
		t.Fatal("READY server cert fingerprint mismatch")
	}

	mkClient := func() *http.Client {
		return &http.Client{
			Transport: &http.Transport{
				DialTLSContext: func(c context.Context, _, _ string) (net.Conn, error) {
					raw, derr := (&net.Dialer{}).DialContext(c, "unix", ready.Endpoint)
					if derr != nil {
						return nil, derr
					}
					tc := tls.Client(raw, &tls.Config{
						MinVersion:             tls.VersionTLS13,
						MaxVersion:             tls.VersionTLS13,
						ServerName:             ready.ServerName,
						RootCAs:                rootPool,
						Certificates:           []tls.Certificate{cliCert},
						SessionTicketsDisabled: true,
					})
					if herr := tc.HandshakeContext(c); herr != nil {
						_ = raw.Close()
						return nil, herr
					}
					return tc, nil
				},
			},
		}
	}

	// T-LL-04: Two independent connections succeed without token (certificate + OS peer check).
	for i := 0; i < 2; i++ {
		resp, err := mkClient().Get("https://" + ready.ServerName + "/api/v1/health")
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("mTLS health #%d failed: resp=%v err=%v", i, resp, err)
		}
		_ = resp.Body.Close()
	}

	// SP-02: >= 1 MiB Chinese UTF-8 echo roundtrip over mTLS.
	bigBody := bytes.Repeat([]byte("通透矩阵UTF8测试"), 60000) // ~1.2 MiB
	respEcho, err := mkClient().Post("https://"+ready.ServerName+"/api/v1/echo", "application/octet-stream", bytes.NewReader(bigBody))
	if err != nil || respEcho.StatusCode != 200 {
		t.Fatalf("SP-02 1MiB UTF-8 echo failed: resp=%v err=%v", respEcho, err)
	}
	gotEcho, _ := io.ReadAll(respEcho.Body)
	_ = respEcho.Body.Close()
	if !bytes.Equal(gotEcho, bigBody) {
		t.Fatalf("SP-02 1MiB UTF-8 echo byte mismatch: got=%d want=%d", len(gotEcho), len(bigBody))
	}

	// SP-03: SSE /events/stream with Last-Event-ID resume.
	reqSSE, _ := http.NewRequest(http.MethodGet, "https://"+ready.ServerName+"/events/stream?count=3", nil)
	reqSSE.Header.Set("Last-Event-ID", "10")
	respSSE, err := mkClient().Do(reqSSE)
	if err != nil || respSSE.StatusCode != 200 {
		t.Fatalf("SP-03 SSE failed: resp=%v err=%v", respSSE, err)
	}
	sseBytes, _ := io.ReadAll(respSSE.Body)
	_ = respSSE.Body.Close()
	if !strings.Contains(string(sseBytes), "id: 11") || !strings.Contains(string(sseBytes), "id: 13") {
		t.Fatalf("SP-03 SSE Last-Event-ID resume mismatch: %q", string(sseBytes))
	}

	// §4.4 non-whitelisted path rejected with 403!
	resp403, err := mkClient().Get("https://" + ready.ServerName + "/etc/passwd")
	if err != nil || resp403.StatusCode != http.StatusForbidden {
		t.Fatalf("disallowed path must return 403, got resp=%v err=%v", resp403, err)
	}
	_ = resp403.Body.Close()

	// T-O1-06: Replaying consumed bootstrap token returns 401 x5 then 423 Locked!
	for i := 1; i <= 6; i++ {
		r, err := mkClient().Post("https://"+ready.ServerName+"/api/v1/bootstrap/verify", "application/json",
			strings.NewReader(`{"token":"`+tok+`"}`))
		if err != nil {
			t.Fatalf("replay #%d err: %v", i, err)
		}
		_ = r.Body.Close()
		wantCode := http.StatusUnauthorized
		if i == 6 {
			wantCode = http.StatusLocked
		}
		if r.StatusCode != wantCode {
			t.Fatalf("replay #%d expected %d, got %d", i, wantCode, r.StatusCode)
		}
	}

	// T-O1-07: Deleting UDS causes request failure with zero TCP fallback.
	_ = os.Remove(ready.Endpoint)
	if _, err := mkClient().Get("https://" + ready.ServerName + "/api/v1/health"); err == nil {
		t.Fatal("T-O1-07 failed: deleted UDS must fail closed")
	}

	// T-LL-01: Closing stdin triggers Draining and clean exit <= 3s!
	startDrain := time.Now()
	_ = stdinW.Close()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("desktop-core exit error: %v", err)
		}
		if elapsed := time.Since(startDrain); elapsed > DesktopDrainTimeout {
			t.Fatalf("T-LL-01 exceeded 3s drain budget: %v", elapsed)
		}
	case <-time.After(DesktopDrainTimeout + time.Second):
		t.Fatal("T-LL-01 timed out waiting for desktop-core exit on stdin EOF")
	}
	_ = stdinR.Close()
	_ = stdoutR.Close()
	_ = stdoutW.Close()
}

func TestDesktopEnvSanitizationAndSafePath(t *testing.T) {
	dirty := []string{
		"ELECTRON_RUN_AS_NODE=1",
		"NODE_OPTIONS=--inspect=0.0.0.0:9229",
		"NODE_DEBUG=tls",
		"DYLD_INSERT_LIBRARIES=/tmp/evil.dylib",
		"LD_PRELOAD=/tmp/evil.so",
		"SSLKEYLOGFILE=/tmp/keys.log",
		"HOME=/tmp/home",
		"NO_PROXY=evil.com",
		"PATH=/tmp/untrusted",
	}
	clean := SanitizeDesktopChildEnv(dirty, nil)
	joined := strings.Join(clean, "\n")
	for _, banned := range []string{"ELECTRON_", "NODE_OPTIONS", "NODE_DEBUG", "DYLD_", "LD_PRELOAD", "SSLKEYLOGFILE", "evil.com"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("dirty env leaked %q in %s", banned, joined)
		}
	}
	if !strings.Contains(joined, "NO_PROXY="+desktopNoProxyValue) || !strings.Contains(joined, "no_proxy="+desktopNoProxyValue) {
		t.Fatalf("missing both-case NO_PROXY/no_proxy in %s", joined)
	}
}

func TestDesktopCoreTLL02RejectsMalformedInitAndHelp(t *testing.T) {
	if code := run([]string{"desktop-core", "--help"}); code != 0 {
		t.Fatalf("desktop-core --help exited %d", code)
	}
	var outBuf, errBuf bytes.Buffer
	err := runDesktopCoreWithIO(context.Background(), desktopCoreRuntimeOpts{
		Stdin:          strings.NewReader("{bad-json}\n"),
		Stdout:         &outBuf,
		Stderr:         &errBuf,
		ExpectedParent: os.Getpid(),
		InitTimeout:    time.Second,
	})
	if err == nil || outBuf.Len() != 0 {
		t.Fatalf("T-LL-02 failed: malformed init must reject with empty stdout, err=%v out=%q", err, outBuf.String())
	}
}
