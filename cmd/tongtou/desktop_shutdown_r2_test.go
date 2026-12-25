//go:build !windows

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

func TestDesktopShutdownParentCancelSlowTaskAndReady(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, _, _, closeStdin, done := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.Parent = ctx
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = testStateDir(t)
		o.DrainTimeout = 2 * time.Second
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("parent cancel did not finish inside the drain budget")
	}
	closeStdin()

	var srv *desktopCoreServer
	_, _, _, closeSlow, slowDone := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = testStateDir(t)
		o.DrainTimeout = 300 * time.Millisecond
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	stuck, stop := context.WithCancel(context.Background())
	execCtx := srv.app.controls.register(stuck, managedProcess{ID: "slow", State: "running", ExitCode: -1}, stop)
	start := time.Now()
	closeSlow()
	select {
	case err := <-slowDone:
		if !errors.Is(err, errDesktopBusinessUnconfirmed) {
			t.Fatalf("slow drain %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slow drain exceeded the shared deadline")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("slow drain wall %s", time.Since(start))
	}
	select {
	case <-stuck.Done():
	default:
		t.Fatal("slow task was not cancelled")
	}
	if e := currentExecution(execCtx); e != nil {
		e.hub.mu.Lock()
		e.finishLocked()
		e.hub.mu.Unlock()
	}

	rec := httptest.NewRecorder()
	life, lifeCancel := context.WithCancel(context.Background())
	stream := &sessionStream{ResponseWriter: rec, flusher: rec, ctx: context.Background(), life: life}
	lifeCancel()
	if _, err := stream.Write([]byte("late")); err == nil {
		t.Fatal("cancelled session stream accepted a late frame")
	}
}

type readyFailWriter struct{}

func (readyFailWriter) Write([]byte) (int, error) { return 0, errors.New("ready write failed") }

func TestDesktopReadyWriteFailureShutsBusiness(t *testing.T) {
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(edPub)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdinR.Close()
		_ = stdinW.Close()
	})
	var srv *desktopCoreServer
	done := make(chan error, 1)
	go func() {
		done <- runDesktopCoreWithIO(context.Background(), desktopCoreRuntimeOpts{
			Stdin:          stdinR,
			Stdout:         readyFailWriter{},
			Stderr:         io.Discard,
			ExpectedParent: os.Getpid(),
			BindBusiness:   true,
			Locale:         "zh-CN",
			StateDir:       testStateDir(t),
			OnServerReady:  func(s *desktopCoreServer) { srv = s },
		})
	}()
	raw, _ := json.Marshal(ipc.DesktopInitFrame{
		ProtoVer: ipc.DesktopProtoV1, ClientPubKeyPEM: pubPEM,
		BootstrapToken: strings.Repeat("5a", 32), ParentPID: os.Getpid(),
	})
	if _, err := stdinW.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("ready failure returned success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ready failure did not return")
	}
	if srv == nil || !srv.businessStopped() || srv.shutdownCtx == nil || srv.shutdownCtx.Err() == nil {
		t.Fatal("ready failure skipped business shutdown")
	}
}

func TestDesktopSSERouteUsesSessionStream(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil)
	rec := httptest.NewRecorder()
	life, cancel := context.WithCancel(context.Background())
	defer cancel()
	wrapped := sessionStream{ResponseWriter: rec, flusher: rec, ctx: req.Context(), life: life}
	cancel()
	if _, err := wrapped.Write([]byte("event: late\n\n")); err == nil {
		t.Fatal("sse wrapper wrote after cancellation")
	}
}
