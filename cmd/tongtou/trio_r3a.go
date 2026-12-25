package main

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// paneSessionName resolves a tmux pane id to its session. Tests replace it.
var paneSessionName = func(tmuxPath, paneID string) (string, error) {
	if tmuxPath == "" || strings.TrimSpace(paneID) == "" {
		return "", errors.New("pane session lookup missing tmux")
	}
	out, err := exec.Command(tmuxPath, "display-message", "-p", "-t", paneID, "#{session_name}").Output()
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(string(out))
	if name == "" {
		return "", errors.New("empty pane session name")
	}
	return name, nil
}

func distinctReusedTargets(stateDir string, plan trioPlan) (map[string]string, error) {
	m, err := loadTrioManifestFromState(stateDir, plan.Session)
	if err != nil {
		return nil, err
	}
	targets := map[string]string{}
	for _, p := range m.Panes {
		targets[p.Role] = strings.TrimSpace(p.TmuxSession)
	}
	lead, a, b := targets["lead"], targets["deputy_a"], targets["deputy_b"]
	if lead == "" || a == "" || b == "" {
		return nil, errors.New("reused trio manifest is missing a seat target")
	}
	if lead == a || lead == b || a == b {
		return nil, errors.New("reused trio manifest does not name three distinct panes")
	}
	return targets, nil
}

func requireStartupChecks(checks []trioSeatCheck) error {
	if len(checks) != 3 {
		return errors.New("trio startup checks missing")
	}
	return nil
}

func launchFreshTmuxTrio(plan trioPlan, stateDirOverride string, rawMode, contMode bool, initialPrompt string) error {
	newOut, err := exec.Command(plan.TmuxPath, "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", plan.Session, "-c", plan.Worktree).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux new-session failed: %s", strings.TrimSpace(string(newOut)))
	}
	token := fmt.Sprintf("inst-%d", timeNowUnix())
	if err := stampTrioInstance(plan.TmuxPath, plan.Session, token); err != nil {
		return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, []string{plan.Session}, token))
	}
	cleanup := func() error {
		return rollbackCreatedTrioSessions(plan.TmuxPath, []string{plan.Session}, token)
	}
	fail := func(reason string) error {
		if cerr := cleanup(); cerr != nil {
			return errors.Join(errors.New(reason), cerr)
		}
		return errors.New(reason)
	}
	p0 := strings.TrimSpace(string(newOut))
	var stderr bytes.Buffer
	split1 := exec.Command(plan.TmuxPath, "split-window", "-h", "-l", "48%", "-P", "-F", "#{pane_id}", "-t", p0, "-c", plan.Worktree, wrapTmuxShellFallback(plan.Panes[1].Command))
	split1.Stderr = &stderr
	p1Raw, err := split1.Output()
	if err != nil {
		return fail("failed to split right-top reviewer pane: " + strings.TrimSpace(stderr.String()))
	}
	p1 := strings.TrimSpace(string(p1Raw))
	stderr.Reset()
	split2 := exec.Command(plan.TmuxPath, "split-window", "-v", "-l", "50%", "-P", "-F", "#{pane_id}", "-t", p1, "-c", plan.Worktree, wrapTmuxShellFallback(plan.Panes[2].Command))
	split2.Stderr = &stderr
	p2Raw, err := split2.Output()
	if err != nil {
		return fail("failed to split right-bottom reviewer pane: " + strings.TrimSpace(stderr.String()))
	}
	p2 := strings.TrimSpace(string(p2Raw))
	panesOut, err := exec.Command(plan.TmuxPath, "list-panes", "-t", "="+plan.Session).Output()
	if err != nil || len(strings.Split(strings.TrimSpace(string(panesOut)), "\n")) != 3 {
		return fail("post-launch verification failed: expected exact 3 panes")
	}
	subMap := map[string]string{"lead": p0, "deputy_a": p1, "deputy_b": p2}
	configureTmuxTrioLayout(plan.TmuxPath, plan, [3]string{p0, p1, p2})
	hold, pending := stageTrioLeadHold(plan, subMap, rawMode, contMode, initialPrompt)
	if respOut, rerr := exec.Command(plan.TmuxPath, "respawn-pane", "-k", "-t", p0, "-c", plan.Worktree, wrapTmuxShellFallback(hold)).CombinedOutput(); rerr != nil {
		return fail("failed to launch lead pane: " + strings.TrimSpace(string(respOut)))
	}
	_ = exec.Command(plan.TmuxPath, "select-pane", "-t", p0).Run()
	return finishTmuxTrioLead(plan, stateDirOverride, p0, pending, contMode, true, subMap, func(string) error {
		return cleanup()
	})
}
