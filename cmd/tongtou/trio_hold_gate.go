package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var rollbackSessionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{1,80}$`)

func bindPlanTargets(getenv func(string) string, targets ...string) (firstTurnScope, error) {
	scope, err := resolveFirstTurnVerifyScope(getenv)
	if err != nil {
		return scope, err
	}
	if scope.Mode == firstTurnSkip {
		return scope, nil
	}
	for _, target := range targets {
		target = strings.TrimSpace(target)
		if target == "" || target == scope.SessionPrefix || strings.HasPrefix(target, scope.SessionPrefix+"-") {
			continue
		}
		return scope, fmt.Errorf("first-turn conflict: prefix %q does not match target %q", scope.SessionPrefix, target)
	}
	return scope, nil
}

func bindDispatchSession(getenv func(string) string, sessionArg string) (string, error) {
	sessionArg = strings.TrimSpace(sessionArg)
	scope, err := bindPlanTargets(getenv, sessionArg)
	if err != nil {
		if strings.Contains(err.Error(), "does not match target") {
			return "", fmt.Errorf("ERR_CROSS_WINDOW_BLOCKED: %w", err)
		}
		return "", err
	}
	if sessionArg != "" {
		return sessionArg, nil
	}
	if scope.Source == "TONGTOU_BUS_SESSION" {
		return scope.SessionPrefix, nil
	}
	bus := strings.TrimSpace(getenv("TONGTOU_BUS_SESSION"))
	if bus == "" {
		return "", errors.New("missing trio session (run inside a 'tongtou trio' pane or pass --session)")
	}
	return bus, nil
}

func stageTrioLeadHold(plan trioPlan, subMap map[string]string, raw, cont bool, initial string) (string, string) {
	hold, _ := tmuxTrioLeadCommand(plan, subMap, raw, cont, "")
	task := strings.TrimSpace(initial)
	if task == "" {
		return hold, ""
	}
	if !raw {
		task = buildTrioLeadBriefWithPrompt(plan, subMap, task)
	}
	return hold, task
}

func crossWindowForPlan(plan trioPlan, targets map[string]string) func() error {
	return func() error {
		if len(targets) == 0 {
			targets = map[string]string{"lead": plan.Session}
		}
		for role, target := range targets {
			if target == "" || target == plan.Session || strings.HasPrefix(target, plan.Session+"-") || isTmuxPaneID(target) {
				continue
			}
			return fmt.Errorf("cross-window: %s target %q is outside %q", role, target, plan.Session)
		}
		return nil
	}
}

func rollbackCreatedTrioSessions(tmuxPath string, sessions []string, token string) error {
	var errs []error
	if tmuxPath == "" {
		return errors.New("rollback missing tmux binary")
	}
	for _, session := range sessions {
		if !rollbackSessionRe.MatchString(session) {
			errs = append(errs, fmt.Errorf("refuse rollback of unsafe name %q", session))
			continue
		}
		if token != "" {
			out, err := exec.Command(tmuxPath, "show-options", "-v", "-t", tmuxExactPaneTarget(session), "@tongtou_instance").Output()
			if err != nil || strings.TrimSpace(string(out)) != token {
				errs = append(errs, fmt.Errorf("refuse rollback of %q: instance token mismatch", session))
				continue
			}
		}
		if out, err := exec.Command(tmuxPath, "kill-session", "-t", "="+session).CombinedOutput(); err != nil {
			errs = append(errs, fmt.Errorf("kill %s: %w (%s)", session, err, strings.TrimSpace(string(out))))
		}
	}
	return errors.Join(errs...)
}

func stampTrioInstance(tmuxPath, target, token string) error {
	if tmuxPath == "" || target == "" || token == "" {
		return errors.New("instance stamp missing")
	}
	out, err := exec.Command(tmuxPath, "set-option", "-t", tmuxExactPaneTarget(target), "@tongtou_instance", token).CombinedOutput()
	if err != nil {
		return fmt.Errorf("stamp instance %s: %w (%s)", target, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeTrioPhase(stateDir, session, phase string) error {
	if !validTrioSessionRe.MatchString(session) {
		return errors.New("invalid trio session ID")
	}
	root, err := resolveStateDir(stateDir)
	if err != nil {
		return err
	}
	dir := filepathJoinTrio(root)
	if err := privateDirectory(dir); err != nil {
		return err
	}
	return writeAtomicFile(dir+"/"+session+".phase", []byte(phase+"\n"))
}

func readTrioPhase(stateDir, session string) string {
	root, err := resolveStateDir(stateDir)
	if err != nil || !validTrioSessionRe.MatchString(session) {
		return ""
	}
	raw, err := os.ReadFile(filepathJoinTrio(root) + "/" + session + ".phase")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func openITermTrio(plan trioPlan, stateDir, uuid string, raw, cont bool, task string) error {
	if _, err := bindPlanTargets(os.Getenv, plan.Session); err != nil {
		return err
	}
	setup := newITermSetup(plan, stateDir, cont)
	top, err := setup.prepare(1)
	if err != nil {
		return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, setup.created, ""))
	}
	bot, err := setup.prepare(2)
	if err != nil {
		return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, setup.created, ""))
	}
	if _, err = setup.prepare(0); err != nil {
		return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, setup.created, ""))
	}
	token := fmt.Sprintf("inst-%d", timeNowUnix())
	for _, session := range setup.created {
		if err := stampTrioInstance(plan.TmuxPath, session, token); err != nil {
			return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, setup.created, ""))
		}
	}
	pending, err := setup.bootHold(raw, task)
	if err != nil {
		return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, setup.created, token))
	}
	if err := waitAndVerifyPlan(plan, setup.targets, 12*time.Second); err != nil {
		return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, setup.created, token))
	}
	if err := splitITermSeats(uuid, top, bot); err != nil {
		return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, setup.created, token))
	}
	created := append([]string(nil), setup.created...)
	showITermTitle(plan)
	return finishITermTrioLead(plan, stateDir, setup.targets["lead"], pending, cont, raw, task, created, setup.targets, token)
}

func (s *iTermSetup) bootHold(raw bool, task string) (string, error) {
	hold, pending := stageTrioLeadHold(s.plan, s.targets, raw, s.cont, task)
	if s.leadCreated {
		if err := respawnPane(s.plan, s.targets["lead"], hold); err != nil {
			return "", err
		}
	}
	for _, deputy := range s.deputies {
		if err := respawnPane(s.plan, deputy.Session, deputy.Command); err != nil {
			return "", err
		}
	}
	return pending, nil
}

func respawnPane(plan trioPlan, target, cmd string) error {
	out, err := exec.Command(plan.TmuxPath, "respawn-pane", "-k", "-t", tmuxExactPaneTarget(target), "-c", plan.Worktree, wrapTmuxShellFallback(cmd)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("respawn %s: %w (%s)", target, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func timeNowUnix() int64 { return time.Now().UnixNano() }

func filepathJoinTrio(root string) string { return root + "/trio" }

func publishTrioManifest(dir string, plan trioPlan, targets map[string]string) error {
	root, err := resolveStateDir(dir)
	if err != nil {
		return err
	}
	path := filepathJoinTrio(root) + "/" + plan.Session + ".json"
	old, _ := os.ReadFile(path)
	if err := saveTrioManifestWithState(dir, plan, targets); err != nil {
		return restoreTrioManifest(path, old, err)
	}
	if _, err := readTrioManifestFile(path, plan.Session); err != nil {
		return restoreTrioManifest(path, old, err)
	}
	return nil
}

func restoreTrioManifest(path string, old []byte, cause error) error {
	if len(old) == 0 {
		if rerr := os.Remove(path); rerr != nil && !os.IsNotExist(rerr) {
			return errors.Join(cause, rerr)
		}
		return cause
	}
	if werr := writeAtomicFile(path, old); werr != nil {
		return errors.Join(cause, werr)
	}
	return cause
}
