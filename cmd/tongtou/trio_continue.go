package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type trioContinueOpts struct {
	ExplicitSession bool
	ExplicitLead    bool
	ExplicitDepA    bool
	ExplicitDepB    bool
}

func formatShellArgs(bin string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, bin)
	for _, a := range args {
		if strings.ContainsAny(a, " \"'\t") {
			parts = append(parts, shellSingleQuote(a))
		} else {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " ")
}

// trioSeatContinueArgs returns the verified official CLI flags to resume the most recent
// persisted conversation in the current working directory across window closes / reboots.
func trioSeatContinueArgs(cliName string) []string {
	base, _ := trioSeatDefaultArgs(cliName)
	out := append([]string(nil), base...)
	switch cliName {
	case "agy", "grok", "claude":
		return append(out, "-c")
	case "codex":
		return append(out, "resume", "--last")
	default:
		return out
	}
}

func inspectTmuxTrioSession(tmuxPath string, plan trioPlan, prev *trioSessionManifest, runner tmuxExecFn, lister procListFn) (state, detail string) {
	if tmuxPath == "" && runner == nil {
		return "absent", ""
	}
	if strings.TrimSpace(plan.Session) == "" {
		return "absent", ""
	}
	if runner == nil {
		runner = defaultTmuxRunner
	}
	if prev != nil && prev.Backend != "" && prev.Backend != "tmux" {
		return "degraded", fmt.Sprintf("ERR_BACKEND_MISMATCH: manifest backend=%q does not match tmux session %q", prev.Backend, plan.Session)
	}
	target := "=" + strings.TrimSpace(plan.Session)
	if _, err := runner(tmuxPath, "has-session", "-t", target); err != nil {
		return "absent", ""
	}
	out, err := runner(tmuxPath, "list-panes", "-t", target, "-F", "#{pane_id}|#{@tongtou_session}|#{@tongtou_role}|#{@tongtou_worktree}")
	if err != nil {
		return "degraded", "failed to inspect panes of existing session"
	}
	var lines []string
	for _, ln := range strings.Split(strings.TrimSpace(out), "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			lines = append(lines, t)
		}
	}
	if len(lines) != 3 {
		return "degraded", fmt.Sprintf("expected 3 panes, found %d", len(lines))
	}
	expectedPaneByRole := map[string]string{}
	if prev != nil {
		for _, pm := range prev.Panes {
			if isTmuxPaneID(pm.TmuxSession) {
				expectedPaneByRole[pm.Role] = pm.TmuxSession
			}
		}
	}
	cliByRole := map[string]string{}
	for _, p := range plan.Panes {
		cliByRole[p.Role] = p.CLI
	}
	seenRoles := map[string]bool{}
	var issues []string
	for _, ln := range lines {
		parts := strings.Split(ln, "|")
		if len(parts) < 4 {
			issues = append(issues, fmt.Sprintf("malformed pane metadata %q", ln))
			continue
		}
		paneID := strings.TrimSpace(parts[0])
		wmSess := strings.TrimSpace(parts[1])
		wmRole := strings.TrimSpace(parts[2])
		wmWT := strings.TrimSpace(parts[3])
		if !isTmuxPaneID(paneID) {
			issues = append(issues, fmt.Sprintf("invalid pane id %q", paneID))
			continue
		}
		if wmSess != plan.Session {
			issues = append(issues, fmt.Sprintf("pane %s watermark session=%q != %q", paneID, wmSess, plan.Session))
			continue
		}
		if wmRole != "lead" && wmRole != "deputy_a" && wmRole != "deputy_b" {
			issues = append(issues, fmt.Sprintf("pane %s unexpected role=%q", paneID, wmRole))
			continue
		}
		if seenRoles[wmRole] {
			issues = append(issues, fmt.Sprintf("duplicate role %q on pane %s", wmRole, paneID))
			continue
		}
		seenRoles[wmRole] = true
		if wmWT == "" || !sameWorktreePath(wmWT, plan.Worktree) {
			issues = append(issues, fmt.Sprintf("role %s worktree=%q != %q", wmRole, wmWT, plan.Worktree))
			continue
		}
		if prev != nil {
			expID := expectedPaneByRole[wmRole]
			if expID == "" {
				issues = append(issues, fmt.Sprintf("role %s missing manifest pane_id", wmRole))
				continue
			}
			if expID != paneID {
				issues = append(issues, fmt.Sprintf("role %s pane_id=%s != manifest %s", wmRole, paneID, expID))
				continue
			}
		}
		probe := probeTmuxSeatWithDeps(tmuxPath, paneID, plan.Session, wmRole, cliByRole[wmRole], runner, lister)
		if !isSeatLiveStatus(probe.Status) {
			issues = append(issues, fmt.Sprintf("%s(%s): %s (%s)", wmRole, paneID, probe.Status, probe.Detail))
		}
	}
	for _, role := range []string{"lead", "deputy_a", "deputy_b"} {
		if !seenRoles[role] {
			issues = append(issues, fmt.Sprintf("missing role %s", role))
		}
	}
	if len(issues) > 0 {
		return "degraded", strings.Join(issues, "; ")
	}
	return "live", ""
}

func checkITerm2TabSinglePane(uuid string) error {
	script := fmt.Sprintf(`tell application "iTerm2"
	repeat with w in windows
		repeat with t in tabs of w
			repeat with s in sessions of t
				if unique ID of s is "%s" then
					if (count of sessions of t) > 1 then
						error "ALREADY_SPLIT"
					end if
					return "OK"
				end if
			end repeat
		end repeat
	end repeat
	error "SESSION_NOT_FOUND"
end tell`, appleScriptEscape(uuid))
	out, err := exec.Command("/usr/bin/osascript", "-e", script).CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if strings.Contains(msg, "ALREADY_SPLIT") {
		return errors.New("current iTerm2 tab already has multiple panes; press ⌘T to open a fresh empty tab and run 'tongtou trio' (or use --backend tmux)")
	}
	return fmt.Errorf("iTerm2 tab check failed (%s); try 'tongtou trio --backend tmux'", msg)
}

// prepareITermTmuxSeat reuses a verified live seat session under -c or creates a fresh
// one when absent; it NEVER kills an existing tmux session that cannot be safely reused.
func prepareITermTmuxSeat(tmuxPath, parentSession, subSess, worktree string, pane trioPanePlan, contMode, deferLaunch bool, runner tmuxExecFn, lister procListFn) (attachCmd string, created bool, err error) {
	execFn := runner
	if execFn == nil {
		execFn = defaultTmuxRunner
	}
	if _, herr := execFn(tmuxPath, "has-session", "-t", "="+subSess); herr == nil {
		probe := probeTmuxSeatWithDeps(tmuxPath, subSess, parentSession, pane.Role, pane.CLI, execFn, lister)
		wtOK := probe.WatermarkWT != "" && sameWorktreePath(probe.WatermarkWT, worktree)
		if contMode && isSeatLiveStatus(probe.Status) && wtOK {
			return tmuxPath + " attach-session -t =" + subSess, false, nil
		}
		detail := probe.Detail
		if isSeatLiveStatus(probe.Status) && !wtOK {
			detail = fmt.Sprintf("worktree watermark %q != %q", probe.WatermarkWT, worktree)
		}
		return "", false, fmt.Errorf("ERR_SESSION_CONFLICT: existing tmux session %q cannot be safely reused (status=%s: %s); preserving live session — use a new --session or inspect/close %q manually", subSess, probe.Status, detail, subSess)
	}
	if perr := preparePerSeatQuotaTmux(tmuxPath, parentSession, subSess, worktree, pane, deferLaunch); perr != nil {
		return "", false, perr
	}
	return tmuxPath + " attach-session -t =" + subSess, true, nil
}

func applyContinueToPlan(stateDirOverride string, plan *trioPlan) (bool, error) {
	return applyContinueToPlanWithOpts(stateDirOverride, plan, trioContinueOpts{})
}

// applyContinueToPlanWithOpts rewrites all 3 seat launch commands to resume their last persisted sessions,
// enforces worktree matching, restores previous CLIs when unspecified, and strictly verifies live tmux seats.
func applyContinueToPlanWithOpts(stateDirOverride string, plan *trioPlan, opts trioContinueOpts) (reusedLive bool, err error) {
	var prev *trioSessionManifest
	if opts.ExplicitSession {
		m, lerr := loadTrioManifestFromState(stateDirOverride, plan.Session)
		if lerr != nil {
			return false, fmt.Errorf("ERR_SESSION_NOT_FOUND: %w", lerr)
		}
		if !sameWorktreePath(m.Worktree, plan.Worktree) {
			return false, fmt.Errorf("ERR_WORKTREE_MISMATCH: session %q belongs to worktree %q, not current %q", m.Session, m.Worktree, plan.Worktree)
		}
		prev = &m
	} else {
		if m := findLatestWorktreeManifest(stateDirOverride, plan.Worktree); m != nil {
			if !sameWorktreePath(m.Worktree, plan.Worktree) {
				return false, fmt.Errorf("ERR_WORKTREE_MISMATCH: session %q belongs to worktree %q, not current %q", m.Session, m.Worktree, plan.Worktree)
			}
			prev = m
			plan.Session = m.Session
		}
	}
	if prev != nil && prev.Backend != "" && prev.Backend != plan.Backend {
		return false, fmt.Errorf("ERR_BACKEND_MISMATCH: session %q uses backend %q, not %q; preserve original session and use a new --session to switch backends", prev.Session, prev.Backend, plan.Backend)
	}

	if prev != nil && len(prev.Panes) == 3 {
		prevByRole := map[string]trioPaneManifest{}
		for _, p := range prev.Panes {
			prevByRole[p.Role] = p
		}
		explicitRole := map[string]bool{
			"lead":     opts.ExplicitLead,
			"deputy_a": opts.ExplicitDepA,
			"deputy_b": opts.ExplicitDepB,
		}
		provs := map[string]bool{}
		for i := range plan.Panes {
			role := plan.Panes[i].Role
			if !explicitRole[role] {
				if pm, ok := prevByRole[role]; ok && strings.TrimSpace(pm.CLI) != "" {
					cliName := strings.ToLower(strings.TrimSpace(pm.CLI))
					if prov, cmdStr, instCmd, cerr := trioSeatCommand(cliName, plan.Session, role); cerr == nil {
						binPath, berr := exec.LookPath(cliName)
						plan.Panes[i].CLI = cliName
						plan.Panes[i].Provider = prov
						plan.Panes[i].BinaryPath = binPath
						plan.Panes[i].Installed = berr == nil
						plan.Panes[i].Command = cmdStr
						plan.Panes[i].InstallCommand = instCmd
					}
				}
			}
			provs[plan.Panes[i].Provider] = true
		}
		if len(provs) < 3 {
			plan.IndependenceGrade = "same_vendor_warning"
		} else {
			plan.IndependenceGrade = "cross_vendor_independent"
		}
	}

	tmuxBin := plan.TmuxPath
	if tmuxBin != "" {
		if plan.Backend == "tmux" {
			state, detail := inspectTmuxTrioSession(tmuxBin, *plan, prev, nil, nil)
			switch state {
			case "live":
				reusedLive = true
			case "degraded":
				return false, fmt.Errorf("ERR_SESSION_DEGRADED: tmux session %q exists with degraded seats (%s); inspect/close it manually or pass a new --session", plan.Session, detail)
			}
		} else if plan.Backend == "iterm2" && len(plan.Panes) == 3 {
			sA, sB := plan.Session+"-a", plan.Session+"-b"
			if prev != nil && len(prev.Panes) == 3 {
				if prev.Panes[1].TmuxSession != "" && !isTmuxPaneID(prev.Panes[1].TmuxSession) {
					sA = prev.Panes[1].TmuxSession
				}
				if prev.Panes[2].TmuxSession != "" && !isTmuxPaneID(prev.Panes[2].TmuxSession) {
					sB = prev.Panes[2].TmuxSession
				}
			}
			probeA := probeTmuxSeat(tmuxBin, sA, plan.Session, "deputy_a", plan.Panes[1].CLI)
			probeB := probeTmuxSeat(tmuxBin, sB, plan.Session, "deputy_b", plan.Panes[2].CLI)
			if isSeatLiveStatus(probeA.Status) && isSeatLiveStatus(probeB.Status) &&
				probeA.WatermarkWT != "" && sameWorktreePath(probeA.WatermarkWT, plan.Worktree) &&
				probeB.WatermarkWT != "" && sameWorktreePath(probeB.WatermarkWT, plan.Worktree) {
				reusedLive = true
			}
		}
	}

	for i := range plan.Panes {
		p := &plan.Panes[i]
		cArgs := trioSeatContinueArgs(p.CLI)
		busEnv := fmt.Sprintf("TONGTOU_BUS_SESSION=%s TONGTOU_SEAT=%s", shellSingleQuote(plan.Session), shellSingleQuote(p.Role))
		prefix := "env "
		if p.CLI == "agy" {
			prefix = "env AGY_CLI_AUTO_COMPACT_OVERRIDE=60% "
		}
		p.Command = prefix + busEnv + " " + formatShellArgs(p.CLI, cArgs)
	}
	return reusedLive, nil
}

func sameWorktreePath(a, b string) bool {
	if a == b {
		return true
	}
	va := worktreeVariants(a)
	vb := worktreeVariants(b)
	for _, x := range va {
		for _, y := range vb {
			if x == y {
				return true
			}
		}
	}
	return false
}

func findLatestWorktreeManifest(stateDirOverride, worktree string) *trioSessionManifest {
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(sdir, "trio"))
	if err != nil {
		return nil
	}
	var best *trioSessionManifest
	var bestTime time.Time
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		sid := e.Name()[:len(e.Name())-5]
		m, err := readTrioManifestFile(filepath.Join(sdir, "trio", e.Name()), sid)
		if err != nil || !sameWorktreePath(m.Worktree, worktree) {
			continue
		}
		if m.CreatedAt.After(bestTime) {
			cp := m
			best = &cp
			bestTime = m.CreatedAt
		}
	}
	return best
}

type trioDeferredSeat struct {
	ParentSession string
	Role          string
	CLI           string
	Session       string
	Command       string
}

// waitAndLaunchTmuxSeats waits until an interactive client (iTerm2 split) has attached
// and the login shell prompt (last non-empty line) is ready before starting each seat CLI,
// then verifies via probeTmuxSeat that the CLI actually left SHELL_ONLY.
func waitAndLaunchTmuxSeats(tmuxPath string, seats []trioDeferredSeat) error {
	if tmuxPath == "" || len(seats) == 0 {
		return nil
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []string

	for _, seat := range seats {
		if seat.Session == "" || strings.TrimSpace(seat.Command) == "" {
			continue
		}
		wg.Add(1)
		go func(s trioDeferredSeat) {
			defer wg.Done()
			exactSess := "=" + s.Session
			exactPane := tmuxExactPaneTarget(s.Session)
			attached := false
			attachDeadline := time.Now().Add(8 * time.Second)
			for time.Now().Before(attachDeadline) {
				out, err := exec.Command(tmuxPath, "list-clients", "-t", exactSess).Output()
				if err == nil && strings.TrimSpace(string(out)) != "" {
					attached = true
					break
				}
				time.Sleep(120 * time.Millisecond)
			}
			if !attached {
				mu.Lock()
				errs = append(errs, fmt.Sprintf("seat %s (%s): tmux client did not attach within 8s", s.Role, s.Session))
				mu.Unlock()
				return
			}

			promptOK := false
			promptDeadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(promptDeadline) {
				capOut, err := exec.Command(tmuxPath, "capture-pane", "-p", "-t", exactPane).Output()
				if err == nil && shellPromptReady(string(capOut)) {
					promptOK = true
					break
				}
				time.Sleep(120 * time.Millisecond)
			}
			if !promptOK {
				mu.Lock()
				errs = append(errs, fmt.Sprintf("seat %s (%s): shell prompt did not become ready within 5s", s.Role, s.Session))
				mu.Unlock()
				return
			}

			if out, err := exec.Command(tmuxPath, "send-keys", "-l", "-t", exactPane, "--", "clear && "+s.Command).CombinedOutput(); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Sprintf("seat %s (%s): send-keys failed: %s", s.Role, s.Session, strings.TrimSpace(string(out))))
				mu.Unlock()
				return
			}
			time.Sleep(100 * time.Millisecond)
			if out, err := exec.Command(tmuxPath, "send-keys", "-t", exactPane, "Enter").CombinedOutput(); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Sprintf("seat %s (%s): Enter send failed: %s", s.Role, s.Session, strings.TrimSpace(string(out))))
				mu.Unlock()
				return
			}

			if strings.TrimSpace(s.CLI) == "" {
				return
			}
			startDeadline := time.Now().Add(12 * time.Second)
			var lastProbe seatLiveProbe
			for time.Now().Before(startDeadline) {
				lastProbe = probeTmuxSeat(tmuxPath, s.Session, s.ParentSession, s.Role, s.CLI)
				if lastProbe.Status == seatStatusAwaitingUser {
					mu.Lock()
					errs = append(errs, fmt.Sprintf("seat %s (%s): CLI %s awaits manual confirmation (%s)",
						s.Role, s.Session, s.CLI, lastProbe.Detail))
					mu.Unlock()
					return
				}
				if isSeatBootedStatus(lastProbe.Status) {
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
			mu.Lock()
			errs = append(errs, fmt.Sprintf("seat %s (%s): CLI %s failed to leave %s within 12s (%s)",
				s.Role, s.Session, s.CLI, lastProbe.Status, lastProbe.Detail))
			mu.Unlock()
		}(seat)
	}
	wg.Wait()
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// shellPromptReady checks ONLY the last non-empty line of capture-pane output so earlier
// MOTD banners or login messages can never false-trigger premature command injection.
func shellPromptReady(paneText string) bool {
	lines := strings.Split(paneText, "\n")
	lastNonEmpty := ""
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed := strings.TrimRight(lines[i], " \t\r")
		if trimmed != "" {
			lastNonEmpty = trimmed
			break
		}
	}
	if lastNonEmpty == "" {
		return false
	}
	last := lastNonEmpty[len(lastNonEmpty)-1]
	if last == '%' || last == '$' || last == '#' || last == '>' {
		return true
	}
	return strings.HasSuffix(lastNonEmpty, "❯") || strings.HasSuffix(lastNonEmpty, "➜")
}
