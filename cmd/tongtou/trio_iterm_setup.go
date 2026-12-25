package main

import (
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

// Track only new sessions. Continued live sessions keep their original
// roster metadata, and an all-live reattach never republishes a manifest.
type iTermSetup struct {
	plan        trioPlan
	dir         string
	cont        bool
	targets     map[string]string
	created     []string
	deputies    []trioDeferredSeat
	leadCreated bool
	token       string
	previous    trioSessionManifest
}

func newITermSetup(plan trioPlan, dir string, cont bool) *iTermSetup {
	plan.Panes = slices.Clone(plan.Panes)
	setup := &iTermSetup{
		plan: plan, dir: dir, cont: cont, targets: make(map[string]string),
		token: fmt.Sprintf("inst-%d", timeNowUnix()),
	}
	if cont {
		setup.previous, _ = loadTrioManifestFromState(dir, plan.Session)
	}
	return setup
}

func (s *iTermSetup) rollback() {
	_ = rollbackCreatedTrioSessions(s.plan.TmuxPath, s.created, s.token)
}

func (s *iTermSetup) prepare(i int) (string, error) {
	p := &s.plan.Panes[i]
	target := s.plan.Session + "-" + strings.ReplaceAll(p.Role, "_", "-")
	prev := trioTargetPane(s.previous, p.Role)
	// Preserve old per-deputy names only on a verified, live continuation.
	if s.cont && p.Role != "lead" && prev.TmuxSession != "" && validTrioSessionRe.MatchString(prev.TmuxSession) &&
		prev.TmuxSession != target && tmuxTargetAlive(s.plan.TmuxPath, prev.TmuxSession) {
		target = prev.TmuxSession
	}
	cmd, created, err := prepareITermTmuxSeat(s.plan.TmuxPath, s.plan.Session, target, s.plan.Worktree, *p, s.cont, true, nil, nil)
	if err != nil {
		return "", err
	}
	s.targets[p.Role] = target
	if created {
		if err := stampTrioInstance(s.plan.TmuxPath, target, s.token); err != nil {
			return "", errors.Join(err, killFreshTrioSession(s.plan.TmuxPath, target))
		}
		s.created = append(s.created, target)
		if i == 0 {
			s.leadCreated = true
		} else {
			reportColdResume(s.plan, s.dir, *p, s.cont, "")
			s.deputies = append(s.deputies, trioDeferredSeat{
				ParentSession: s.plan.Session, Role: p.Role, CLI: p.CLI, Session: target, Command: p.Command,
			})
		}
	} else {
		if prev.TmuxSession != target || prev.CLI != p.CLI {
			return "", errors.New("ERR_SESSION_CONFLICT: live seat lacks matching manifest")
		}
		p.trioRosterInfo = prev.trioRosterInfo
		p.Command = prev.Command
	}
	return cmd, nil
}

func (s *iTermSetup) startLead(raw bool, task string) (string, error) {
	cmd, pending := tmuxTrioLeadCommand(s.plan, s.targets, raw, s.cont, task)
	if !s.leadCreated {
		return pending, nil
	}
	out, err := exec.Command(s.plan.TmuxPath, "respawn-pane", "-k", "-t", tmuxExactPaneTarget(s.targets["lead"]),
		"-c", s.plan.Worktree, wrapTmuxShellFallback(cmd)).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("start lead: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return reportColdResume(s.plan, s.dir, s.plan.Panes[0], s.cont, pending), nil
}

func (s *iTermSetup) publish() error {
	if len(s.created) == 0 {
		return nil
	}
	if err := saveTrioManifestWithState(s.dir, s.plan, s.targets); err != nil {
		return fmt.Errorf("failed to save trio session manifest: %w", err)
	}
	// Past publication a submitted task might already have side effects.
	s.created = nil
	return nil
}
