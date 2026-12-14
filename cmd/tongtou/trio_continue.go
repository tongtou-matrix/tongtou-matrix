package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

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

// applyContinueToPlan rewrites all 3 seat launch commands to resume their last persisted sessions,
// and reuses any still-running background tmux session ID for this worktree when available.
func applyContinueToPlan(stateDirOverride string, plan *trioPlan) (reusedLiveDeputies bool) {
	if prev := findLatestWorktreeManifest(stateDirOverride, plan.Worktree); prev != nil {
		plan.Session = prev.Session
		tmuxBin := plan.TmuxPath
		if tmuxBin != "" && len(prev.Panes) == 3 {
			sA, sB := prev.Panes[1].TmuxSession, prev.Panes[2].TmuxSession
			if sA != "" && sB != "" &&
				exec.Command(tmuxBin, "has-session", "-t", sA).Run() == nil &&
				exec.Command(tmuxBin, "has-session", "-t", sB).Run() == nil {
				reusedLiveDeputies = true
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
	return reusedLiveDeputies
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
		if err != nil || m.Worktree != worktree {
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
