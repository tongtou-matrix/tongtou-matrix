package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLeadPeerPromptStaysPureSystemOnly(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.listenAddr = "127.0.0.1:17788"
	byRoute := map[string]studioModel{}
	for _, m := range app.studio.models() {
		byRoute[m.Route] = m
	}

	for _, tc := range []struct {
		locale string
		route  string
		wantIn string
	}{
		{"zh-CN", "cli:agy", "peer "},
		{"en", "cli:agy", "peer "},
		{"zh-CN", "api:deepseek", "tongtou_peer"},
		{"en", "api:deepseek", "tongtou_peer"},
	} {
		rec := httptest.NewRecorder()
		sse := &sseWriter{w: rec, flush: rec}
		in := streamRequest{
			Seats:     []streamSeatReq{{Role: "lead", Route: tc.route}},
			PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "sim:offline"}, {Role: "deputy_b", Route: "sim:offline"}},
		}
		sess := app.maybeOpenLeadPeerBridge(context.Background(), sse, "th-pure01", "run-pure01", tc.locale, "", in, byRoute, nil)
		if sess == nil {
			t.Fatalf("expected peerBridgeSession for %s/%s", tc.locale, tc.route)
		}
		sess.callerOwnsWriteLock = true
		origPrompt := "你现在使用的是什么模型？"
		spec := seatExecSpec{
			Role: "lead", Route: tc.route, Permission: "workspace",
			System: "Base system prompt", Prompt: origPrompt,
		}
		sess.augmentLeadSpec(app.listenAddr, &spec)
		app.closeLeadPeerBridge(sess)

		if spec.Prompt != origPrompt {
			t.Fatalf("%s/%s mutated spec.Prompt: got %q, want pure %q", tc.locale, tc.route, spec.Prompt, origPrompt)
		}
		if strings.Contains(spec.Prompt, "[在席队友:") || strings.Contains(spec.Prompt, "[Active teammates:") {
			t.Fatalf("%s/%s prepended forbidden banner onto spec.Prompt: %q", tc.locale, tc.route, spec.Prompt)
		}
		if !strings.Contains(spec.MeshLine, tc.wantIn) || strings.Contains(spec.System, tc.wantIn) {
			t.Fatalf("%s/%s invalid MeshLine %q: %q", tc.locale, tc.route, tc.wantIn, spec.MeshLine)
		}

		// Cold turns include system context; resumed turns retain only the permission marker, current capability line and user text.
		cold := buildCLIFullPrompt(spec)
		if !strings.Contains(cold, tc.wantIn) || !strings.Contains(cold, origPrompt) {
			t.Fatalf("cold CLI prompt missing system or user text: %q", cold)
		}
		warmSpec := spec
		warmSpec.SessionID = "sess-warm-123456"
		for _, permission := range []struct{ mode, marker string }{
			{"workspace", "[Workspace Writable] "},
			{"read-only", "[Read-Only Turn] "},
			{"read_only", "[Read-Only Turn] "},
			{"", "[Read-Only Turn] "},
		} {
			warmSpec.Permission = permission.mode
			warm := buildCLIFullPrompt(warmSpec)
			if want := strings.TrimSpace(permission.marker) + "\n" + spec.MeshLine + "\n[User Message]\n" + origPrompt; warm != want {
				t.Fatalf("warm CLI resume must preserve permission without replaying system context: got %q, want %q", warm, want)
			}
		}
		if strings.HasPrefix(tc.route, "api:") {
			stripped := stripNativeToolHint(spec.System)
			if stripped != "Base system prompt" {
				t.Fatalf("stripNativeToolHint(%q) = %q, want base system prompt", tc.locale, stripped)
			}
		}
	}
}

// buildFakeCatBinary compiles a tiny stdin-to-stdout helper instead of symlinking
// /bin/cat directly, because multicall coreutils (e.g. Ubuntu 26.04 uutils or
// BusyBox) reject unknown argv[0] names such as "codex" or "claude".
func buildFakeCatBinary(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join(dir, "fakecat.go")
	bin := filepath.Join(dir, "fakecat")
	const code = "package main\n\nimport (\n\t\"io\"\n\t\"os\"\n)\n\nfunc main() { _, _ = io.Copy(os.Stdout, os.Stdin) }\n"
	if err := os.WriteFile(src, []byte(code), 0600); err != nil {
		t.Fatalf("write fakecat source: %v", err)
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fakecat helper: %v (%s)", err, out)
	}
	return bin
}

func TestRealTmuxSingleSession3PaneVerifyAndSend(t *testing.T) {
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux binary not installed")
	}
	t.Setenv("TMUX", "")
	tmuxTmp, err := os.MkdirTemp("/tmp", "tt-tmux-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", tmuxTmp)
	t.Cleanup(func() {
		_ = exec.Command(tmuxBin, "kill-server").Run()
		_ = os.RemoveAll(tmuxTmp)
	})

	stateDir := testStateDir(t)
	workDir := t.TempDir()
	sid := "tongtou-real-tmux-01"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")

	// Create CLI-named symlinks to a tiny cat helper wrapped to print an idle ready prompt before exec.
	binDir := t.TempDir()
	fakeCat := buildFakeCatBinary(t, binDir)
	fakeCmd := func(name string) string {
		p := filepath.Join(binDir, name)
		if err := os.Symlink(fakeCat, p); err != nil {
			t.Fatalf("symlink %s: %v", name, err)
		}
		return "/bin/sh -c " + shellSingleQuote("printf '"+name+" ready\\n> '; exec "+shellSingleQuote(p))
	}
	// Create a real single-session 3-pane tmux layout mirroring launchTmuxTrio.
	p0Raw, err := exec.Command(tmuxBin, "new-session", "-d", "-x", "400", "-y", "80", "-P", "-F", "#{pane_id}", "-s", sid, "-c", workDir, fakeCmd("agy")).CombinedOutput()
	if err != nil {
		t.Fatalf("tmux new-session failed: %v (%s)", err, p0Raw)
	}
	p0 := strings.TrimSpace(string(p0Raw))
	p1Raw, err := exec.Command(tmuxBin, "split-window", "-h", "-l", "48%", "-P", "-F", "#{pane_id}", "-t", p0, "-c", workDir, fakeCmd("grok")).CombinedOutput()
	if err != nil {
		t.Fatalf("tmux split-window p1 failed: %v (%s)", err, p1Raw)
	}
	p1 := strings.TrimSpace(string(p1Raw))
	p2Raw, err := exec.Command(tmuxBin, "split-window", "-v", "-l", "50%", "-P", "-F", "#{pane_id}", "-t", p1, "-c", workDir, fakeCmd("codex")).CombinedOutput()
	if err != nil {
		t.Fatalf("tmux split-window p2 failed: %v (%s)", err, p2Raw)
	}
	p2 := strings.TrimSpace(string(p2Raw))

	waitPaneReady := func(paneID, marker string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			out, _ := exec.Command(tmuxBin, "capture-pane", "-p", "-J", "-t", paneID).Output()
			if strings.Contains(string(out), marker) {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("pane %s did not render %q", paneID, marker)
	}
	waitPaneReady(p0, "agy ready")
	waitPaneReady(p1, "grok ready")
	waitPaneReady(p2, "codex ready")

	plan := trioPlan{
		Session: sid, Backend: "tmux", Worktree: workDir,
		TmuxInstalled: true, TmuxPath: tmuxBin, IndependenceGrade: "cross_vendor_independent",
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "deputy_b", CLI: "codex", Provider: "openai"},
		},
	}
	subMap := map[string]string{"lead": p0, "deputy_a": p1, "deputy_b": p2}
	configureTmuxTrioLayout(tmuxBin, plan, [3]string{p0, p1, p2})
	if err := saveTrioManifestWithState(stateDir, plan, subMap); err != nil {
		t.Fatalf("saveTrioManifestWithState failed: %v", err)
	}

	// Verify border status & mouse options were configured cleanly.
	borderOut, err := exec.Command(tmuxBin, "show-options", "-v", "-t", sid, "pane-border-status").Output()
	if err != nil || strings.TrimSpace(string(borderOut)) != "bottom" {
		t.Fatalf("expected pane-border-status=bottom, got %q err=%v", strings.TrimSpace(string(borderOut)), err)
	}

	// Verify live liveness check passes for pane IDs (%0, %1, %2).
	if err := runTrioVerifyLiveWithState(stateDir, sid, true); err != nil {
		t.Fatalf("runTrioVerifyLiveWithState failed on real 3-pane tmux layout: %v", err)
	}

	// Verify controlled --send delivers literal text to deputy_a (p1) and deputy_b (p2).
	if err := runTrioControlledSend(stateDir, "", "deputy_a", "audit-alpha-check", nil); err != nil {
		t.Fatalf("controlled send to deputy_a (%s) failed: %v", p1, err)
	}
	if err := runTrioControlledSend(stateDir, "", "deputy_b", "audit-beta-check", nil); err != nil {
		t.Fatalf("controlled send to deputy_b (%s) failed: %v", p2, err)
	}
	waitCapture := func(paneID, want string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			out, _ := exec.Command(tmuxBin, "capture-pane", "-p", "-J", "-t", paneID).Output()
			if strings.Contains(string(out), want) {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		out, _ := exec.Command(tmuxBin, "capture-pane", "-p", "-J", "-t", paneID).Output()
		t.Fatalf("pane %s did not receive %q; captured: %q", paneID, want, string(out))
	}
	waitCapture(p1, "audit-alpha-check")
	waitCapture(p2, "audit-beta-check")

	// Foreign pane with mismatched @tongtou_session watermark MUST be rejected fail-closed.
	pForeignRaw, err := exec.Command(tmuxBin, "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "foreign-sess", "-c", workDir, "cat").CombinedOutput()
	if err != nil {
		t.Fatalf("foreign tmux session failed: %v (%s)", err, pForeignRaw)
	}
	pForeign := strings.TrimSpace(string(pForeignRaw))
	_ = exec.Command(tmuxBin, "set-option", "-p", "-t", pForeign, "@tongtou_session", "foreign-sess").Run()
	_ = exec.Command(tmuxBin, "set-option", "-p", "-t", pForeign, "@tongtou_role", "deputy_a").Run()

	tamperedMap := map[string]string{"lead": p0, "deputy_a": pForeign, "deputy_b": p2}
	if err := saveTrioManifestWithState(stateDir, plan, tamperedMap); err != nil {
		t.Fatalf("save tampered manifest failed: %v", err)
	}
	if err := runTrioControlledSend(stateDir, "", "deputy_a", "must-not-deliver", nil); err == nil || !strings.Contains(err.Error(), "ERR_TMUX_WATERMARK_MISMATCH") {
		t.Fatalf("expected ERR_TMUX_WATERMARK_MISMATCH for foreign pane %s, got %v", pForeign, err)
	}
}

func TestPeerTimeoutSetsErrorAndLiveProgressTraceReplacesBusBanner(t *testing.T) {
	// 1. formatTerminalToolStep must never emit ugly "Bus -> teammates" for pure peer CLI calls.
	step := formatTerminalToolStep("/tmp/ws", "run_command", map[string]any{
		"CommandLine": `'/usr/local/bin/tongtou' peer "hello teammates"`,
	})
	if step != "" || strings.Contains(step, "Bus -> teammates") {
		t.Fatalf("expected pure peer CLI step to be suppressed in favor of live coordination trace, got %q", step)
	}

	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.listenAddr = "127.0.0.1:17788"
	byRoute := map[string]studioModel{}
	for _, m := range app.studio.models() {
		byRoute[m.Route] = m
	}

	// 2. Normal peer dispatch emits clean bilingual ⇄ / ✓ live progress lines with zero "Bus -> teammates".
	recOK := httptest.NewRecorder()
	sseOK := &sseWriter{w: recOK, flush: recOK}
	inOK := streamRequest{
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:agy"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "sim:offline"}, {Role: "deputy_b", Route: "sim:offline"}},
	}
	sessOK := app.maybeOpenLeadPeerBridge(context.Background(), sseOK, "th-trace01", "run-trace01", "zh-CN", "", inOK, byRoute, nil)
	var traceMu sync.Mutex
	var traceBuf strings.Builder
	sessOK.setCallerTrace("run-trace01:s0:lead", func(chunk string) {
		traceMu.Lock()
		traceBuf.WriteString(chunk)
		traceMu.Unlock()
	})
	repliesOK, codeOK, derrOK := sessOK.dispatchPeers(context.Background(), "all", "并行核查")
	app.closeLeadPeerBridge(sessOK)
	if derrOK != nil || codeOK != http.StatusOK || len(repliesOK) != 2 {
		t.Fatalf("dispatchPeers ok test failed: code=%d err=%v replies=%+v", codeOK, derrOK, repliesOK)
	}
	traceText := traceBuf.String()
	sseText := recOK.Body.String()
	if !strings.Contains(traceText, "⇄ 协同总线") || !strings.Contains(traceText, "✓ 审席 A 已回执") || !strings.Contains(traceText, "✓ 审席 B 已回执") {
		t.Fatalf("missing live coordination trace lines: %q", traceText)
	}
	if strings.Contains(traceText, "Bus -> teammates") || strings.Contains(sseText, "Bus -> teammates") {
		t.Fatalf("found forbidden legacy 'Bus -> teammates' in trace=%q sse=%q", traceText, sseText)
	}

	// 3. Peer timeout must report status="error" + clear timeout error (NOT silent "stopped").
	origTimeout := peerDispatchTimeout
	peerDispatchTimeout = 80 * time.Millisecond
	defer func() { peerDispatchTimeout = origTimeout }()

	app.execSeatHook = func(ctx context.Context, _ seatExecSpec, _ deltaFunc) error {
		<-ctx.Done()
		return ctx.Err()
	}
	recTO := httptest.NewRecorder()
	sseTO := &sseWriter{w: recTO, flush: recTO}
	inTO := streamRequest{
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:agy"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "sim:offline"}},
	}
	sessTO := app.maybeOpenLeadPeerBridge(context.Background(), sseTO, "th-to01", "run-to01", "zh-CN", "", inTO, byRoute, nil)
	traceBuf.Reset()
	sessTO.setCallerTrace("run-to01:s0:lead", func(chunk string) {
		traceMu.Lock()
		traceBuf.WriteString(chunk)
		traceMu.Unlock()
	})
	repliesTO, _, derrTO := sessTO.dispatchPeers(context.Background(), "deputy_a", "slow task")
	app.closeLeadPeerBridge(sessTO)
	if derrTO != nil || len(repliesTO) != 1 {
		t.Fatalf("timeout dispatch failed unexpectedly: err=%v replies=%+v", derrTO, repliesTO)
	}
	if repliesTO[0].Status != "error" || !strings.Contains(repliesTO[0].Error, "超时") {
		t.Fatalf("expected status=error with explicit timeout message, got %+v", repliesTO[0])
	}
	if !strings.Contains(recTO.Body.String(), `"status":"error"`) || !strings.Contains(recTO.Body.String(), "超时") {
		t.Fatalf("expected seat_done SSE to carry error status & timeout message, got %s", recTO.Body.String())
	}
	if !strings.Contains(traceBuf.String(), "⚠ 审席 A 响应超时") {
		t.Fatalf("expected caller trace to report peer timeout warning, got %q", traceBuf.String())
	}

	// 4. Caller reqCtx drop while baseCtx is alive & user did NOT click Stop also reports error (not silent stopped).
	peerDispatchTimeout = 5 * time.Second
	reqCtx, cancelReq := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancelReq()
	}()
	recDrop := httptest.NewRecorder()
	sseDrop := &sseWriter{w: recDrop, flush: recDrop}
	sessDrop := app.maybeOpenLeadPeerBridge(context.Background(), sseDrop, "th-drop01", "run-drop01", "en", "", inTO, byRoute, nil)
	repliesDrop, _, derrDrop := sessDrop.dispatchPeers(reqCtx, "deputy_a", "dropped caller")
	app.closeLeadPeerBridge(sessDrop)
	if derrDrop != nil || len(repliesDrop) != 1 || repliesDrop[0].Status != "error" || !strings.Contains(repliesDrop[0].Error, "timed out") {
		t.Fatalf("expected dropped reqCtx to report timeout error, got err=%v replies=%+v", derrDrop, repliesDrop)
	}

	// 5. Explicit user Stop (cancelSeatExec) still cleanly reports status="stopped" with empty Error.
	startedCh := make(chan struct{}, 1)
	app.execSeatHook = func(ctx context.Context, _ seatExecSpec, _ deltaFunc) error {
		select {
		case startedCh <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	}
	recStop := httptest.NewRecorder()
	sseStop := &sseWriter{w: recStop, flush: recStop}
	sessStop := app.maybeOpenLeadPeerBridge(context.Background(), sseStop, "th-stop01", "run-stop01", "en", "", inTO, byRoute, nil)
	go func() {
		<-startedCh
		app.studio.cancelSeatExec("run-stop01", "deputy_a", "run-stop01:d0:deputy_a")
	}()
	repliesStop, _, derrStop := sessStop.dispatchPeers(context.Background(), "deputy_a", "user stopped")
	app.closeLeadPeerBridge(sessStop)
	if derrStop != nil || len(repliesStop) != 1 || repliesStop[0].Status != "stopped" || repliesStop[0].Error != "" {
		t.Fatalf("expected explicit user Stop to report status=stopped with empty Error, got err=%v replies=%+v", derrStop, repliesStop)
	}
}
