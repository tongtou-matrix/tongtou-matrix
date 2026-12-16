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
	if err != nil {
		return false
	}
	got := strings.TrimSpace(string(out))
	if !isTmuxPaneID(got) {
		return false
	}
	if isTmuxPaneID(target) && got != target {
		return false
	}
	return true
}

// configureTmuxTrioLayout applies session- and pane-level @tongtou_* watermarks plus
// per-pane bottom identity borders so Ghostty / plain tmux 3-pane sessions support
// fail-closed --send verification and clear seat visibility.
func configureTmuxTrioLayout(tmuxPath string, plan trioPlan, paneIDs [3]string) {
	if tmuxPath == "" {
		return
	}
	sessionOpts := [][2]string{
		{"@tongtou_session", plan.Session},
		{"@tongtou_worktree", plan.Worktree},
		{"mouse", "on"},
		{"pane-border-status", "bottom"},
		{"pane-border-format", " #[fg=#94a3b8]#{@tongtou_role}#[fg=#64748b] · #[fg=#cbd5e1]#{@tongtou_badge} "},
		{"pane-border-style", "fg=#334155"},
		{"pane-active-border-style", "fg=#38bdf8"},
	}
	for _, kv := range sessionOpts {
		_ = exec.Command(tmuxPath, "set-option", "-t", plan.Session, kv[0], kv[1]).Run()
	}
	for i := 0; i < len(paneIDs) && i < len(plan.Panes); i++ {
		pid := strings.TrimSpace(paneIDs[i])
		if pid == "" {
			continue
		}
		_, badge := trioSeatDefaultArgs(plan.Panes[i].CLI)
		paneOpts := [][2]string{
			{"@tongtou_session", plan.Session},
			{"@tongtou_role", plan.Panes[i].Role},
			{"@tongtou_worktree", plan.Worktree},
			{"@tongtou_badge", badge},
		}
		for _, kv := range paneOpts {
			_ = exec.Command(tmuxPath, "set-option", "-p", "-t", pid, kv[0], kv[1]).Run()
		}
	}
}

func launchTmuxTrio(plan trioPlan, rawMode bool) error {
	if !plan.TmuxInstalled {
		return errors.New("tmux is required for --backend tmux (install via: brew install tmux, or use 'tongtou web --open')")
	}
	newOut, err := exec.Command(plan.TmuxPath, "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", plan.Session, "-c", plan.Worktree).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux new-session failed: %s", strings.TrimSpace(string(newOut)))
	}
	p0 := strings.TrimSpace(string(newOut))
	rollback := func(reason string) error {
		_ = exec.Command(plan.TmuxPath, "kill-session", "-t", plan.Session).Run()
		return errors.New(reason)
	}

	var stderr bytes.Buffer
	split1 := exec.Command(plan.TmuxPath, "split-window", "-h", "-l", "48%", "-P", "-F", "#{pane_id}", "-t", p0, "-c", plan.Worktree, plan.Panes[1].Command)
	split1.Stderr = &stderr
	p1Raw, err := split1.Output()
	if err != nil {
		return rollback("failed to split right-top reviewer pane: " + strings.TrimSpace(stderr.String()))
	}
	p1 := strings.TrimSpace(string(p1Raw))

	stderr.Reset()
	split2 := exec.Command(plan.TmuxPath, "split-window", "-v", "-l", "50%", "-P", "-F", "#{pane_id}", "-t", p1, "-c", plan.Worktree, plan.Panes[2].Command)
	split2.Stderr = &stderr
	p2Raw, err := split2.Output()
	if err != nil {
		return rollback("failed to split right-bottom reviewer pane: " + strings.TrimSpace(stderr.String()))
	}
	p2 := strings.TrimSpace(string(p2Raw))

	panesOut, err := exec.Command(plan.TmuxPath, "list-panes", "-t", plan.Session).Output()
	if err != nil || len(strings.Split(strings.TrimSpace(string(panesOut)), "\n")) != 3 {
		return rollback("post-launch verification failed: expected exact 3 panes")
	}
	subMap := map[string]string{"lead": p0, "deputy_a": p1, "deputy_b": p2}
	configureTmuxTrioLayout(plan.TmuxPath, plan, [3]string{p0, p1, p2})
	_ = saveTrioManifest(plan, subMap)

	leadCmd := plan.Panes[0].Command
	if !rawMode {
		baseArgs, _ := trioSeatDefaultArgs(plan.Panes[0].CLI)
		leadArgs, _ := trioLeadArgsWithBrief(plan.Panes[0].CLI, baseArgs, buildTrioLeadBrief(plan, subMap), false)
		leadCmd = fmt.Sprintf("env AGY_CLI_AUTO_COMPACT_OVERRIDE=60%% TONGTOU_BUS_SESSION=%s TONGTOU_SEAT='lead' %s",
			shellSingleQuote(plan.Session), formatShellArgs(plan.Panes[0].CLI, leadArgs))
	}
	if respOut, rerr := exec.Command(plan.TmuxPath, "respawn-pane", "-k", "-t", p0, "-c", plan.Worktree, leadCmd).CombinedOutput(); rerr != nil {
		return rollback("failed to launch lead pane: " + strings.TrimSpace(string(respOut)))
	}
	_ = exec.Command(plan.TmuxPath, "select-pane", "-t", p0).Run()

	attachCmd := "attach-session"
	if os.Getenv("TMUX") != "" {
		attachCmd = "switch-client"
	}
	attach := exec.Command(plan.TmuxPath, attachCmd, "-t", plan.Session)
	attach.Stdin, attach.Stdout, attach.Stderr = os.Stdin, os.Stdout, os.Stderr
	return attach.Run()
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

func sanitizeSingleLineDispatch(raw string) string {
	var st *studioState
	clean := st.scrubLocalText(raw)
	var b strings.Builder
	for _, r := range clean {
		if r == '\n' || r == '\r' || unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// runTrioControlledSend enforces a 4-gate Fail-Closed anti-cross-window lock before injecting
// any keystroke into a sibling pane, eliminating raw 'tmux send-keys' cross-window bleed.
func runTrioControlledSend(stateDirOverride, sessionArg, toRole, message string, runner func(name string, args ...string) (string, error)) error {
	toRole = strings.ToLower(strings.TrimSpace(toRole))
	if toRole != "deputy_a" && toRole != "deputy_b" && toRole != "lead" {
		return errors.New("--to must be deputy_a, deputy_b, or lead")
	}
	cleanMsg := sanitizeSingleLineDispatch(message)
	if cleanMsg == "" {
		return errors.New("--message cannot be empty")
	}
	if strings.HasPrefix(cleanMsg, "/") || strings.HasPrefix(cleanMsg, "!") {
		return errors.New("refusing leading '/' or '!' TUI command escape in cross-pane message")
	}
	envSID := strings.TrimSpace(os.Getenv("TONGTOU_BUS_SESSION"))
	sessionArg = strings.TrimSpace(sessionArg)
	// Gate 1: Caller environment binding lock — prevent sending to any foreign window session!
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
	// Gate 2: 0600 session manifest role-to-tmux lookup (reject arbitrary tmux session names)
	manifest, err := loadTrioManifestFromState(stateDirOverride, sid)
	if err != nil {
		return err
	}
	var targetTmux string
	for _, p := range manifest.Panes {
		if p.Role == toRole {
			targetTmux = p.TmuxSession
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
		execFn = func(name string, args ...string) (string, error) {
			out, e := exec.Command(name, args...).CombinedOutput()
			return strings.TrimSpace(string(out)), e
		}
	}
	exactTarget := tmuxExactPaneTarget(targetTmux)
	// Gate 3: Live tmux watermark verification (@tongtou_session & @tongtou_role must match 100%)
	meta, err := execFn(tmuxBin, "display-message", "-p", "-t", exactTarget, "#{pane_id}|#{session_name}|#{@tongtou_session}|#{@tongtou_role}")
	parts := strings.Split(strings.TrimSpace(meta), "|")
	if err != nil || len(parts) != 4 || !isTmuxPaneID(parts[0]) || parts[1] == "" || parts[2] != sid || parts[3] != toRole {
		return fmt.Errorf("ERR_TMUX_WATERMARK_MISMATCH: refused send to %q (expected %s/%s, got %q)",
			targetTmux, sid, toRole, strings.TrimSpace(meta))
	}
	if isTmuxPaneID(targetTmux) && parts[0] != targetTmux {
		return fmt.Errorf("ERR_TMUX_WATERMARK_MISMATCH: refused send to %q (resolved pane %q)", targetTmux, parts[0])
	}
	// Record onto the multi-directional protocol bus before literal injection
	fromSeat := strings.TrimSpace(os.Getenv("TONGTOU_SEAT"))
	if fromSeat == "" {
		fromSeat = "lead"
	}
	if busPath, berr := resolveBusFile(stateDirOverride, sid); berr == nil {
		if env, ok := mintBusEnvelope(sid, "brief", fromSeat, toRole, "brief", cleanMsg); ok {
			_, _ = appendBusEnvelope(busPath, env)
		}
	}
	// Gate 4: Literal paste (-l --) so message text can never trigger tmux control sequences
	if out, err := execFn(tmuxBin, "send-keys", "-t", exactTarget, "-l", "--", cleanMsg); err != nil {
		return fmt.Errorf("tmux literal send failed: %s", out)
	}
	if out, err := execFn(tmuxBin, "send-keys", "-t", exactTarget, "Enter"); err != nil {
		return fmt.Errorf("tmux Enter send failed: %s", out)
	}
	fmt.Fprintf(os.Stdout, "DISPATCH_OK session=%s to=%s tmux=%s\n", sid, toRole, targetTmux)
	return nil
}
