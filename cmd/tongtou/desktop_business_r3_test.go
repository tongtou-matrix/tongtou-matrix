//go:build !windows

package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDesktopWorktreeRawParentAndAbsoluteStateOverlap(t *testing.T) {
	base, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp(base, ".tongtou-r3-home-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	root, err := os.MkdirTemp(base, ".tongtou-r3-cwd-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	t.Setenv("HOME", home)
	t.Chdir(root)
	proj := filepath.Join(root, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "state-child"), 0o700); err != nil {
		t.Fatal(err)
	}
	srv := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", testStateDir(t), filepath.Join(root, "..", "outside")); err == nil {
		t.Fatal("raw parent segment was accepted")
	}
	if _, err := canonicalDesktopWorktree(root + "/sub/../../etc"); err == nil {
		t.Fatal("raw dotdot segment was canonicalized")
	}
	if err := srv.bindDesktopBusiness("en", testStateDir(t), `~\proj`); err == nil {
		t.Fatal("tilde prefix was accepted")
	}

	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", "state-child", ""); err != nil {
		t.Fatal(err)
	}
	if srv.app.worktree != "" || srv.app.studio.getWorkspace() != "" {
		t.Fatalf("relative state auto-bound %q %q", srv.app.worktree, srv.app.studio.getWorkspace())
	}
	if !filepath.IsAbs(srv.app.studio.stateDir) || !withinDir(srv.app.studio.stateDir, root) {
		t.Fatalf("state landing %q", srv.app.studio.stateDir)
	}
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", "state-child", root); err == nil {
		t.Fatal("explicit worktree contained the relative state dir")
	}

	outer := filepath.Join(root, "outer")
	nested := filepath.Join(outer, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outer, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", outer, ""); err != nil {
		t.Fatal(err)
	}
	if srv.app.worktree != "" || srv.app.studio.getWorkspace() != "" {
		t.Fatalf("state parent auto-bound %q", srv.app.worktree)
	}
	if !filepath.IsAbs(srv.app.studio.stateDir) {
		t.Fatalf("reverse state %q", srv.app.studio.stateDir)
	}
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", outer, nested); err == nil {
		t.Fatal("worktree inside state dir was accepted")
	}

	t.Chdir(root)
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", "", proj); err != nil {
		t.Fatal(err)
	}
	projReal := realTemp(t, proj)
	if srv.app.worktree != projReal || srv.app.studio.getWorkspace() != projReal {
		t.Fatalf("bound %q studio %q", srv.app.worktree, srv.app.studio.getWorkspace())
	}
	landing := srv.app.studio.stateDir
	if !filepath.IsAbs(landing) || withinDir(projReal, landing) || withinDir(landing, projReal) {
		t.Fatalf("default state %q overlaps %q", landing, projReal)
	}
	stateParent := filepath.Dir(landing)
	t.Chdir(stateParent)
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", landing, ""); err != nil {
		t.Fatal(err)
	}
	if srv.app.worktree != "" || srv.app.studio.getWorkspace() != "" {
		t.Fatalf("default state parent auto-bound %q", srv.app.worktree)
	}
	if srv.app.studio.stateDir != landing {
		t.Fatalf("default landing %q want %q", srv.app.studio.stateDir, landing)
	}
	if err := srv.bindDesktopBusiness("en", landing, stateParent); err == nil {
		t.Fatal("explicit worktree contained the default state dir")
	}
}

func TestDesktopReadyKeyStaysLocalUntilRefresh(t *testing.T) {
	var cliHits, httpHits atomic.Int32
	oldExec, oldHTTP := bladeExecStatus, newQuotaHTTPClient
	t.Cleanup(func() {
		bladeExecStatus = oldExec
		newQuotaHTTPClient = oldHTTP
	})
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
		cliHits.Add(1)
		return "", 0, nil
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"balance_infos":[{"currency":"CNY","total_balance":"1.25"}]}`)
	}))
	t.Cleanup(upstream.Close)
	newQuotaHTTPClient = func(string, string) (*http.Client, error) {
		httpHits.Add(1)
		return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			clone := req.Clone(req.Context())
			clone.URL.Scheme = "http"
			clone.URL.Host = strings.TrimPrefix(upstream.URL, "http://")
			clone.URL.Path = "/"
			clone.RequestURI = ""
			return http.DefaultTransport.RoundTrip(clone)
		})}, nil
	}
	var srv *desktopCoreServer
	ready, mkClient, _, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = testStateDir(t)
		o.DrainTimeout = 3 * time.Second
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	if err := srv.app.studio.setKey("deepseek", "sk-test-ready-key", "", false); err != nil {
		t.Fatal(err)
	}
	base := "https://" + ready.ServerName
	client := mkClient()
	defer func() {
		client.CloseIdleConnections()
		closeStdin()
		select {
		case err := <-doneCh:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("ready-key drain")
		}
	}()
	for _, path := range []string{"/api/v1/models", "/api/v1/quotas"} {
		resp, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %d %s", path, resp.StatusCode, body)
		}
		if path == "/api/v1/models" && !bytes.Contains(body, []byte(`"route":"api:deepseek"`)) {
			t.Fatalf("models %s", body)
		}
	}
	if cliHits.Load() != 0 || httpHits.Load() != 0 {
		t.Fatalf("quiet calls cli %d http %d", cliHits.Load(), httpHits.Load())
	}
	req, err := http.NewRequest(http.MethodGet, base+"/api/v1/quotas?refresh_balance=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Tongtou-User-Initiated", "1")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || httpHits.Load() != 1 || cliHits.Load() != 0 {
		t.Fatalf("refresh %d http %d cli %d %s", resp.StatusCode, httpHits.Load(), cliHits.Load(), body)
	}
}

func TestDesktopEOFCancelsTaskAndSSE(t *testing.T) {
	var srv *desktopCoreServer
	ready, mkClient, _, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.BindBusiness = true
		o.Locale = "zh-CN"
		o.StateDir = testStateDir(t)
		o.DrainTimeout = 3 * time.Second
		o.OnServerReady = func(s *desktopCoreServer) { srv = s }
	})
	client := mkClient()
	events, err := client.Get("https://" + ready.ServerName + "/api/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, 0, 256)
	buf := make([]byte, 64)
	for !bytes.Contains(frame, []byte("\n\n")) {
		n, rerr := events.Body.Read(buf)
		frame = append(frame, buf[:n]...)
		if rerr != nil {
			t.Fatalf("sse %q %v", frame, rerr)
		}
		if len(frame) > 1<<20 {
			t.Fatal("sse frame did not close")
		}
	}
	if !bytes.Contains(frame, []byte("data:")) {
		t.Fatalf("sse %q", frame)
	}
	idCtx := context.WithValue(context.Background(), webIdentityKey{}, webIdentity{
		session: srv.desktopSession, page: srv.desktopPage, life: srv.shutdownCtx, desktop: true,
	})
	runCtx, cancelRun := context.WithCancel(idCtx)
	saw := make(chan struct{})
	var execCtx context.Context
	execCtx = srv.app.controls.register(runCtx, managedProcess{ID: "seat-r3", RunID: "run-r3", Role: "lead", State: "running", ExitCode: -1}, func() {
		cancelRun()
		close(saw)
	})
	probe, entered, finished, perr := observeNextRead(events.Body, 80*time.Millisecond)
	if !entered || finished {
		t.Fatalf("sse read was not blocked in flight: entered=%v finished=%v err=%v", entered, finished, perr)
	}
	dl := time.Now().Add(3 * time.Second)
	closeStdin()
	select {
	case <-saw:
	case <-time.After(time.Until(dl)):
		t.Fatal("task missed the shared deadline")
	}
	if e := currentExecution(execCtx); e != nil {
		e.hub.mu.Lock()
		e.finishLocked()
		e.hub.mu.Unlock()
	}
	if runCtx.Err() == nil {
		t.Fatal("task context was still live at cancel")
	}
	select {
	case res := <-probe.done:
		if res.err != nil && res.err != io.EOF {
			t.Fatalf("client read %v", res.err)
		}
		if res.err == nil {
			eofCh := make(chan error, 1)
			go func() {
				scratch := make([]byte, 256)
				for {
					_, rerr := probe.Read(scratch)
					if rerr != nil {
						eofCh <- rerr
						return
					}
				}
			}()
			select {
			case rerr := <-eofCh:
				if rerr != io.EOF {
					t.Fatalf("client read %v", rerr)
				}
			case <-time.After(time.Until(dl)):
				t.Fatal("client missed the shared deadline")
			}
		}
	case <-time.After(time.Until(dl)):
		t.Fatal("client missed the shared deadline")
	}
	_ = events.Body.Close()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Until(dl)):
		t.Fatal("core missed the shared deadline")
	}
	client.CloseIdleConnections()
}

type sseReadResult struct {
	n   int
	err error
}

type sseReadProbe struct {
	body    io.Reader
	entered chan struct{}
	done    chan sseReadResult
}

func (p *sseReadProbe) Read(buf []byte) (int, error) {
	select {
	case <-p.entered:
	default:
		close(p.entered)
	}
	return p.body.Read(buf)
}

func observeNextRead(body io.Reader, wait time.Duration) (probe *sseReadProbe, entered bool, finished bool, err error) {
	probe = &sseReadProbe{body: body, entered: make(chan struct{}), done: make(chan sseReadResult, 1)}
	go func() {
		buf := make([]byte, 256)
		n, rerr := probe.Read(buf)
		probe.done <- sseReadResult{n: n, err: rerr}
	}()
	select {
	case <-probe.entered:
		entered = true
	case <-time.After(wait):
		return probe, false, false, nil
	}
	select {
	case res := <-probe.done:
		return probe, true, true, res.err
	case <-time.After(wait):
		return probe, true, false, nil
	}
}

type dataThenBlockReader struct {
	payload []byte
	rest    io.Reader
	used    bool
}

func (r *dataThenBlockReader) Read(buf []byte) (int, error) {
	if !r.used {
		r.used = true
		return copy(buf, r.payload), nil
	}
	return r.rest.Read(buf)
}

func TestDesktopSSEProbeCatchesEarlyEndAndNeverEnding(t *testing.T) {
	_, entered, finished, err := observeNextRead(bytes.NewReader(nil), 80*time.Millisecond)
	if !entered || !finished {
		t.Fatalf("early end was not caught: entered=%v finished=%v err=%v", entered, finished, err)
	}
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	_, entered, finished, err = observeNextRead(reader, 40*time.Millisecond)
	if !entered || finished {
		t.Fatalf("never-ending stream was not caught: entered=%v finished=%v err=%v", entered, finished, err)
	}
	rest, blockWriter := io.Pipe()
	t.Cleanup(func() { _ = blockWriter.Close() })
	_, entered, finished, err = observeNextRead(&dataThenBlockReader{payload: []byte("data:\n\n"), rest: rest}, 80*time.Millisecond)
	if !entered || !finished || err != nil {
		t.Fatalf("data then block was still in flight: entered=%v finished=%v err=%v", entered, finished, err)
	}
}

func TestDesktopExplicitStateOverlapBeforeCreate(t *testing.T) {
	base, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(base, ".tongtou-r4-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	home, err := os.MkdirTemp(base, ".tongtou-r4-home-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	proj := filepath.Join(root, "proj")
	if err := os.Mkdir(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(proj, "state")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	srv := newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", empty, proj); err == nil {
		t.Fatal("explicit worktree overlapping an existing state dir was accepted")
	}
	entries, err := os.ReadDir(empty)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("state dir was written before rejection: %d", len(entries))
	}
	missing := filepath.Join(proj, "absent-state")
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", missing, proj); err == nil {
		t.Fatal("explicit worktree overlapping a missing state dir was accepted")
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("rejected state dir was created: %v", err)
	}
	real := filepath.Join(proj, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state-ok")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := proj + "/sub/../real"
	if filepath.Clean(raw) != real {
		t.Fatalf("raw counterexample %q cleaned to %q", raw, filepath.Clean(raw))
	}
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", state, raw); err == nil {
		t.Fatal("raw worktree parent segment was accepted")
	}
	entries, err = os.ReadDir(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("raw worktree wrote state files: %d", len(entries))
	}
	srv = newDesktopCoreServer(strings.Repeat("5a", 32), os.Environ(), nil, io.Discard, 80, 30)
	if err := srv.bindDesktopBusiness("en", state, real); err != nil {
		t.Fatal(err)
	}
	if srv.app.worktree == "" {
		t.Fatal("clean worktree was not bound")
	}
}
