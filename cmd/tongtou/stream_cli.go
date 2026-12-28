package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func runStreamCLI(ctx context.Context, name string, spec seatExecSpec, emit deltaFunc) error {
	// A diagnostic or empty stdout after launch cannot prove non-dispatch.
	// A fresh session requires a new explicit command from the caller.
	return runStreamCLIOnce(ctx, name, spec, emit)
}

var cliSessionIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{5,127}$`)

func hasPeerBridgeEnv(extra []string) bool {
	for _, kv := range extra {
		if strings.HasPrefix(kv, "TONGTOU_PEER_CAP=") {
			return true
		}
	}
	return false
}

func buildCLIInvocationArgs(name string, spec seatExecSpec, promptFile, resumeID, model, effort string) ([]string, bool) {
	var args []string
	jsonMode := true
	writable := spec.Permission == "workspace"
	switch name {
	case "agy":
		args = []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands", "--settings", agySettingsJSON(writable)}
		if writable {
			args = append(args, "--mode", "accept-edits")
		} else {
			args = append(args, "--sandbox")
		}
		if resumeID != "" {
			args = append(args, "-r", resumeID)
		}
		resolved := resolveAGYModelSlug(model, effort)
		if resolved != "" {
			args = append(args, "--model", resolved)
		}
		if effort != "" && !agySlugHasEffort(resolved) {
			args = append(args, "--effort", effort)
		}
	case "grok":
		args = []string{"-p"}
		if promptFile != "" {
			args = []string{"--prompt-file", promptFile}
		}
		args = append(args, "--output-format", "streaming-json")
		if spec.Role != "lead" {
			args = append(args, "--no-subagents")
		}
		if writable {
			args = append(args, "--permission-mode", "acceptEdits")
		} else {
			args = append(args,
				"--permission-mode", "dontAsk",
				"--disallowed-tools", "search_replace,write,run_terminal_command",
				"--allow", "Read", "--allow", "Grep", "--allow", "Glob", "--allow", "LS",
			)
		}
		if resumeID != "" {
			args = append(args, "-r", resumeID)
		}
		if model != "" {
			args = append(args, "-m", model)
		}
		if effort == "low" || effort == "medium" || effort == "high" || effort == "xhigh" {
			args = append(args, "--reasoning-effort", effort)
		}
		if spec.WorkDir != "" {
			args = append(args, "--cwd", spec.WorkDir)
		}
	case "claude":
		args = []string{"-p", "--input-format", "text", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--disable-slash-commands", "--autocompact", "auto"}
		if writable {
			args = append(args, "--permission-mode", "acceptEdits")
		} else {
			args = append(args,
				"--permission-mode", "dontAsk",
				"--allowedTools", "Read,Grep,Glob,LS",
				"--disallowedTools", "Bash,Edit,Write,MultiEdit,NotebookEdit",
			)
		}
		if resumeID != "" {
			args = append(args, "--resume", resumeID)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
	case "codex":
		sandbox := "read-only"
		if writable {
			sandbox = "workspace-write"
		}
		commonCfg := []string{"-c", `approval_policy="never"`, "-c", `shell_environment_policy.inherit="all"`}
		if writable {
			commonCfg = append(commonCfg, "-c", `sandbox_workspace_write.network_access=true`)
		}
		if resumeID != "" {
			args = append([]string{"exec", "resume", "--skip-git-repo-check", "--json", "-c", `sandbox_mode="` + sandbox + `"`}, commonCfg...)
		} else {
			args = append([]string{"exec", "--skip-git-repo-check", "--color", "never", "--sandbox", sandbox, "--json"}, commonCfg...)
		}
		if model != "" {
			args = append(args, "-m", model)
		}
		if effort == "low" || effort == "medium" || effort == "high" || effort == "xhigh" {
			args = append(args, "-c", `model_reasoning_effort="`+effort+`"`)
		}
		args = append(args, adapter.PureCollabArgs(spec.collabCLI(name), spec.PureCollab)...)
		if resumeID != "" {
			args = append(args, "--", resumeID, "-")
		} else {
			args = append(args, "--", "-")
		}
	case "gemini", "qwen":
		jsonMode = false
		if name == "qwen" {
			args = []string{"--input-format", "text"}
		}
		if model != "" {
			args = append(args, "-m", model)
		}
	}
	if name != "codex" {
		args = append(args, adapter.PureCollabArgs(spec.collabCLI(name), spec.PureCollab)...)
	}
	return args, jsonMode
}

func validateClaudeExecEnv(label, workDir string, execEnv, extraEnv []string) error {
	for _, entry := range execEnv {
		key, value, _ := strings.Cut(entry, "=")
		if unsafeClaudeOverride(key, value) || (strings.EqualFold(key, "CLAUDE_CONFIG_DIR") && strings.TrimSpace(value) != "") {
			return evidenceGapErr(label + " execution environment override")
		}
	}
	for _, entry := range extraEnv {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "HOME") || strings.EqualFold(key, "CLAUDE_CONFIG_DIR") {
			return evidenceGapErr(label + " environment override")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return evidenceGapErr(label + " user home unresolvable")
	}
	if status := claudeSettingsStatus(home); status == "unapproved_relay" || status == "unverified" {
		return evidenceGapErr(label + " user settings override")
	}
	if status := claudeSettingsStatus(workDir); status == "unapproved_relay" || status == "unverified" {
		return evidenceGapErr(label + " worktree settings override")
	}
	return nil
}

func runStreamCLIOnce(ctx context.Context, name string, spec seatExecSpec, emit deltaFunc) (result error) {
	allowed := map[string]bool{"agy": true, "grok": true, "codex": true, "claude": true, "gemini": true, "qwen": true, "kimi": true}
	if !allowed[name] {
		return errors.New("unsupported CLI seat")
	}
	if spec.Permission == "workspace" && strings.TrimSpace(spec.WorkDir) == "" {
		return errors.New("workspace write mode requires a bound project directory")
	}
	if spec.Permission != "workspace" && noReadOnlyCLI(name) {
		return readOnlyCLIRefusal(name)
	}
	discovery := adapter.DiscoverCLI(name, spec.WorkDir)
	cli, err := discovery.Executable()
	if err != nil {
		return fmt.Errorf("%s CLI not installed or untrusted", name)
	}
	if e := currentExecution(ctx); e != nil {
		e.replyInstallation = projectInstallation(discovery).InstallationID
		e.replyDir = spec.WorkDir
	}
	execEnv := filteredCLIEnv(name, spec.ExtraEnv...)
	if name == "claude" {
		if err := validateClaudeExecEnv("claude", spec.WorkDir, execEnv, spec.ExtraEnv); err != nil {
			return err
		}
		verified := refreshClaudeStatus(withTreeSeat(ctx, spec), spec.WorkDir)
		if err := requireSubscription(name, verified); err != nil {
			return err
		}
		if spec.OnSubscriptionVerified != nil {
			spec.OnSubscriptionVerified(verified)
		}
	}
	if name == "agy" && (spec.Route == "cli:agy-claude" || isClaudeModelSlug(spec.Model) || isClaudeModelSlug(resolveAGYModelSlug(spec.Model, spec.Effort))) {
		if err := validateClaudeExecEnv("agy-claude", spec.WorkDir, execEnv, spec.ExtraEnv); err != nil {
			return err
		}
		model := spec.Model
		if slug := resolveAGYModelSlug(spec.Model, spec.Effort); isClaudeModelSlug(slug) {
			model = slug
		}
		verified := sharedAGYStatus(withTreeSeat(ctx, spec), spec.WorkDir, model)
		if err := requireSubscription(name, verified); err != nil {
			return err
		}
		if spec.OnSubscriptionVerified != nil {
			spec.OnSubscriptionVerified(verified)
		}
	}
	resumeID := strings.TrimSpace(spec.SessionID)
	if !cliSessionIDRe.MatchString(resumeID) {
		resumeID = ""
		spec.SessionID = ""
	}
	model := strings.TrimSpace(spec.Model)
	if model == "default" {
		model = ""
	}
	if model != "" && !modelName.MatchString(model) {
		return errors.New("invalid model name")
	}
	input, err := prepareCLIInput(cli, spec)
	if err != nil {
		return err
	}
	defer func() { result = input.settle(result) }()
	spec.Process.begin(spec)
	if spec.persistent != nil {
		return spec.persistent.dispatch(ctx, cli, spec, model, execEnv, string(input.stdin), emit)
	}
	args, jsonMode := buildCLIInvocationArgs(name, spec, input.file, resumeID, model, validEffort(spec.Effort))
	if spec.peer != nil && spec.nativePeer() {
		args, err = adapter.PeerCLIArgs(name, selfBinaryPath(), args)
		if err != nil {
			return err
		}
		binding, closePeer, err := spec.peer.startStdio(ctx)
		if err != nil {
			return err
		}
		defer closePeer()
		execEnv = append(execEnv, adapter.PeerBindingEnv+"="+binding)
		secret, _, _ := strings.Cut(binding, "@")
		var flush func()
		emit, flush = gatewayDeltas(secret, emit)
		defer flush()
		defer func() {
			if result != nil && strings.Contains(result.Error(), secret) {
				result = errPeerBinding
			}
		}()
	}
	cmd := input.command(ctx, cli, args, execEnv, spec.WorkDir)

	effect := b02StreamEffect(ctx, spec, name)
	return b02Stream(ctx, effect, emit, func(out deltaFunc) error {
		if !cli.Current(spec.WorkDir) {
			return adapter.ErrAdapterUnavailable
		}
		return input.settle(runPreparedCLI(ctx, name, spec, out, cmd, jsonMode))
	})
}

func runPreparedCLI(ctx context.Context, name string, spec seatExecSpec, emit deltaFunc, cmd *exec.Cmd, jsonMode bool) error {
	idleDur := cliIdleTimeout
	if spec.Role == "lead" {
		idleDur = cliLeadIdleTimeout
	}
	runCtx, touchActivity, idleTimedOut, cancel := newActivityIdleContext(ctx, idleDur)
	defer cancel()
	startUnix := time.Now().Unix() - 2
	progress := tracker(runCtx)
	emittedText := false
	emittedAny := false
	emittedThought := false
	var diagnostics cliDiagnostics
	wrapEmit := func(chunk string, reasoning bool) {
		if chunk == "" || runCtx.Err() != nil {
			return
		}
		touchActivity()
		emittedAny = true
		if !reasoning && strings.TrimSpace(chunk) != "" {
			if jsonMode {
				progress.text(time.Now(), chunk)
			}
			emittedText = true
		}
		emit(chunk, reasoning)
	}
	seatCtx := withTreeSeat(runCtx, spec)
	stderrText, readErr, waitErr := drainSeat(seatCtx, cmd, spec.rootBridge, func() { touchActivity(); progress.touch(time.Now()) }, func(stdout io.Reader) error {
		if jsonMode {
			return readBoundedNDJSONLines(stdout, func(line string) {
				if line[0] != '{' {
					diagnostics.notePlain(line)
					return
				}
				progress.toolFrame(line)
				if runCtx.Err() == nil {
					spec.Process.frame(name, line)
				}
				if failure := parseCLIJSONLine(name, spec.WorkDir, line, &emittedText, &emittedThought, spec.OnSession, spec.OnUsage, wrapEmit, spec.Process); failure != "" {
					diagnostics.frame = failure
				}
			}, func() {
				wrapEmit("○ [Skipped oversized CLI JSON frame >4 MiB]\n", true)
			})
		}
		lines := progressLines{p: progress}
		defer func() { lines.flush(time.Now()) }()
		buf := make([]byte, 4096)
		for {
			n, rerr := stdout.Read(buf)
			if n > 0 {
				lines.Write(buf[:n])
				wrapEmit(stripANSI(string(buf[:n])), false)
			}
			if rerr != nil {
				if rerr != io.EOF {
					return rerr
				}
				return nil
			}
		}
	}, name, 8192)
	if errors.Is(waitErr, errGroupUnconfirmed) {
		if e := currentExecution(ctx); e != nil {
			e.hub.mu.Lock()
			e.failed = true
			e.hub.mu.Unlock()
		}
		if b := spec.writeLease; b != nil {
			b.mu.Lock()
			b.writePoisoned = true
			b.mu.Unlock()
		}
		return errGroupUnconfirmed
	}
	if waitErr != nil || readErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if idleTimedOut() || errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s idle timed out after %s with no output: %w", name, idleDur, context.DeadlineExceeded)
		}
		msg := diagnostics.detail(stderrText)
		if msg == "" && waitErr != nil {
			msg = cliDiagnosticText(waitErr.Error(), maxCLIDetail)
		}
		if msg == "" && readErr != nil {
			msg = cliDiagnosticText(readErr.Error(), maxCLIDetail)
		}
		return fmt.Errorf("%s exited with error: %s", name, msg)
	}
	if diagnostics.frame != "" && emittedText {
		return fmt.Errorf("%s reported a failed result", name)
	}
	if !emittedText {
		if msg := diagnostics.detail(stderrText); msg != "" {
			return fmt.Errorf("%s produced no final answer text: %s", name, msg)
		}
		if !emittedAny {
			return fmt.Errorf("%s returned empty output", name)
		}
		return fmt.Errorf("%s produced no final answer text", name)
	}
	if spec.OnUsage != nil && spec.WorkDir != "" {
		switch name {
		case "grok":
			if liveTok, ok := readLatestGrokLiveTokensScoped(spec.WorkDir, startUnix); ok && liveTok > 0 {
				spec.OnUsage(seatUsage{InputTokens: liveTok})
			}
		case "codex":
			if _, ctxTok := readCodexLiveCtxPct(spec.WorkDir, startUnix); ctxTok > 0 {
				spec.OnUsage(seatUsage{InputTokens: ctxTok})
			}
		}
	}
	return nil
}

var (
	cliIdleTimeout     = 8 * time.Minute
	cliLeadIdleTimeout = 15 * time.Minute
)

type activityReader struct {
	r     io.Reader
	touch func()
}

func (a *activityReader) Read(p []byte) (int, error) {
	n, err := a.r.Read(p)
	if n > 0 && a.touch != nil {
		a.touch()
	}
	return n, err
}

// newActivityIdleContext returns a child context that stays alive indefinitely while
// touch() is called within idleDur, and cancels only after idleDur of total silence.
func newActivityIdleContext(parent context.Context, idleDur time.Duration) (context.Context, func(), func() bool, context.CancelFunc) {
	runCtx, cancel := context.WithCancel(parent)
	if idleDur <= 0 {
		return runCtx, func() {}, func() bool { return false }, cancel
	}
	touchCh := make(chan struct{}, 1)
	doneCh := make(chan struct{})
	var mu sync.Mutex
	var fired bool
	touch := func() {
		select {
		case touchCh <- struct{}{}:
		default:
		}
	}
	go func() {
		timer := time.NewTimer(idleDur)
		defer timer.Stop()
		for {
			select {
			case <-doneCh:
				return
			case <-parent.Done():
				return
			case <-touchCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(idleDur)
			case <-timer.C:
				mu.Lock()
				fired = true
				mu.Unlock()
				cancel()
				return
			}
		}
	}()
	cleanup := func() {
		select {
		case <-doneCh:
		default:
			close(doneCh)
		}
		cancel()
	}
	timedOut := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return fired
	}
	return runCtx, touch, timedOut, cleanup
}
