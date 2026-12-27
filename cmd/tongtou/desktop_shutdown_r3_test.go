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
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

func TestDesktopShutdownConcurrentCallersShareResult(t *testing.T) {
	var srv *desktopCoreServer
	_, _, _, closeStdin, done := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = testStateDir(t)
		o.DrainTimeout = 250 * time.Millisecond
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	stuck, stop := context.WithCancel(context.Background())
	var execCtx context.Context
	t.Cleanup(func() { finishDesktopExec(execCtx) })
	execCtx = srv.app.controls.register(stuck, managedProcess{ID: "both", State: "running", ExitCode: -1}, stop)
	start := time.Now()
	first := make(chan error, 1)
	go func() {
		first <- srv.shutdownBusiness(time.Now().Add(250 * time.Millisecond))
	}()
	time.Sleep(30 * time.Millisecond)
	closeStdin()
	var coreErr error
	select {
	case coreErr = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("eof drain did not finish")
	}
	second := <-first
	if time.Since(start) < 200*time.Millisecond {
		t.Fatalf("concurrent drain returned early after %s", time.Since(start))
	}
	if !errors.Is(second, errDesktopBusinessUnconfirmed) || !errors.Is(coreErr, errDesktopBusinessUnconfirmed) {
		t.Fatalf("close %v eof %v", second, coreErr)
	}
	select {
	case <-stuck.Done():
	default:
		t.Fatal("concurrent drain skipped cancellation")
	}
	if e := currentExecution(execCtx); e != nil {
		e.hub.mu.Lock()
		e.finishLocked()
		e.hub.mu.Unlock()
	}
}

func TestDesktopParentCancelUsesShortDrainBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var srv *desktopCoreServer
	_, _, _, closeStdin, done := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.Parent = ctx
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = testStateDir(t)
		o.DrainTimeout = 200 * time.Millisecond
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	stuck, stop := context.WithCancel(context.Background())
	var execCtx context.Context
	t.Cleanup(func() { finishDesktopExec(execCtx) })
	execCtx = srv.app.controls.register(stuck, managedProcess{ID: "parent", State: "running", ExitCode: -1}, stop)
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, errDesktopBusinessUnconfirmed) {
			t.Fatalf("parent cancel %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("parent cancel waited for the 3s fallback")
	}
	if time.Since(start) > 900*time.Millisecond {
		t.Fatalf("parent cancel wall %s", time.Since(start))
	}
	select {
	case <-stuck.Done():
	default:
		t.Fatal("parent cancel did not cancel the slow task")
	}
	if e := currentExecution(execCtx); e != nil {
		e.hub.mu.Lock()
		e.finishLocked()
		e.hub.mu.Unlock()
	}
	closeStdin()
}

func TestDesktopServeErrorDoesNotEmptyWait(t *testing.T) {
	core := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := core.bindDesktopBusiness("zh-CN", testStateDir(t), ""); err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{}
	ch := make(chan error)
	dl := time.Now().Add(time.Second)
	start := time.Now()
	err := finishDesktopCoreDrain(core, httpSrv, ch, errors.New("serve exploded"), true, dl)
	if time.Since(start) > 300*time.Millisecond {
		t.Fatalf("serve error empty-waited %s", time.Since(start))
	}
	if err == nil || !strings.Contains(err.Error(), "serve exploded") {
		t.Fatalf("serve error dropped: %v", err)
	}
}

func TestDesktopExitIgnoresLateEOF(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var srv *desktopCoreServer
	_, _, _, closeStdin, done := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.Parent = ctx
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = testStateDir(t)
		o.DrainTimeout = time.Second
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("parent cancel did not exit")
	}
	if srv.currentState() != CoreStateExit {
		t.Fatalf("state %s", srv.currentState())
	}
	srv.setState(CoreStateDraining)
	closeStdin()
	time.Sleep(80 * time.Millisecond)
	if srv.currentState() != CoreStateExit {
		t.Fatalf("late eof rolled state back to %s", srv.currentState())
	}
}

func TestDesktopReadyFailureKeepsBusinessError(t *testing.T) {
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
	var execCtx context.Context
	t.Cleanup(func() { finishDesktopExec(execCtx) })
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
			DrainTimeout:   200 * time.Millisecond,
			OnServerReady: func(s *desktopCoreServer) {
				srv = s
				stuck, stop := context.WithCancel(context.Background())
				execCtx = s.app.controls.register(stuck, managedProcess{ID: "ready", State: "running", ExitCode: -1}, stop)
			},
		})
	}()
	raw, _ := json.Marshal(ipc.DesktopInitFrame{
		ProtoVer: ipc.DesktopProtoV1, ClientPubKeyPEM: pubPEM,
		BootstrapToken: strings.Repeat("5a", 32), ParentPID: os.Getpid(),
	})
	if _, err := stdinW.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	select {
	case err := <-done:
		if !errors.Is(err, errDesktopBusinessUnconfirmed) || !strings.Contains(err.Error(), "ready write failed") {
			t.Fatalf("ready failure %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ready failure waited too long")
	}
	if time.Since(start) > 900*time.Millisecond {
		t.Fatalf("ready failure wall %s", time.Since(start))
	}
	if srv == nil || !srv.businessStopped() || srv.currentState() == CoreStateCoreStopped {
		t.Fatalf("ready failure state stopped=%v state=%s", srv != nil && srv.businessStopped(), func() DesktopCoreState {
			if srv == nil {
				return ""
			}
			return srv.currentState()
		}())
	}
}

func finishDesktopExec(execCtx context.Context) {
	if e := currentExecution(execCtx); e != nil {
		e.hub.mu.Lock()
		e.finishLocked()
		e.hub.mu.Unlock()
	}
}

func TestDesktopCloseSharesShortEOFBudget(t *testing.T) {
	var srv *desktopCoreServer
	var execCtx context.Context
	t.Cleanup(func() { finishDesktopExec(execCtx) })
	_, _, _, closeStdin, done := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = testStateDir(t)
		o.DrainTimeout = 200 * time.Millisecond
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	stuck, stop := context.WithCancel(context.Background())
	execCtx = srv.app.controls.register(stuck, managedProcess{ID: "close", State: "running", ExitCode: -1}, stop)
	start := time.Now()
	go func() { srv.Close() }()
	time.Sleep(20 * time.Millisecond)
	closeStdin()
	select {
	case err := <-done:
		if !errors.Is(err, errDesktopBusinessUnconfirmed) {
			t.Fatalf("close/eof %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("close and eof used a longer budget")
	}
	if time.Since(start) >= 420*time.Millisecond {
		t.Fatalf("close/eof wall %s", time.Since(start))
	}
}

func TestDesktopCloseDeadlineBoundsLaterEOFAndSlowHTTP(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	var srv *desktopCoreServer
	ready, mkClient, _, closeStdin, done := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = testStateDir(t)
		o.DrainTimeout = 200 * time.Millisecond
		o.OnServerReady = func(s *desktopCoreServer) {
			srv = s
			s.extraMux = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/stuck" {
					return false
				}
				close(entered)
				<-release
				w.WriteHeader(http.StatusOK)
				return true
			}
		}
	})
	go func() { _, _ = mkClient().Get("https://" + ready.ServerName + "/api/v1/stuck") }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("slow http did not enter")
	}
	start := time.Now()
	go func() { srv.Close() }()
	time.Sleep(100 * time.Millisecond)
	closeStdin()
	select {
	case err := <-done:
		elapsed := time.Since(start)
		if !errors.Is(err, ErrDesktopDrainForcedClose) {
			t.Fatalf("slow http drain %v", err)
		}
		if elapsed >= 420*time.Millisecond {
			t.Fatalf("stacked budgets %s", elapsed)
		}
		if elapsed >= 250*time.Millisecond {
			t.Fatalf("restarted deadline %s", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("close, eof, and slow http did not finish")
	}
}

func TestDesktopLaterShutdownHonorsShorterDeadline(t *testing.T) {
	core := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := core.bindDesktopBusiness("zh-CN", testStateDir(t), ""); err != nil {
		t.Fatal(err)
	}
	stuck, stop := context.WithCancel(context.Background())
	execCtx := core.app.controls.register(stuck, managedProcess{ID: "later", State: "running", ExitCode: -1}, stop)
	t.Cleanup(func() { finishDesktopExec(execCtx) })
	first := make(chan error, 1)
	go func() { first <- core.shutdownBusiness(time.Now().Add(2 * time.Second)) }()
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	err := core.shutdownBusiness(time.Now().Add(80 * time.Millisecond))
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("later caller waited %s", time.Since(start))
	}
	if !errors.Is(err, errDesktopBusinessUnconfirmed) {
		t.Fatalf("later caller %v", err)
	}
	finishDesktopExec(execCtx)
	select {
	case <-first:
	case <-time.After(3 * time.Second):
		t.Fatal("first drain did not finish")
	}
}

func TestReadServeErrKeepsBufferedError(t *testing.T) {
	ch := make(chan error, 1)
	ch <- errors.New("serve exploded")
	err, ok := readServeErr(ch, time.Now().Add(-time.Second))
	if !ok || err == nil || !strings.Contains(err.Error(), "serve exploded") {
		t.Fatalf("buffered serve error dropped: %v ok=%v", err, ok)
	}
}

func TestReadServeErrExpiredEmptyIsUnconfirmed(t *testing.T) {
	ch := make(chan error)
	err, ok := readServeErr(ch, time.Now().Add(-time.Second))
	if ok || !errors.Is(err, errDesktopBusinessUnconfirmed) {
		t.Fatalf("empty serve channel %v ok=%v", err, ok)
	}
}

func TestSharedDrainDeadlineReusesEarlierMark(t *testing.T) {
	core := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	past := time.Now().Add(-time.Second)
	if got := core.recordDrainDeadline(past); !got.Equal(past) {
		t.Fatalf("first deadline %s", got)
	}
	if got := core.recordDrainDeadline(time.Now().Add(time.Hour)); !got.Equal(past) {
		t.Fatalf("later deadline replaced the first: %s", got)
	}
	if got := core.sharedDrainDeadline(time.Hour); !got.Equal(past) {
		t.Fatalf("shared deadline %s", got)
	}
	fresh := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	start := time.Now()
	got := fresh.sharedDrainDeadline(50 * time.Millisecond)
	if got.Before(start) || got.After(start.Add(200*time.Millisecond)) {
		t.Fatalf("fresh deadline %s", got)
	}
}
