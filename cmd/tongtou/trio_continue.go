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

func tmuxLive3PaneSession(tmuxPath, session string) bool {
	if tmuxPath == "" || strings.TrimSpace(session) == "" {
		return false
	}
	target := "=" + strings.TrimSpace(session)
	if err := exec.Command(tmuxPath, "has-session", "-t", target).Run(); err != nil {
		return false
	}
	out, err := exec.Command(tmuxPath, "list-panes", "-t", target, "-F", "#{pane_id}").Output()
	if err != nil {
		return false
	}
	count := 0
	for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(ln) != "" {
			count++
		}
	}
	return count == 3
}

func applyContinueToPlan(stateDirOverride string, plan *trioPlan) (reusedLive bool) {
	return applyContinueToPlanWithOpts(stateDirOverride, plan, trioContinueOpts{})
}

// applyContinueToPlanWithOpts rewrites all 3 seat launch commands to resume their last persisted sessions,
// preserves explicit --session / CLI overrides, restores previous CLIs when unspecified, and reuses
// genuinely live tmux sessions without crashing on duplicate session names or bare shells.
func applyContinueToPlanWithOpts(stateDirOverride string, plan *trioPlan, opts trioContinueOpts) (reusedLive bool) {
	var prev *trioSessionManifest
	if opts.ExplicitSession {
		if m, err := loadTrioManifestFromState(stateDirOverride, plan.Session); err == nil {
			prev = &m
		}
	} else {
		if m := findLatestWorktreeManifest(stateDirOverride, plan.Worktree); m != nil {
			prev = m
			plan.Session = m.Session
		}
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
					if prov, cmdStr, instCmd, err := trioSeatCommand(cliName, plan.Session, role); err == nil {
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
			if tmuxLive3PaneSession(tmuxBin, plan.Session) {
				reusedLive = true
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
			if isSeatLiveStatus(probeA.Status) && isSeatLiveStatus(probeB.Status) {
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
	return reusedLive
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
				capOut, err := exec.Command(tmuxPath, "capture-pane", "-p", "-t", exactSess).Output()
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

			if out, err := exec.Command(tmuxPath, "send-keys", "-l", "-t", exactSess, "--", "clear && "+s.Command).CombinedOutput(); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Sprintf("seat %s (%s): send-keys failed: %s", s.Role, s.Session, strings.TrimSpace(string(out))))
				mu.Unlock()
				return
			}
			time.Sleep(100 * time.Millisecond)
			if out, err := exec.Command(tmuxPath, "send-keys", "-t", exactSess, "Enter").CombinedOutput(); err != nil {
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
				if isSeatLiveStatus(lastProbe.Status) {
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
