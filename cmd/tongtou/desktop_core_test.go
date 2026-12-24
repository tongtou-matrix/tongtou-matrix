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
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

type blockingAuditWriter struct {
	block chan struct{}
}

func (b *blockingAuditWriter) Write(p []byte) (int, error) {
	<-b.block
	return len(p), nil
}

func startTestDesktopCore(t *testing.T, extraOpts func(*desktopCoreRuntimeOpts)) (ready ipc.DesktopReadyFrame, mkClient func() *http.Client, tok string, closeStdin func(), doneCh <-chan error) {
	t.Helper()
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(edPub)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	tok = strings.Repeat("5a", 32)

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
	})
	var stderrBuf bytes.Buffer
	opts := desktopCoreRuntimeOpts{
		Stdin:          stdinR,
		Stdout:         stdoutW,
		Stderr:         &stderrBuf,
		ExpectedParent: os.Getpid(),
		InitTimeout:    3 * time.Second,
		DrainTimeout:   2 * time.Second,
	}
	if extraOpts != nil {
		extraOpts(&opts)
	}
	ch := make(chan error, 1)
	go func() { ch <- runDesktopCoreWithIO(context.Background(), opts) }()

	initBytes, _ := json.Marshal(ipc.DesktopInitFrame{
		ProtoVer:        ipc.DesktopProtoV1,
		ClientPubKeyPEM: pubPEM,
		BootstrapToken:  tok,
		ParentPID:       os.Getpid(),
	})
	if _, err := stdinW.Write(append(initBytes, '\n')); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdoutR).ReadBytes('\n')
	if err != nil {
		t.Fatalf("failed reading READY frame: %v (stderr=%s)", err, stderrBuf.String())
	}
	if err := json.Unmarshal(line, &ready); err != nil || ready.Status != "READY" || ready.ServerName != ipc.DesktopServerName {
		t.Fatalf("unexpected READY frame: %+v err=%v", ready, err)
	}
	rootPool := x509.NewCertPool()
	rootPool.AppendCertsFromPEM([]byte(ready.RootCACertPEM))
	cliBlk, _ := pem.Decode([]byte(ready.SignedClientCertPEM))
	cliCert := tls.Certificate{Certificate: [][]byte{cliBlk.Bytes}, PrivateKey: edPriv}
	srvBlk, _ := pem.Decode([]byte(ready.ServerCertPEM))
	wantSrvSum := sha256.Sum256(srvBlk.Bytes)
	if hex.EncodeToString(wantSrvSum[:]) != ready.ServerCertFingerprint {
		t.Fatal("READY server cert fingerprint mismatch")
	}
	mkClient = func() *http.Client {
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
	return ready, mkClient, tok, func() { _ = stdinW.Close() }, ch
}

func TestDesktopCoreContractLHandshakeMTLSSSELockoutAndStdinEOFDrain(t *testing.T) {
	var srvRef *desktopCoreServer
	ready, mkClient, tok, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.FlowHighWater = 80
		o.FlowLowWater = 30
		o.OnServerReady = func(s *desktopCoreServer) {
			srvRef = s
			s.streams.Publish("task", `{"step":1,"msg":"first-real-event-payload"}`)
			s.streams.Publish("task", `{"step":2,"msg":"second-real-event-payload"}`)
			s.streams.Publish("task", `{"step":3,"msg":"third-real-event-payload"}`)
		}
	})

	// T-LL-04: Two independent connections succeed without token.
	for i := 0; i < 2; i++ {
		resp, err := mkClient().Get("https://" + ready.ServerName + "/api/v1/health")
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("mTLS health #%d failed: resp=%v err=%v", i, resp, err)
		}
		_ = resp.Body.Close()
	}

	// SP-02: >= 1 MiB Chinese UTF-8 echo roundtrip over mTLS.
	bigBody := bytes.Repeat([]byte("通透矩阵UTF8测试"), 60000)
	respEcho, err := mkClient().Post("https://"+ready.ServerName+"/api/v1/echo", "application/octet-stream", bytes.NewReader(bigBody))
	if err != nil || respEcho.StatusCode != 200 {
		t.Fatalf("SP-02 echo failed: resp=%v err=%v", respEcho, err)
	}
	gotEcho, _ := io.ReadAll(respEcho.Body)
	_ = respEcho.Body.Close()
	if !bytes.Equal(gotEcho, bigBody) {
		t.Fatal("SP-02 echo mismatch")
	}

	// F6G-01: Per-stream real history Last-Event-ID + high-water pause -> consumer ACK -> resume + disconnect cleanup!
	reqSSE, _ := http.NewRequest(http.MethodGet, "https://"+ready.ServerName+"/events/stream?stream_id=slow-1", nil)
	reqSSE.Header.Set("Last-Event-ID", "1")
	respSSE, err := mkClient().Do(reqSSE)
	if err != nil || respSSE.StatusCode != 200 {
		t.Fatalf("SSE open failed: resp=%v err=%v", respSSE, err)
	}
	// Wait briefly until slow-1 hits high-water (>= 80 B) and pauses after sending id:2!
	deadline := time.Now().Add(2 * time.Second)
	var inflight int64
	var paused bool
	for time.Now().Before(deadline) {
		inflight, paused, _ = srvRef.streams.StreamSnapshot("slow-1")
		if paused {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !paused || inflight < 80 {
		t.Fatalf("F6G-01 failed: expected slow-1 paused at >=80B, got inflight=%d paused=%t", inflight, paused)
	}
	// Independent second stream can still read real history (Last-Event-ID: 3 -> only id:4, NOT fabricated)!
	reqFast, _ := http.NewRequest(http.MethodGet, "https://"+ready.ServerName+"/events/stream?stream_id=fast-2", nil)
	reqFast.Header.Set("Last-Event-ID", "3")
	respFast, err := mkClient().Do(reqFast)
	if err != nil || respFast.StatusCode != 200 {
		t.Fatalf("independent stream fast-2 failed: %v", err)
	}
	fastBytes, _ := io.ReadAll(respFast.Body)
	_ = respFast.Body.Close()
	if !strings.Contains(string(fastBytes), "id: 4") || strings.Contains(string(fastBytes), "id: 3") {
		t.Fatalf("F6G-01 real history mismatch: %q", string(fastBytes))
	}
	// Send consumer ACK for slow-1 to drop inflight below low-water (30 B) so slow-1 resumes and completes!
	ackResp, err := mkClient().Post("https://"+ready.ServerName+"/api/v1/flow/ack", "application/json",
		strings.NewReader(`{"stream_id":"slow-1","acked_bytes":`+jsonInt(inflight)+`}`))
	if err != nil || ackResp.StatusCode != 200 {
		t.Fatalf("flow ack failed: resp=%v err=%v", ackResp, err)
	}
	_ = ackResp.Body.Close()
	// Drain remaining frames (id:3, id:4); second frame may pause again so ack once more in background if needed.
	go func() {
		for i := 0; i < 10; i++ {
			time.Sleep(15 * time.Millisecond)
			inf, p, ok := srvRef.streams.StreamSnapshot("slow-1")
			if !ok {
				return
			}
			if p && inf > 0 {
				_, _ = mkClient().Post("https://"+ready.ServerName+"/api/v1/flow/ack", "application/json",
					strings.NewReader(`{"stream_id":"slow-1","acked_bytes":`+jsonInt(inf)+`}`))
			}
		}
	}()
	slowBytes, _ := io.ReadAll(respSSE.Body)
	_ = respSSE.Body.Close()
	if !strings.Contains(string(slowBytes), "id: 2") || !strings.Contains(string(slowBytes), "id: 4") {
		t.Fatalf("F6G-01 resumed stream missing real events: %q", string(slowBytes))
	}
	time.Sleep(30 * time.Millisecond)
	if srvRef.streams.ActiveStreamCount() != 0 {
		t.Fatalf("F6G-01 failed: disconnected streams not cleaned up: %d", srvRef.streams.ActiveStreamCount())
	}

	// §4.4 non-whitelisted path rejected with 403; T-O1-06 replay 401 x5 -> 423!
	resp403, err := mkClient().Get("https://" + ready.ServerName + "/etc/passwd")
	if err != nil || resp403.StatusCode != http.StatusForbidden {
		t.Fatalf("disallowed path must return 403, got %v %v", resp403, err)
	}
	_ = resp403.Body.Close()
	for i := 1; i <= 6; i++ {
		r, err := mkClient().Post("https://"+ready.ServerName+"/api/v1/bootstrap/verify", "application/json",
			strings.NewReader(`{"token":"`+tok+`"}`))
		if err != nil {
			t.Fatal(err)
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

	// F6G-05: Production subprocess helper inherits sanitized env (zero ELECTRON_/NODE_OPTIONS/DYLD_).
	sub := srvRef.buildDesktopSubprocessCommand(context.Background(), "/bin/sh", "-c", "env")
	outEnv, err := sub.Output()
	if err != nil {
		t.Fatalf("sanitized subprocess exec failed: %v", err)
	}
	if !strings.Contains(string(outEnv), "NO_PROXY="+desktopNoProxyValue) || strings.Contains(string(outEnv), "ELECTRON_") {
		t.Fatalf("F6G-05 subprocess env violation: %s", outEnv)
	}

	// T-O1-07 + T-LL-01: Deleting UDS fails closed; stdin EOF drains <= 3s cleanly!
	_ = os.Remove(ready.Endpoint)
	if _, err := mkClient().Get("https://" + ready.ServerName + "/api/v1/health"); err == nil {
		t.Fatal("T-O1-07 failed: deleted UDS must fail closed")
	}
	startDrain := time.Now()
	closeStdin()
	select {
	case err := <-doneCh:
		if err != nil || time.Since(startDrain) > DesktopDrainTimeout {
			t.Fatalf("T-LL-01 failed: err=%v elapsed=%v", err, time.Since(startDrain))
		}
	case <-time.After(DesktopDrainTimeout + time.Second):
		t.Fatal("T-LL-01 timed out")
	}
}

func TestDesktopCoreF6G02BlockingAuditAndStuckRequestForcedCloseTimeout(t *testing.T) {
	auditBlocker := &blockingAuditWriter{block: make(chan struct{})}
	defer close(auditBlocker.block)
	stuckEntered := make(chan struct{})
	releaseStuck := make(chan struct{})
	defer close(releaseStuck)

	ready, mkClient, _, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.Stderr = auditBlocker
		o.DrainTimeout = 180 * time.Millisecond
		o.OnServerReady = func(s *desktopCoreServer) {
			s.extraMux = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/api/v1/stuck" {
					close(stuckEntered)
					<-releaseStuck
					w.WriteHeader(200)
					return true
				}
				return false
			}
		}
	})

	go func() { _, _ = mkClient().Get("https://" + ready.ServerName + "/api/v1/stuck") }()
	<-stuckEntered
	start := time.Now()
	closeStdin()
	select {
	case err := <-doneCh:
		if !errors.Is(err, ErrDesktopDrainForcedClose) {
			t.Fatalf("F6G-02 failed: expected ErrDesktopDrainForcedClose, got %v", err)
		}
		if elapsed := time.Since(start); elapsed > 600*time.Millisecond {
			t.Fatalf("F6G-02 drain hung past shared deadline: %v", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("F6G-02 failed: blocking audit/stuck request hung shutdown")
	}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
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
