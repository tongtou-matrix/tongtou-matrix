package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
	webassets "github.com/tongtou-matrix/tongtou-matrix/web"
)

const desktopCoreUsage = `usage:
  tongtou desktop-core [--socket-path PATH] [--worktree DIR] [--state-dir DIR] [--locale zh-CN|en]
Run the Contract L desktop-core sidecar over local UDS/Pipe + TLS 1.3 mTLS (zero TCP listeners).
`

type desktopCoreServer struct {
	mu          sync.Mutex
	state       DesktopCoreState
	tokenGuard  *ipc.BootstrapTokenGuard
	flowWindow  *protocol.FlowWindow
	auditLog    []string
	sseSeq      atomic.Uint64
	staticFiles http.Handler
	onAudit     func(string)
}

func newDesktopCoreServer(bootstrapToken string, onAudit func(string)) *desktopCoreServer {
	return &desktopCoreServer{
		state:       CoreStateRunning,
		tokenGuard:  ipc.NewBootstrapTokenGuard(bootstrapToken, true),
		flowWindow:  protocol.NewDesktopFlowWindow(),
		staticFiles: http.FileServer(http.FS(webassets.Assets)),
		onAudit:     onAudit,
	}
}

func (s *desktopCoreServer) recordAudit(entry string) {
	s.mu.Lock()
	if len(s.auditLog) < 256 {
		s.auditLog = append(s.auditLog, entry)
	}
	cb := s.onAudit
	s.mu.Unlock()
	if cb != nil {
		cb(entry)
	}
}

func (s *desktopCoreServer) setState(st DesktopCoreState) {
	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
}

func (s *desktopCoreServer) currentState() DesktopCoreState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// isAllowedDesktopPath enforces §4.4 app:// path prefix allowlist (static assets + /api/* + /events/*).
func isAllowedDesktopPath(p string) bool {
	if p == "/" || p == "/index.html" || p == "/favicon.ico" {
		return true
	}
	if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/events/") {
		return true
	}
	if strings.HasPrefix(p, "/assets/") || strings.HasPrefix(p, "/css/") || strings.HasPrefix(p, "/js/") {
		return true
	}
	return false
}

func (s *desktopCoreServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Require verified TLS 1.3 mTLS client certificate on every request.
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		s.recordAudit("reject_missing_mtls:" + r.URL.Path)
		http.Error(w, "mtls client certificate required", http.StatusUnauthorized)
		return
	}
	if !isAllowedDesktopPath(r.URL.Path) {
		s.recordAudit("reject_disallowed_path:" + r.URL.Path)
		http.Error(w, "desktop path not in allowlist", http.StatusForbidden)
		return
	}
	if s.currentState() != CoreStateRunning {
		http.Error(w, "desktop-core draining", http.StatusServiceUnavailable)
		return
	}
	switch r.URL.Path {
	case "/api/v1/health":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		inflight, paused, hi, lo := s.flowWindow.Snapshot()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":          true,
			"state":       s.currentState(),
			"proto_ver":   ipc.DesktopProtoV1,
			"tls_version": r.TLS.Version,
			"peer_cn":     r.TLS.PeerCertificates[0].Subject.CommonName,
			"flow_high":   hi,
			"flow_low":    lo,
			"inflight":    inflight,
			"paused":      paused,
			"sp08_mode":   "KEEP_STANDARD_HTTP11_PLUS_SSE_OVER_MTLS",
		})
	case "/api/v1/bootstrap/verify":
		// Contract L already consumed the bootstrap token at init; any replay returns 401 -> 423 on 6th attempt (T-O1-06).
		var req struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
		err := s.tokenGuard.VerifyAndConsume(req.Token)
		if errors.Is(err, ipc.ErrBootstrapLocked) {
			s.recordAudit("bootstrap_token_locked")
			http.Error(w, err.Error(), http.StatusLocked)
			return
		}
		if err != nil {
			s.recordAudit("bootstrap_token_replay_rejected")
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	case "/api/v1/echo":
		// Bounded <= 2 MiB UTF-8 roundtrip endpoint used by SP-02 / EG-18b formal verification.
		body, err := io.ReadAll(io.LimitReader(r.Body, (2<<20)+1))
		if err != nil || len(body) > (2<<20) {
			http.Error(w, "payload exceeds 2 MiB limit", http.StatusRequestEntityTooLarge)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	case "/events/stream":
		s.handleSSEStream(w, r)
	default:
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/events/") {
			http.NotFound(w, r)
			return
		}
		s.staticFiles.ServeHTTP(w, r)
	}
}

func (s *desktopCoreServer) handleSSEStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	startID := 0
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			startID = v
		}
	}
	count := 4
	if raw := strings.TrimSpace(r.URL.Query().Get("count")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 64 {
			count = v
		}
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	for i := 1; i <= count; i++ {
		select {
		case <-r.Context().Done():
			return
		default:
		}
		evID := startID + i
		s.sseSeq.Store(uint64(evID))
		frame := fmt.Sprintf("id: %d\nevent: status\ndata: {\"seq\":%d,\"state\":\"%s\"}\n\n", evID, evID, s.currentState())
		s.flowWindow.RecordSent(int64(len(frame)))
		if _, err := io.WriteString(w, frame); err != nil {
			return
		}
		flusher.Flush()
		_, _ = s.flowWindow.RecordAck(int64(len(frame)))
	}
}

type desktopCoreRuntimeOpts struct {
	SocketPath     string
	Stdin          io.Reader
	Stdout         io.Writer
	Stderr         io.Writer
	ExpectedParent int
	InitTimeout    time.Duration
	DrainTimeout   time.Duration
}

func runDesktopCore(args []string) error {
	if isHelpArg(args) {
		fmt.Fprint(os.Stdout, desktopCoreUsage)
		return nil
	}
	fs := flag.NewFlagSet("desktop-core", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	socketPath := fs.String("socket-path", "", "optional short UDS socket path or dir (<=100 UTF-8 bytes)")
	_ = fs.String("worktree", "", "workspace directory")
	_ = fs.String("state-dir", "", "private state directory")
	_ = fs.String("locale", "zh-CN", "UI locale")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(desktopCoreUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runDesktopCoreWithIO(ctx, desktopCoreRuntimeOpts{
		SocketPath:     strings.TrimSpace(*socketPath),
		Stdin:          os.Stdin,
		Stdout:         os.Stdout,
		Stderr:         os.Stderr,
		ExpectedParent: os.Getppid(),
		InitTimeout:    5 * time.Second,
		DrainTimeout:   DesktopDrainTimeout,
	})
}

func runDesktopCoreWithIO(ctx context.Context, opts desktopCoreRuntimeOpts) error {
	if opts.Stdin == nil {
		opts.Stdin = os.Stdin
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.InitTimeout <= 0 {
		opts.InitTimeout = 5 * time.Second
	}
	if opts.DrainTimeout <= 0 {
		opts.DrainTimeout = DesktopDrainTimeout
	}

	br := bufio.NewReader(opts.Stdin)
	type initRes struct {
		frame ipc.DesktopInitFrame
		err   error
	}
	initCh := make(chan initRes, 1)
	go func() {
		f, err := ipc.ReadDesktopInitFrame(br, opts.ExpectedParent)
		initCh <- initRes{frame: f, err: err}
	}()

	var initFrame ipc.DesktopInitFrame
	select {
	case r := <-initCh:
		if r.err != nil {
			return r.err
		}
		initFrame = r.frame
	case <-time.After(opts.InitTimeout):
		return errors.New("desktop-core: Contract L init frame timed out")
	case <-ctx.Done():
		return ctx.Err()
	}

	// T-O1-05: Go reads and caches authoritative OS UID/SID + StartTime for parent_pid itself!
	parentIdent, err := ipc.ReadProcessIdentity(initFrame.ParentPID)
	if err != nil {
		return fmt.Errorf("desktop-core: failed to read authoritative parent OS identity: %w", err)
	}
	caBundle, err := ipc.NewMemoryCABundle(initFrame.ClientPubKeyPEM, ipc.DefaultDesktopCertTTL)
	if err != nil {
		return fmt.Errorf("desktop-core: memory CA init failed: %w", err)
	}
	tr, err := ipc.ListenDesktopTransport(opts.SocketPath)
	if err != nil {
		return err
	}
	defer tr.Cleanup()

	coreSrv := newDesktopCoreServer(initFrame.BootstrapToken, func(msg string) {
		fmt.Fprintf(opts.Stderr, "desktop-core audit: %s\n", msg)
	})
	tlsLn := ipc.NewPeerCheckedTLSListener(tr.Listener, caBundle.ServerTLSConfig, parentIdent, func(reason string, _ ipc.PeerIdentity, perr error) {
		coreSrv.recordAudit(fmt.Sprintf("peer_rejected: %s (%v)", reason, perr))
	})
	httpSrv := &http.Server{
		Handler:           coreSrv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	serveErrCh := make(chan error, 1)
	go func() {
		if serr := httpSrv.Serve(tlsLn); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			serveErrCh <- serr
			return
		}
		serveErrCh <- nil
	}()

	readyFrame := ipc.DesktopReadyFrame{
		Status:                "READY",
		ProtoVer:              ipc.DesktopProtoV1,
		Transport:             tr.Transport,
		Endpoint:              tr.Endpoint,
		ServerName:            ipc.DesktopServerName,
		RootCACertPEM:         caBundle.RootCACertPEM,
		RootCASPKISHA256:      caBundle.RootCASPKISHA256,
		ServerCertPEM:         caBundle.ServerCertPEM,
		ServerCertFingerprint: caBundle.ServerCertFingerprint,
		SignedClientCertPEM:   caBundle.SignedClientCertPEM,
	}
	if err := ipc.WriteDesktopReadyFrame(opts.Stdout, readyFrame); err != nil {
		_ = httpSrv.Close()
		return err
	}

	drainCtx, triggerDrain := context.WithCancel(ctx)
	defer triggerDrain()
	WatchContractLLifeline(drainCtx, br, func(reason string) {
		coreSrv.setState(CoreStateDraining)
		coreSrv.recordAudit("lifeline_drain:" + reason)
		triggerDrain()
	})

	select {
	case <-drainCtx.Done():
		coreSrv.setState(CoreStateDraining)
		shutCtx, shutCancel := context.WithTimeout(context.Background(), opts.DrainTimeout)
		defer shutCancel()
		_ = httpSrv.Shutdown(shutCtx)
		coreSrv.setState(CoreStateCoreStopped)
		<-serveErrCh
		coreSrv.setState(CoreStateExit)
		return nil
	case serr := <-serveErrCh:
		coreSrv.setState(CoreStateExit)
		return serr
	}
}
