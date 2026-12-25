package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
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

var (
	// ErrDesktopDrainForcedClose signals graceful shutdown exceeded the 3s EOF budget and forced close (F6G-02).
	ErrDesktopDrainForcedClose = errors.New("desktop-core: graceful drain timed out; forced listener/connection close")
)

type desktopCoreServer struct {
	mu             sync.Mutex
	state          DesktopCoreState
	tokenGuard     *ipc.BootstrapTokenGuard
	streams        *desktopStreamHub
	childEnv       []string
	probeAllowlist map[string]desktopProbeSpec
	auditCh        chan string
	auditLog       []string
	staticFiles    http.Handler
	extraMux       func(http.ResponseWriter, *http.Request) bool
	app            *webApp
	business       http.Handler
	shutdownCtx    context.Context
	shutdownCancel context.CancelFunc
	desktopSession [32]byte
	desktopPage    [32]byte
}

func newDesktopCoreServer(bootstrapToken string, baseEnv []string, extraPathDirs []string, auditWriter io.Writer, highWater, lowWater int64) *desktopCoreServer {
	s := &desktopCoreServer{
		state:      CoreStateRunning,
		tokenGuard: ipc.NewBootstrapTokenGuard(bootstrapToken, true),
		streams:    newDesktopStreamHub(highWater, lowWater),
		childEnv:   SanitizeDesktopChildEnv(baseEnv, extraPathDirs),
		probeAllowlist: map[string]desktopProbeSpec{
			"git_version": {Timeout: 3 * time.Second},
		},
		auditCh:     make(chan string, 128),
		staticFiles: http.FileServer(http.FS(webassets.Assets)),
	}
	s.streams.Publish("status", `{"state":"Running"}`)
	if auditWriter != nil {
		// F6G-02: Asynchronous bounded audit writer NEVER blocks stdin-EOF shutdown!
		go func() {
			for msg := range s.auditCh {
				_, _ = fmt.Fprintf(auditWriter, "desktop-core audit: %s\n", msg)
			}
		}()
	}
	return s
}

func (s *desktopCoreServer) recordAudit(entry string) {
	s.mu.Lock()
	if len(s.auditLog) < 256 {
		s.auditLog = append(s.auditLog, entry)
	}
	s.mu.Unlock()
	select {
	case s.auditCh <- entry:
	default:
		// Non-blocking drop when audit sink is stalled (prevents shutdown hang).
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
	if s.extraMux != nil && s.extraMux(w, r) {
		return
	}
	if !desktopContractPath(r.URL.Path) && s.serveDesktopBusiness(w, r) {
		return
	}
	switch r.URL.Path {
	case "/api/v1/health":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":             true,
			"state":          s.currentState(),
			"proto_ver":      ipc.DesktopProtoV1,
			"tls_version":    r.TLS.Version,
			"peer_cn":        r.TLS.PeerCertificates[0].Subject.CommonName,
			"flow_high":      s.streams.highWater,
			"flow_low":       s.streams.lowWater,
			"active_streams": s.streams.ActiveStreamCount(),
			"sp08_mode":      "KEEP_STANDARD_HTTP11_PLUS_SSE_OVER_MTLS",
		})
	case "/api/v1/bootstrap/verify":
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
	case "/api/v1/flow/ack":
		s.handleFlowAck(w, r)
	case "/api/v1/subprocess/which":
		bin := strings.TrimSpace(r.URL.Query().Get("name"))
		cmd, err := s.buildDesktopSubprocessCommand(r.Context(), bin)
		if err != nil {
			code := http.StatusNotFound
			if errors.Is(err, os.ErrPermission) {
				code = http.StatusForbidden
			}
			http.Error(w, err.Error(), code)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "resolved": cmd.Path})
	case "/api/v1/subprocess/probe":
		// Fixed-action read-only production subprocess dispatch over mTLS+PeerCheck (F6G-05).
		// Rejects oversized request bodies BEFORE JSON decoding and never accepts caller args/paths.
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		raw, rerr := io.ReadAll(io.LimitReader(r.Body, 4097))
		if rerr != nil {
			http.Error(w, "failed to read probe payload", http.StatusBadRequest)
			return
		}
		if len(raw) > 4096 {
			http.Error(w, "probe payload exceeds 4096 bytes", http.StatusRequestEntityTooLarge)
			return
		}
		var req struct {
			Action string `json:"action"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			http.Error(w, "invalid probe payload", http.StatusBadRequest)
			return
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			http.Error(w, "trailing json data", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		spec, ok := s.probeAllowlist[strings.TrimSpace(req.Action)]
		s.mu.Unlock()
		if !ok {
			http.Error(w, "unknown probe action", http.StatusForbidden)
			return
		}
		if strings.TrimSpace(req.Action) == "git_version" {
			s.serveGitVersionProbe(w, r, spec.Timeout)
			return
		}
		resolved, stdout, truncated, err := s.runDesktopSubprocess(r.Context(), spec)
		if err != nil {
			code := http.StatusBadGateway
			switch {
			case errors.Is(err, os.ErrPermission):
				code = http.StatusForbidden
			case errors.Is(err, os.ErrNotExist):
				code = http.StatusNotFound
			case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
				code = http.StatusGatewayTimeout
			}
			http.Error(w, err.Error(), code)
			return
		}
		firstLine := strings.TrimSpace(strings.SplitN(stdout, "\n", 2)[0])
		if len(firstLine) > 256 {
			firstLine = firstLine[:256]
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":         true,
			"action":     req.Action,
			"resolved":   resolved,
			"first_line": firstLine,
			"truncated":  truncated,
		})
	case "/api/v1/echo":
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

type desktopCoreRuntimeOpts struct {
	SocketPath      string
	Stdin           io.Reader
	Stdout          io.Writer
	Stderr          io.Writer
	BaseEnv         []string
	TrustedPathDirs []string
	ExpectedParent  int
	InitTimeout     time.Duration
	DrainTimeout    time.Duration
	FlowHighWater   int64
	FlowLowWater    int64
	OnServerReady   func(*desktopCoreServer)
	BindBusiness    bool
	Locale          string
	StateDir        string
	Worktree        string
}

func runDesktopCore(args []string) error {
	if isHelpArg(args) {
		fmt.Fprint(os.Stdout, desktopCoreUsage)
		return nil
	}
	fs := flag.NewFlagSet("desktop-core", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	socketPath := fs.String("socket-path", "", "optional short UDS socket path or dir (<=100 UTF-8 bytes)")
	worktree := fs.String("worktree", "", "workspace directory")
	stateDir := fs.String("state-dir", "", "private state directory")
	locale := fs.String("locale", "zh-CN", "UI locale")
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
		BaseEnv:        os.Environ(),
		ExpectedParent: os.Getppid(),
		InitTimeout:    5 * time.Second,
		DrainTimeout:   DesktopDrainTimeout,
		FlowHighWater:  protocol.DesktopFlowHighWaterBytes,
		FlowLowWater:   protocol.DesktopFlowLowWaterBytes,
		BindBusiness:   true,
		Locale:         *locale,
		StateDir:       strings.TrimSpace(*stateDir),
		Worktree:       strings.TrimSpace(*worktree),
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
	if opts.BaseEnv == nil {
		opts.BaseEnv = os.Environ()
	}
	if opts.InitTimeout <= 0 {
		opts.InitTimeout = 5 * time.Second
	}
	if opts.DrainTimeout <= 0 {
		opts.DrainTimeout = DesktopDrainTimeout
	}
	if opts.BindBusiness {
		if opts.Locale != "" && opts.Locale != "en" && opts.Locale != "zh-CN" {
			return errors.New("locale must be en or zh-CN")
		}
		if err := rejectDesktopWorktree(opts.Worktree); err != nil {
			return err
		}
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

	coreSrv := newDesktopCoreServer(initFrame.BootstrapToken, opts.BaseEnv, opts.TrustedPathDirs, opts.Stderr, opts.FlowHighWater, opts.FlowLowWater)
	if opts.BindBusiness {
		if err := coreSrv.bindDesktopBusiness(opts.Locale, opts.StateDir, opts.Worktree); err != nil {
			return err
		}
	}
	if opts.OnServerReady != nil {
		opts.OnServerReady(coreSrv)
	}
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

	// F6G-02: Capture exact EOF deadline FIRST, non-blocking audit, shared single DrainTimeout budget!
	var deadlineMu sync.Mutex
	var drainDeadline time.Time
	drainCtx, triggerDrain := context.WithCancel(ctx)
	defer triggerDrain()
	WatchContractLLifeline(drainCtx, br, func(reason string) {
		deadlineMu.Lock()
		if drainDeadline.IsZero() {
			drainDeadline = time.Now().Add(opts.DrainTimeout)
		}
		deadlineMu.Unlock()
		coreSrv.setState(CoreStateDraining)
		coreSrv.recordAudit("lifeline_drain:" + reason)
		triggerDrain()
	})

	select {
	case <-drainCtx.Done():
		deadlineMu.Lock()
		dl := drainDeadline
		deadlineMu.Unlock()
		if dl.IsZero() {
			dl = time.Now().Add(opts.DrainTimeout)
		}
		coreSrv.setState(CoreStateDraining)
		coreSrv.Close()
		coreSrv.streams.CloseAllStreams()
		// F6G-02: Reserve force-close headroom inside the SAME shared deadline (never exceed dl!).
		rem := time.Until(dl)
		gracefulEnd := dl
		if rem > 40*time.Millisecond {
			gracefulEnd = dl.Add(-30 * time.Millisecond)
		}
		shutCtx, shutCancel := context.WithDeadline(context.Background(), gracefulEnd)
		shutErr := httpSrv.Shutdown(shutCtx)
		shutCancel()
		if shutErr != nil {
			_ = httpSrv.Close()
			coreSrv.recordAudit("drain_forced_close:" + shutErr.Error())
			if waitRem := time.Until(dl); waitRem > 0 {
				t := time.NewTimer(waitRem)
				select {
				case <-serveErrCh:
					t.Stop()
				case <-t.C:
				}
			}
			coreSrv.setState(CoreStateExit)
			return fmt.Errorf("%w: %v", ErrDesktopDrainForcedClose, shutErr)
		}
		if waitRem := time.Until(dl); waitRem > 0 {
			t := time.NewTimer(waitRem)
			select {
			case <-serveErrCh:
				t.Stop()
			case <-t.C:
			}
		}
		coreSrv.setState(CoreStateCoreStopped)
		coreSrv.setState(CoreStateExit)
		return nil
	case serr := <-serveErrCh:
		coreSrv.setState(CoreStateExit)
		return serr
	}
}
