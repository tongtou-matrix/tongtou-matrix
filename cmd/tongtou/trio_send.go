package main

import (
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
	exactTarget := "=" + targetTmux
	// Gate 3: Live tmux watermark verification (@tongtou_session & @tongtou_role must match 100%)
	gotSID, err1 := execFn(tmuxBin, "show-options", "-v", "-t", exactTarget, "@tongtou_session")
	gotRole, err2 := execFn(tmuxBin, "show-options", "-v", "-t", exactTarget, "@tongtou_role")
	if err1 != nil || err2 != nil || strings.TrimSpace(gotSID) != sid || strings.TrimSpace(gotRole) != toRole {
		return fmt.Errorf("ERR_TMUX_WATERMARK_MISMATCH: refused send to %q (expected %s/%s, got %q/%q)",
			targetTmux, sid, toRole, gotSID, gotRole)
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
