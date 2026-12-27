package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Resolve the logical session before any terminal lookup. A bound continuation
// must not fall back to whichever other session was used most recently.
func selectContinueManifest(dir string, plan *trioPlan, explicit bool) (*trioSessionManifest, error) {
	scope, err := resolveFirstTurnVerifyScope(os.Getenv)
	if err != nil {
		return nil, err
	}
	if !explicit && scope.Mode == firstTurnSkip {
		m := findLatestWorktreeManifest(dir, plan.Worktree)
		if m != nil {
			plan.Session = m.Session
		}
		return m, nil
	}
	if !explicit {
		plan.Session = scope.SessionPrefix
	}
	if _, err := bindPlanTargets(os.Getenv, plan.Session); err != nil {
		return nil, err
	}
	m, err := loadTrioManifestFromState(dir, plan.Session)
	if err != nil {
		return nil, fmt.Errorf("ERR_SESSION_NOT_FOUND: %w", err)
	}
	if !sameWorktreePath(m.Worktree, plan.Worktree) {
		return nil, fmt.Errorf("ERR_WORKTREE_MISMATCH: session %q belongs to worktree %q, not current %q", m.Session, m.Worktree, plan.Worktree)
	}
	return &m, nil
}

func rosterAliasError(role, name string) error {
	return fmt.Errorf("cross-window: %s session %q is outside its roster", role, name)
}

func rosterAlias(plan trioPlan, pane trioPanePlan, name string, sharedPane bool) bool {
	if !validTrioSessionRe.MatchString(plan.Session) || !rollbackSessionRe.MatchString(name) {
		return false
	}
	if name == plan.Session {
		return pane.Role == "lead" || sharedPane
	}
	base := plan.Session + "-"
	if name == base+strings.ReplaceAll(pane.Role, "_", "-") {
		return true
	}
	if name == base+"a" || name == base+"b" {
		return plan.Continue && ((pane.Role == "deputy_a" && name == base+"a") ||
			(pane.Role == "deputy_b" && name == base+"b"))
	}
	return pane.CLI != "" && name == base+strings.ToLower(pane.CLI)
}

func continuedDeputies(plan trioPlan, prev *trioSessionManifest) (string, string, error) {
	targets := [2]string{plan.Session + "-a", plan.Session + "-b"}
	for i, pane := range plan.Panes[1:] {
		if prev != nil {
			if target := trioTargetPane(*prev, pane.Role).TmuxSession; target != "" {
				targets[i] = target
			}
		}
		if !rosterAlias(plan, pane, targets[i], false) {
			return "", "", rosterAliasError(pane.Role, targets[i])
		}
	}
	if targets[0] == targets[1] {
		return "", "", errors.New("cross-window: duplicate deputy target")
	}
	return targets[0], targets[1], nil
}

func planRosterSessions(plan trioPlan, targets map[string]string) error {
	if len(targets) == 0 {
		return errors.New("cross-window: no controlled targets")
	}
	seen := make(map[string]string)
	for _, pane := range plan.Panes {
		target := targets[pane.Role]
		if target == "" || strings.TrimSpace(target) != target {
			return fmt.Errorf("cross-window: %s target missing or padded", pane.Role)
		}
		if prev, ok := seen[target]; ok {
			return fmt.Errorf("cross-window: %s and %s share target %q", prev, pane.Role, target)
		}
		seen[target] = pane.Role
		name := target
		shared := isTmuxPaneID(target)
		if shared {
			var err error
			name, err = paneSessionName(plan.TmuxPath, target)
			if err != nil {
				return fmt.Errorf("cross-window: %s pane %q session lookup failed: %w", pane.Role, target, err)
			}
		}
		if !rosterAlias(plan, pane, name, shared) {
			return rosterAliasError(pane.Role, name)
		}
	}
	if len(seen) != len(targets) {
		return errors.New("cross-window: target lookup outside the plan roster")
	}
	return nil
}

func crossWindowForPlan(plan trioPlan, targets map[string]string) func() error {
	return func() error { return planRosterSessions(plan, targets) }
}
