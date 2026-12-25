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
	go func() { ch <- runDesktopCoreWithIO(desktopParentCtx(opts), opts) }()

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
	// F6G-05: Place decoy binary FIRST in parent PATH, plus symlink escape, noisy & slow test probes!
	decoyDir := t.TempDir()
	approvedDir := t.TempDir()
	if err := os.WriteFile(decoyDir+"/tt-probe-tool", []byte("#!/bin/sh\necho DECOY\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(approvedDir+"/tt-probe-tool", []byte("#!/bin/sh\necho APPROVED\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoyDir+"/tt-probe-tool", approvedDir+"/tt-escape-link"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(approvedDir+"/tt-noisy-tool", []byte("#!/bin/sh\nawk 'BEGIN{for(i=0;i<3000;i++)print \"0123456789abcdef0123456789abcdef\"}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(approvedDir+"/tt-slow-tool", []byte("#!/bin/sh\nsleep 10\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", decoyDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ELECTRON_RUN_AS_NODE", "1")

	var srvRef *desktopCoreServer
	ready, mkClient, tok, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.FlowHighWater = 80
		o.FlowLowWater = 30
		o.TrustedPathDirs = []string{approvedDir}
		o.OnServerReady = func(s *desktopCoreServer) {
			srvRef = s
			s.mu.Lock()
			s.probeAllowlist["probe_bare"] = desktopProbeSpec{Name: "tt-probe-tool", Timeout: 2 * time.Second}
			s.probeAllowlist["probe_abs"] = desktopProbeSpec{Name: approvedDir + "/tt-probe-tool", Timeout: 2 * time.Second}
			s.probeAllowlist["probe_escape"] = desktopProbeSpec{Name: "tt-escape-link", Timeout: 2 * time.Second}
			s.probeAllowlist["probe_noisy"] = desktopProbeSpec{Name: "tt-noisy-tool", Timeout: 3 * time.Second}
			s.probeAllowlist["probe_slow"] = desktopProbeSpec{Name: "tt-slow-tool", Timeout: 120 * time.Millisecond}
			s.mu.Unlock()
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

	// F6G-01: Live SSE stream + duplicate ID rejection (409) + post-connect Publish + immediate ACK!
	liveCtx, cancelLive := context.WithCancel(context.Background())
	defer cancelLive()
	reqSSE, _ := http.NewRequestWithContext(liveCtx, http.MethodGet, "https://"+ready.ServerName+"/events/stream?stream_id=slow-1", nil)
	reqSSE.Header.Set("Last-Event-ID", "1")
	respSSE, err := mkClient().Do(reqSSE)
	if err != nil || respSSE.StatusCode != 200 {
		t.Fatalf("SSE open failed: resp=%v err=%v", respSSE, err)
	}
	// Duplicate active stream_id MUST return 409 Conflict without clobbering slow-1!
	dupResp, err := mkClient().Get("https://" + ready.ServerName + "/events/stream?stream_id=slow-1")
	if err != nil || dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("F6G-01 failed: duplicate stream_id must return 409, got %v %v", dupResp, err)
	}
	_ = dupResp.Body.Close()

	// Wait until slow-1 hits high-water (>=80 B) and pauses after sending id:2 (accounted BEFORE Flush!).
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
	before, _, snapOK := srvRef.streams.StreamSnapshot("slow-1")
	if !snapOK || before < 80 {
		t.Fatalf("F6G-01 snapshot %d ok=%t", before, snapOK)
	}
	host := ready.ServerName
	for _, body := range []string{
		`{"stream_id":"slow-1"}`,
		`{"stream_id":"slow-1","acked_bytes":0}`,
		`{"stream_id":"slow-1","acked_bytes":-1}`,
		`{"stream_id":"slow-1","acked_bytes":1.5}`,
		`{"stream_id":"slow-1","acked_bytes":"10"}`,
		`{"stream_id":"slow-1","acked_bytes":1}{}`,
		`{"stream_id":"missing","acked_bytes":1}`,
		`{"stream_id":"slow-1","acked_bytes":` + jsonInt(before+1) + `}`,
	} {
		code, _ := postDesktopAck(t, mkClient(), host, body)
		if code != http.StatusBadRequest {
			t.Fatalf("F6G-01 bad ack %s status %d", body, code)
		}
	}
	if got, _, _ := srvRef.streams.StreamSnapshot("slow-1"); got != before {
		t.Fatalf("F6G-01 bad ack moved window %d -> %d", before, got)
	}
	code, ackBody := postDesktopAck(t, mkClient(), host, `{"stream_id":"slow-1","acked_bytes":40}`)
	if code != http.StatusOK || ackBody["ok"] != true || ackBody["stream_id"] != "slow-1" || ackBody["paused"] != true || ackBody["acked_bytes"] != float64(40) {
		t.Fatalf("F6G-01 partial ack %#v %d", ackBody, code)
	}
	if got, _, _ := srvRef.streams.StreamSnapshot("slow-1"); got != before-40 {
		t.Fatalf("F6G-01 partial delta %d -> %d", before, got)
	}
	rest := before - 40
	code, ackBody = postDesktopAck(t, mkClient(), host, `{"stream_id":"slow-1","acked_bytes":`+jsonInt(rest)+`}`)
	if code != http.StatusOK || ackBody["ok"] != true || ackBody["stream_id"] != "slow-1" || ackBody["paused"] != false || ackBody["acked_bytes"] != float64(rest) {
		t.Fatalf("F6G-01 low water %#v %d", ackBody, code)
	}
	// Independent oneshot stream reads real history only (Last-Event-ID: 3 -> id:4).
	reqFast, _ := http.NewRequest(http.MethodGet, "https://"+ready.ServerName+"/events/stream?stream_id=fast-2&oneshot=1", nil)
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
	// Publish a brand-new post-connect event (id:5) and verify slow-1 receives it after consumer ACKs!
	srvRef.streams.Publish("live", `{"step":4,"msg":"post-connect-live-event"}`)
	scanner := bufio.NewScanner(respSSE.Body)
	sawLive := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			if inf, _, ok := srvRef.streams.StreamSnapshot("slow-1"); ok && inf > 0 {
				ackResp, aerr := mkClient().Post("https://"+ready.ServerName+"/api/v1/flow/ack", "application/json",
					strings.NewReader(`{"stream_id":"slow-1","acked_bytes":`+jsonInt(inf)+`}`))
				if aerr != nil || ackResp.StatusCode != http.StatusOK {
					t.Fatalf("F6G-01 ack failed: resp=%v err=%v", ackResp, aerr)
				}
				var liveAck map[string]any
				if json.NewDecoder(ackResp.Body).Decode(&liveAck) != nil || liveAck["ok"] != true || liveAck["stream_id"] != "slow-1" || liveAck["acked_bytes"] != float64(inf) {
					t.Fatalf("F6G-01 live ack %#v", liveAck)
				}
				if _, isBool := liveAck["paused"].(bool); !isBool {
					t.Fatalf("F6G-01 live ack paused %#v", liveAck["paused"])
				}
				_ = ackResp.Body.Close()
			}
		}
		if strings.Contains(line, "post-connect-live-event") {
			sawLive = true
			cancelLive()
			break
		}
	}
	_ = respSSE.Body.Close()
	if !sawLive {
		t.Fatal("F6G-01 failed: live post-connect Publish was not delivered to open SSE stream")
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

	// F6G-05: Fixed-action production dispatch POST /api/v1/subprocess/probe + resolver parity +
	// symlink-escape rejection + 413 oversized payload + streaming 64 KiB cap + bounded timeout reap!
	callAction := func(action string) (*http.Response, map[string]any) {
		payload, _ := json.Marshal(map[string]any{"action": action})
		r, perr := mkClient().Post("https://"+ready.ServerName+"/api/v1/subprocess/probe", "application/json", bytes.NewReader(payload))
		if perr != nil {
			t.Fatalf("probe(%q) transport error: %v", action, perr)
		}
		defer r.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r, out
	}
	rBare, outBare := callAction("probe_bare")
	rAbs, outAbs := callAction("probe_abs")
	if rBare.StatusCode != http.StatusOK || rAbs.StatusCode != http.StatusOK ||
		outBare["first_line"] != "APPROVED" || outAbs["first_line"] != "APPROVED" ||
		outBare["resolved"] != outAbs["resolved"] {
		t.Fatalf("F6G-05 bare vs abs parity failed: bare=(%d,%v) abs=(%d,%v)", rBare.StatusCode, outBare, rAbs.StatusCode, outAbs)
	}
	if r, _ := callAction("probe_escape"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("F6G-05 bare symlink escape outside approved dir must return 403, got %d", r.StatusCode)
	}
	if r, _ := callAction("unlisted_action"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("F6G-05 unknown action must return 403, got %d", r.StatusCode)
	}
	bigResp, err := mkClient().Post("https://"+ready.ServerName+"/api/v1/subprocess/probe", "application/json",
		strings.NewReader(`{"action":"`+strings.Repeat("a", 4200)+`"}`))
	if err != nil || bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("F6G-05 >4096B payload must return 413, got %v err=%v", bigResp, err)
	}
	_ = bigResp.Body.Close()
	if r, out := callAction("probe_noisy"); r.StatusCode != http.StatusOK || out["truncated"] != true {
		t.Fatalf("F6G-05 streaming cap must set truncated=true: status=%d out=%v", r.StatusCode, out)
	}
	t0 := time.Now()
	if r, _ := callAction("probe_slow"); r.StatusCode != http.StatusGatewayTimeout || time.Since(t0) > 2*time.Second {
		t.Fatalf("F6G-05 slow probe must timeout with 504 within 2s: status=%d elapsed=%v", r.StatusCode, time.Since(t0))
	}
	// Verify resolver rejects unapproved abs & both '/' and '\' separators, and child env is sanitized.
	safePath := envValue(srvRef.childEnv, "PATH")
	if _, err := ResolveDesktopSubprocessBinary(decoyDir+"/tt-probe-tool", safePath); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("F6G-05 unapproved abs must fail ErrPermission, got %v", err)
	}
	for _, bad := range []string{"sub/tt-probe-tool", `sub\tt-probe-tool`, "../tt-probe-tool"} {
		if _, err := ResolveDesktopSubprocessBinary(bad, safePath); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("F6G-05 separator %q must fail ErrPermission, got %v", bad, err)
		}
	}
	_, envOut, _, envErr := srvRef.runDesktopSubprocess(context.Background(), desktopProbeSpec{Name: "env", Timeout: 2 * time.Second})
	if envErr != nil || !strings.Contains(envOut, "NO_PROXY="+desktopNoProxyValue) || strings.Contains(envOut, "ELECTRON_") {
		t.Fatalf("F6G-05 child env violation: out=%q err=%v", envOut, envErr)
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
		o.DrainTimeout = 250 * time.Millisecond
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
		if elapsed := time.Since(start); elapsed > 350*time.Millisecond {
			t.Fatalf("F6G-02 drain exceeded shared 250ms deadline: %v", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("F6G-02 failed: blocking audit/stuck request hung shutdown")
	}
}

func postDesktopAck(t *testing.T, client *http.Client, host, body string) (int, map[string]any) {
	t.Helper()
	resp, err := client.Post("https://"+host+"/api/v1/flow/ack", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&got)
	return resp.StatusCode, got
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
	if !strings.Contains(joined, "NO_PROXY="+desktopNoProxyValue) || !strings.Contains(joined, "no_proxy="+desktopNoProxyValue) || !strings.Contains(joined, desktopManagedLoopbackKey+"=1") {
		t.Fatalf("missing managed loopback marker in %s", joined)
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
