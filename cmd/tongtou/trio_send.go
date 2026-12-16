package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
)

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func appleScriptEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

func detectITermSessionUUID() string {
	if runtime.GOOS != "darwin" || os.Getenv("TMUX") != "" || os.Getenv("TERM_PROGRAM") != "iTerm.app" {
		return ""
	}
	raw := strings.TrimSpace(os.Getenv("ITERM_SESSION_ID"))
	if idx := strings.IndexByte(raw, ':'); idx >= 0 {
		raw = raw[idx+1:]
	}
	if validITermUUIDRe.MatchString(raw) {
		return raw
	}
	return ""
}

func isTmuxPaneID(target string) bool {
	if len(target) < 2 || target[0] != '%' {
		return false
	}
	for i := 1; i < len(target); i++ {
		if target[i] < '0' || target[i] > '9' {
			return false
		}
	}
	return true
}

func tmuxExactPaneTarget(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if isTmuxPaneID(target) {
		return target
	}
	if strings.HasPrefix(target, "=") {
		if strings.HasSuffix(target, ":") {
			return target
		}
		return target + ":"
	}
	return "=" + target + ":"
}

func tmuxTargetAlive(tmuxBin, target string) bool {
	if tmuxBin == "" || strings.TrimSpace(target) == "" {
		return false
	}
	out, err := exec.Command(tmuxBin, "display-message", "-p", "-t", tmuxExactPaneTarget(target), "#{pane_id}").Output()
	got := strings.TrimSpace(string(out))
	return err == nil && isTmuxPaneID(got) && (!isTmuxPaneID(target) || got == target)
}

// wrapTmuxShellFallback keeps a tmux pane open in an interactive login shell if the
// launched CLI ever exits or errors on startup, so users see the real error instead of a vanishing pane.
func wrapTmuxShellFallback(cmd string) string {
	body := cmd + `; exec "${SHELL:-/bin/zsh}" -i`
	return "/bin/sh -lc " + shellSingleQuote(body)
}

// configureTmuxTrioLayout applies session-, window- (-w), and pane-level @tongtou_* watermarks
// plus per-pane bottom identity and quota borders for Ghostty / plain tmux 3-pane sessions.
func configureTmuxTrioLayout(tmuxPath string, plan trioPlan, paneIDs [3]string) {
	if tmuxPath == "" {
		return
	}
	sessionOpts := [][2]string{
		{"@tongtou_session", plan.Session},
		{"@tongtou_worktree", plan.Worktree},
		{"mouse", "on"},
		{"status-interval", "10"},
	}
	for _, kv := range sessionOpts {
		_ = exec.Command(tmuxPath, "set-option", "-t", plan.Session, kv[0], kv[1]).Run()
	}
	windowOpts := [][2]string{
		{"pane-border-status", "bottom"},
		{"pane-border-format", " #[fg=#94a3b8]#{@tongtou_role}#[fg=#64748b] · #[fg=#cbd5e1]#{@tongtou_badge} #{?#{@tongtou_quota},#[fg=#64748b]· #{@tongtou_quota},} "},
		{"pane-border-style", "fg=#334155"},
		{"pane-active-border-style", "fg=#38bdf8"},
	}
	for _, kv := range windowOpts {
		_ = exec.Command(tmuxPath, "set-option", "-w", "-t", plan.Session, kv[0], kv[1]).Run()
	}
	since := time.Now().Unix()
	for i := 0; i < len(paneIDs) && i < len(plan.Panes); i++ {
		pid := strings.TrimSpace(paneIDs[i])
		if pid == "" {
			continue
		}
		_, badge := trioSeatDefaultArgs(plan.Panes[i].CLI)
		quotaStr := renderTerminalQuotaLineScoped(plan.Panes[i].CLI, plan.Worktree, since, false)
		paneOpts := [][2]string{
			{"@tongtou_session", plan.Session},
			{"@tongtou_role", plan.Panes[i].Role},
			{"@tongtou_worktree", plan.Worktree},
			{"@tongtou_badge", badge},
			{"@tongtou_quota", quotaStr},
		}
		for _, kv := range paneOpts {
			_ = exec.Command(tmuxPath, "set-option", "-p", "-t", pid, kv[0], kv[1]).Run()
		}
	}
}

func attachTmuxSession(tmuxPath, session string) error {
	attachCmd := "attach-session"
	if os.Getenv("TMUX") != "" {
		attachCmd = "switch-client"
	}
	attach := exec.Command(tmuxPath, attachCmd, "-t", "="+session)
	attach.Stdin, attach.Stdout, attach.Stderr = os.Stdin, os.Stdout, os.Stderr
	return attach.Run()
}

func launchTmuxTrio(plan trioPlan, stateDirOverride string, rawMode, contMode, reusedLive bool, initialPrompt string) error {
	if !plan.TmuxInstalled {
		return errors.New("tmux is required for --backend tmux (install via: brew install tmux, or use 'tongtou web --open')")
	}
	if reusedLive {
		return attachTmuxSession(plan.TmuxPath, plan.Session)
	}
	newOut, err := exec.Command(plan.TmuxPath, "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", plan.Session, "-c", plan.Worktree).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux new-session failed: %s", strings.TrimSpace(string(newOut)))
	}
	p0 := strings.TrimSpace(string(newOut))
	rollback := func(reason string) error {
		_ = exec.Command(plan.TmuxPath, "kill-session", "-t", "="+plan.Session).Run()
		return errors.New(reason)
	}

	var stderr bytes.Buffer
	split1 := exec.Command(plan.TmuxPath, "split-window", "-h", "-l", "48%", "-P", "-F", "#{pane_id}", "-t", p0, "-c", plan.Worktree, wrapTmuxShellFallback(plan.Panes[1].Command))
	split1.Stderr = &stderr
	p1Raw, err := split1.Output()
	if err != nil {
		return rollback("failed to split right-top reviewer pane: " + strings.TrimSpace(stderr.String()))
	}
	p1 := strings.TrimSpace(string(p1Raw))

	stderr.Reset()
	split2 := exec.Command(plan.TmuxPath, "split-window", "-v", "-l", "50%", "-P", "-F", "#{pane_id}", "-t", p1, "-c", plan.Worktree, wrapTmuxShellFallback(plan.Panes[2].Command))
	split2.Stderr = &stderr
	p2Raw, err := split2.Output()
	if err != nil {
		return rollback("failed to split right-bottom reviewer pane: " + strings.TrimSpace(stderr.String()))
	}
	p2 := strings.TrimSpace(string(p2Raw))

	panesOut, err := exec.Command(plan.TmuxPath, "list-panes", "-t", "="+plan.Session).Output()
	if err != nil || len(strings.Split(strings.TrimSpace(string(panesOut)), "\n")) != 3 {
		return rollback("post-launch verification failed: expected exact 3 panes")
	}
	subMap := map[string]string{"lead": p0, "deputy_a": p1, "deputy_b": p2}
	configureTmuxTrioLayout(plan.TmuxPath, plan, [3]string{p0, p1, p2})

	leadCmd := plan.Panes[0].Command
	if !contMode && strings.TrimSpace(initialPrompt) != "" {
		leadArgs, _ := trioLeadLaunchArgs(plan, subMap, plan.Panes[0].CLI, rawMode, false, initialPrompt)
		prefix := "env "
		if plan.Panes[0].CLI == "agy" {
			prefix = "env AGY_CLI_AUTO_COMPACT_OVERRIDE=60% "
		}
		leadCmd = fmt.Sprintf("%sTONGTOU_BUS_SESSION=%s TONGTOU_SEAT='lead' %s",
			prefix, shellSingleQuote(plan.Session), formatShellArgs(plan.Panes[0].CLI, leadArgs))
	}
	if respOut, rerr := exec.Command(plan.TmuxPath, "respawn-pane", "-k", "-t", p0, "-c", plan.Worktree, wrapTmuxShellFallback(leadCmd)).CombinedOutput(); rerr != nil {
		return rollback("failed to launch lead pane: " + strings.TrimSpace(string(respOut)))
	}
	if serr := saveTrioManifestWithState(stateDirOverride, plan, subMap); serr != nil {
		return rollback("failed to save trio manifest: " + serr.Error())
	}
	_ = exec.Command(plan.TmuxPath, "select-pane", "-t", p0).Run()
	return attachTmuxSession(plan.TmuxPath, plan.Session)
}

func loadTrioManifestFromState(stateDirOverride, session string) (trioSessionManifest, error) {
	if !validTrioSessionRe.MatchString(session) {
		return trioSessionManifest{}, errors.New("invalid trio session ID")
	}
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return trioSessionManifest{}, err
	}
	p := filepath.Join(sdir, "trio", session+".json")
	return readTrioManifestFile(p, session)
}

func sanitizeDispatchMessage(raw string) string {
	clean := (&studioState{}).scrubLocalText(raw)
	clean = strings.ReplaceAll(strings.ReplaceAll(clean, "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	for _, r := range clean {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func trioSeatResetCommand(cliName string) string {
	switch strings.ToLower(strings.TrimSpace(cliName)) {
	case "codex", "agy":
		return "/new"
	default:
		return "/clear"
	}
}

func runTrioControlledSend(stateDirOverride, sessionArg, toRole, message string, runner func(name string, args ...string) (string, error)) error {
	return runTrioControlledSendWithOpts(stateDirOverride, sessionArg, toRole, message, false, runner)
}

func rejectNonIdleSeat(toRole, targetTmux string, probe seatLiveProbe) error {
	switch probe.Status {
	case seatStatusWatermarkMismatch:
		return fmt.Errorf("ERR_TMUX_WATERMARK_MISMATCH: refused send to %q (%s)", targetTmux, probe.Detail)
	case seatStatusOffline:
		return fmt.Errorf("ERR_SEAT_OFFLINE: target seat %q (%s) is offline (%s)", toRole, targetTmux, probe.Detail)
	case seatStatusShellOnly:
		return fmt.Errorf("ERR_SEAT_SHELL_ONLY: refusing to type prompt into bare shell on %q (%s)", targetTmux, probe.Detail)
	case seatStatusAwaitingUser:
		return fmt.Errorf("ERR_SEAT_AWAITING_USER: target pane %q awaits manual confirmation (%s); notify user, never auto-Enter", targetTmux, probe.Detail)
	case seatStatusBusy:
		return fmt.Errorf("ERR_SEAT_BUSY: target seat %q (%s) is busy (%s); wait until READY_IDLE", toRole, targetTmux, probe.Detail)
	case seatStatusHasDraft:
		return fmt.Errorf("ERR_SEAT_HAS_DRAFT: target seat %q (%s) has uncommitted input draft (%s); refusing to overwrite", toRole, targetTmux, probe.Detail)
	case seatStatusUnknown:
		return fmt.Errorf("ERR_SEAT_UNKNOWN: target seat %q (%s) screen unreadable/blank (%s)", toRole, targetTmux, probe.Detail)
	default:
		return fmt.Errorf("ERR_SEAT_NOT_READY: target seat %q (%s) status=%s (%s)", toRole, targetTmux, probe.Status, probe.Detail)
	}
}

// runTrioControlledSendWithOpts enforces OS-locked target pinning, READY_IDLE-only gating,
// pre-Enter re-verification, multiline bracketed-paste delivery, and post-delivery bus auditing.
func runTrioControlledSendWithOpts(stateDirOverride, sessionArg, toRole, message string, resetIdle bool, runner func(name string, args ...string) (string, error)) error {
	if resetIdle && message != "" {
		return errors.New("ERR_CONFLICTING_FLAGS: --message and --reset-idle are mutually exclusive")
	}
	toRole = strings.ToLower(strings.TrimSpace(toRole))
	if toRole != "deputy_a" && toRole != "deputy_b" && toRole != "lead" {
		return errors.New("--to must be deputy_a, deputy_b, or lead")
	}
	var cleanMsg string
	if !resetIdle {
		cleanMsg = sanitizeDispatchMessage(message)
		if cleanMsg == "" {
			return errors.New("--message cannot be empty")
		}
		if strings.HasPrefix(cleanMsg, "/") || strings.HasPrefix(cleanMsg, "!") {
			return errors.New("refusing leading '/' or '!' TUI command escape in cross-pane message")
		}
	}
	envSID := strings.TrimSpace(os.Getenv("TONGTOU_BUS_SESSION"))
	sessionArg = strings.TrimSpace(sessionArg)
	if envSID != "" && sessionArg != "" && envSID != sessionArg {
		return fmt.Errorf("ERR_CROSS_WINDOW_BLOCKED: caller belongs to session %q, refused dispatch to foreign session %q", envSID, sessionArg)
	}
	sid := sessionArg
	if sid == "" {
		sid = envSID
	}
	if sid == "" {
		return errors.New("missing trio session (run inside a 'tongtou trio' pane or pass --session)")
	}
	if !validTrioSessionRe.MatchString(sid) {
		return errors.New("invalid trio session ID")
	}

	unlock, lerr := acquireTrioSendLock(stateDirOverride, sid, toRole)
	if lerr != nil {
		return lerr
	}
	defer unlock()

	manifest, err := loadTrioManifestFromState(stateDirOverride, sid)
	if err != nil {
		return err
	}
	var targetTmux, targetCLI string
	for _, p := range manifest.Panes {
		if p.Role == toRole {
			targetTmux = p.TmuxSession
			targetCLI = p.CLI
			break
		}
	}
	if targetTmux == "" {
		return fmt.Errorf("ERR_SEAT_NOT_WRAPPED: seat %q in session %q has no bound tmux sub-session", toRole, sid)
	}
	tmuxBin := manifest.TmuxPath
	if tmuxBin != "" && (!filepath.IsAbs(tmuxBin) || filepath.Base(tmuxBin) != "tmux") {
		tmuxBin = ""
	}
	if tmuxBin == "" {
		tmuxBin, _ = exec.LookPath("tmux")
	}
	if tmuxBin == "" && runner == nil {
		return errors.New("tmux binary not available")
	}
	execFn := runner
	if execFn == nil {
		execFn = defaultTmuxRunner
	}

	probe := probeTmuxSeatWithDeps(tmuxBin, targetTmux, sid, toRole, targetCLI, runner, nil)
	if probe.Status != seatStatusReadyIdle {
		return rejectNonIdleSeat(toRole, targetTmux, probe)
	}
	if !isTmuxPaneID(probe.PaneID) || probe.PanePID <= 0 {
		return fmt.Errorf("ERR_PANE_UNPINNED: probe did not return a valid immutable pane ID/PID for %q", targetTmux)
	}
	pinnedPane, pinnedPID := probe.PaneID, probe.PanePID
	dispatchID := fmt.Sprintf("disp-%d", time.Now().UnixNano())

	fromSeat := strings.TrimSpace(os.Getenv("TONGTOU_SEAT"))
	if fromSeat == "" {
		fromSeat = "lead"
	}

	verifyBeforeEnter := func(expectedInput string, exactCmd bool) error {
		reprobe := probeTmuxSeatWithDeps(tmuxBin, pinnedPane, sid, toRole, targetCLI, runner, nil)
		if reprobe.PaneID != pinnedPane || reprobe.PanePID != pinnedPID {
			return fmt.Errorf("ERR_PANE_INSTANCE_CHANGED: pinned pane %s (pid=%d) changed to %q (pid=%d) before Enter; aborted without Enter", pinnedPane, pinnedPID, reprobe.PaneID, reprobe.PanePID)
		}
		if reprobe.Status != seatStatusHasDraft && reprobe.Status != seatStatusReadyIdle {
			return fmt.Errorf("ERR_PRE_ENTER_ABORT: pane %s transitioned to %s (%s) before Enter; aborted without Enter", pinnedPane, reprobe.Status, reprobe.Detail)
		}
		if !screenMatchesStagedInput(reprobe.ScreenText, expectedInput, exactCmd) {
			return fmt.Errorf("ERR_DRAFT_OWNERSHIP_MISMATCH: pane %s prompt does not match staged input (status=%s); aborted without Enter", pinnedPane, reprobe.Status)
		}
		return nil
	}
	recordBusAudit := func(kind, stage, body string) error {
		busPath, berr := resolveBusFile(stateDirOverride, sid)
		if berr != nil {
			return fmt.Errorf("resolve bus ledger: %w", berr)
		}
		env, ok := mintBusEnvelope(sid, stage, fromSeat, toRole, kind, body)
		if !ok {
			return fmt.Errorf("failed to mint valid protocol envelope (kind=%q, stage=%q)", kind, stage)
		}
		if _, aerr := appendBusEnvelope(busPath, env); aerr != nil {
			return fmt.Errorf("append bus audit record: %w", aerr)
		}
		return nil
	}

	if resetIdle {
		resetCmd := trioSeatResetCommand(targetCLI)
		if out, err := execFn(tmuxBin, "send-keys", "-l", "-t", pinnedPane, "--", resetCmd); err != nil {
			return fmt.Errorf("tmux reset send failed: %s", out)
		}
		time.Sleep(150 * time.Millisecond)
		if err := verifyBeforeEnter(resetCmd, true); err != nil {
			return err
		}
		if out, err := execFn(tmuxBin, "send-keys", "-t", pinnedPane, "Enter"); err != nil {
			return fmt.Errorf("tmux Enter send failed: %s", out)
		}
		if err := recordBusAudit("handoff", "reset", fmt.Sprintf("[%s] reset-idle: %s", dispatchID, resetCmd)); err != nil {
			return fmt.Errorf("ERR_SENT_AUDIT_FAILED: keys delivered (dispatch_id=%s); %w", dispatchID, err)
		}
		fmt.Fprintf(os.Stdout, "RESET_OK session=%s to=%s pane=%s tmux=%s cmd=%s dispatch_id=%s\n", sid, toRole, pinnedPane, targetTmux, resetCmd, dispatchID)
		return nil
	}

	if strings.Contains(cleanMsg, "\n") || len(cleanMsg) > 180 {
		tmp, terr := os.CreateTemp("", "tongtou-send-*")
		if terr != nil {
			return fmt.Errorf("create paste temp file: %w", terr)
		}
		tmpPath := tmp.Name()
		defer os.Remove(tmpPath)
		_ = tmp.Chmod(0o600)
		if _, werr := tmp.WriteString(cleanMsg); werr != nil {
			_ = tmp.Close()
			return fmt.Errorf("write paste temp file: %w", werr)
		}
		if cerr := tmp.Close(); cerr != nil {
			return fmt.Errorf("close paste temp file: %w", cerr)
		}
		bufName := fmt.Sprintf("tt-%d-%d", os.Getpid(), time.Now().UnixNano())
		if out, err := execFn(tmuxBin, "load-buffer", "-b", bufName, tmpPath); err != nil {
			return fmt.Errorf("tmux load-buffer failed: %s", out)
		}
		if out, err := execFn(tmuxBin, "paste-buffer", "-p", "-d", "-b", bufName, "-t", pinnedPane); err != nil {
			_, _ = execFn(tmuxBin, "delete-buffer", "-b", bufName)
			return fmt.Errorf("tmux paste-buffer failed: %s", out)
		}
		time.Sleep(200 * time.Millisecond)
	} else {
		if out, err := execFn(tmuxBin, "send-keys", "-l", "-t", pinnedPane, "--", cleanMsg); err != nil {
			return fmt.Errorf("tmux literal send failed: %s", out)
		}
		time.Sleep(150 * time.Millisecond)
	}
	if err := verifyBeforeEnter(cleanMsg, false); err != nil {
		return err
	}
	if out, err := execFn(tmuxBin, "send-keys", "-t", pinnedPane, "Enter"); err != nil {
		return fmt.Errorf("tmux Enter send failed: %s", out)
	}
	if err := recordBusAudit("brief", "brief", fmt.Sprintf("[%s] %s", dispatchID, cleanMsg)); err != nil {
		return fmt.Errorf("ERR_SENT_AUDIT_FAILED: keys delivered (dispatch_id=%s); %w", dispatchID, err)
	}
	fmt.Fprintf(os.Stdout, "DISPATCH_OK session=%s to=%s pane=%s tmux=%s dispatch_id=%s\n", sid, toRole, pinnedPane, targetTmux, dispatchID)
	return nil
}

func normalizeInlineSpaces(s string) string { return strings.Join(strings.Fields(s), " ") }

func extractStagedInputLines(nonEmpty []string, promptIdx int, promptContent string) []string {
	lines := make([]string, 0, len(nonEmpty)-promptIdx)
	if t := strings.TrimSpace(promptContent); t != "" {
		lines = append(lines, t)
	}
	for k := promptIdx + 1; k < len(nonEmpty); k++ {
		if isKnownStatusChromeLine(nonEmpty[k]) {
			break
		}
		if t := strings.TrimSpace(strings.Trim(nonEmpty[k], "│┃")); t != "" {
			lines = append(lines, t)
		}
	}
	return lines
}

func linesMatchDisplayWrap(wantNorm string, gotLines []string) bool {
	if wantNorm == "" || len(gotLines) == 0 {
		return false
	}
	pos := 0
	for idx, ln := range gotLines {
		part := normalizeInlineSpaces(ln)
		if part == "" {
			continue
		}
		if idx > 0 && pos < len(wantNorm) && wantNorm[pos] == ' ' {
			pos++
		}
		if !strings.HasPrefix(wantNorm[pos:], part) {
			return false
		}
		pos += len(part)
	}
	return pos == len(wantNorm)
}

func screenMatchesStagedInput(screenText, expected string, exactCmd bool) bool {
	clean := ansiEscapeRe.ReplaceAllString(screenText, "")
	var nonEmpty []string
	for _, ln := range strings.Split(clean, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			nonEmpty = append(nonEmpty, t)
		}
	}
	st, promptContent, promptIdx := inspectActivePrompt(nonEmpty)
	if st != promptStateDraft || promptIdx < 0 {
		return false
	}
	inputLines := extractStagedInputLines(nonEmpty, promptIdx, promptContent)
	if exactCmd {
		want := strings.TrimSpace(expected)
		return len(inputLines) == 1 && strings.TrimSpace(promptContent) == want && inputLines[0] == want
	}
	return linesMatchDisplayWrap(normalizeInlineSpaces(expected), inputLines)
}
