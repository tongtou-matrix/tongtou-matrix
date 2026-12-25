package main

import (
	"crypto/sha256"
	"encoding/hex"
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
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	sessionArg = strings.TrimSpace(sessionArg)
	scope, err := resolveFirstTurnVerifyScope(getenv)
	if err != nil {
		return "", err
	}
	if scope.Mode == firstTurnBound {
		if sessionArg == "" {
			return scope.SessionPrefix, nil
		}
		if sessionArg != scope.SessionPrefix {
			return "", fmt.Errorf("ERR_CROSS_WINDOW_BLOCKED: first-turn conflict: prefix %q does not match target %q", scope.SessionPrefix, sessionArg)
		}
		return sessionArg, nil
	}
	if sessionArg != "" {
		return sessionArg, nil
	}
	return "", errors.New("missing trio session (run inside a 'tongtou trio' pane or pass --session)")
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
			return errors.New("cross-window: no controlled targets")
		}
		for role, target := range targets {
			target = strings.TrimSpace(target)
			if target == "" {
				return fmt.Errorf("cross-window: %s target is empty", role)
			}
			if isTmuxPaneID(target) {
				if !paneInTargets(targets, target) {
					return fmt.Errorf("cross-window: %s pane %q is outside controlled targets", role, target)
				}
				name, err := paneSessionName(plan.TmuxPath, target)
				if err != nil {
					return fmt.Errorf("cross-window: %s pane %q session lookup failed: %w", role, target, err)
				}
				if name != plan.Session && !strings.HasPrefix(name, plan.Session+"-") {
					return fmt.Errorf("cross-window: %s pane %q session %q is outside %q", role, target, name, plan.Session)
				}
				continue
			}
			if target == plan.Session || strings.HasPrefix(target, plan.Session+"-") {
				continue
			}
			return fmt.Errorf("cross-window: %s target %q is outside %q", role, target, plan.Session)
		}
		return nil
	}
}

func paneInTargets(targets map[string]string, pane string) bool {
	for _, target := range targets {
		if target == pane {
			return true
		}
	}
	return false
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
		if token == "" {
			errs = append(errs, fmt.Errorf("refuse rollback of %q without instance token", session))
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

func trioTaskPhaseName(session, task string) (string, error) {
	if !validTrioSessionRe.MatchString(session) {
		return "", errors.New("invalid trio session ID")
	}
	if strings.TrimSpace(task) == "" {
		return "", errors.New("delivery phase requires a task")
	}
	sum := sha256.Sum256([]byte(task))
	return session + "-" + hex.EncodeToString(sum[:8]) + ".phase", nil
}

func writeTrioPhase(stateDir, session, task, phase string) error {
	name, err := trioTaskPhaseName(session, task)
	if err != nil {
		return err
	}
	root, err := resolveStateDir(stateDir)
	if err != nil {
		return err
	}
	dir := filepathJoinTrio(root)
	if err := privateDirectory(dir); err != nil {
		return err
	}
	return writeAtomicFile(dir+"/"+name, []byte(phase+"\n"))
}

func readTrioPhase(stateDir, session, task string) (string, error) {
	if strings.TrimSpace(task) == "" {
		return "", nil
	}
	name, err := trioTaskPhaseName(session, task)
	if err != nil {
		return "", err
	}
	root, err := resolveStateDir(stateDir)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepathJoinTrio(root) + "/" + name)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

func writeTrioConnectPhase(stateDir, session, phase string) error {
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
	return writeAtomicFile(dir+"/"+session+"-connect.phase", []byte(phase+"\n"))
}

func openITermTrio(plan trioPlan, stateDir, uuid string, raw, cont bool, task string) error {
	scope, err := bindPlanTargets(os.Getenv, plan.Session)
	if err != nil {
		return err
	}
	setup := newITermSetup(plan, stateDir, cont)
	fail := func(cause error) error {
		return errors.Join(cause, rollbackCreatedTrioSessions(plan.TmuxPath, setup.created, setup.token))
	}
	top, err := setup.prepare(1)
	if err != nil {
		return fail(err)
	}
	bot, err := setup.prepare(2)
	if err != nil {
		return fail(err)
	}
	if _, err = setup.prepare(0); err != nil {
		return fail(err)
	}
	pending, err := setup.bootHold(raw, task)
	if err != nil {
		return fail(err)
	}
	if setup.leadCreated {
		pending = reportColdResume(setup.plan, stateDir, setup.plan.Panes[0], cont, pending)
	}
	if scope.Mode != firstTurnSkip {
		if err := crossWindowForPlan(setup.plan, setup.targets)(); err != nil {
			return fail(err)
		}
	}
	checks, err := waitAndVerifyPlan(setup.plan, setup.targets, 12*time.Second)
	if err != nil {
		return fail(err)
	}
	if err := requireStartupChecks(checks); err != nil {
		return fail(err)
	}
	if len(setup.created) > 0 {
		if err := publishTrioManifest(stateDir, setup.plan, setup.targets); err != nil {
			return fail(err)
		}
	}
	if err := splitITermSeats(uuid, top, bot); err != nil {
		return fail(err)
	}
	showITermTitle(setup.plan)
	if !cont && !raw && strings.TrimSpace(task) == "" {
		fmt.Fprintln(os.Stdout, formatTrioStartupBanner(setup.plan, checks, nil))
	}
	if err := deliverTrioLead(setup.plan, stateDir, setup.targets["lead"], pending); err != nil {
		return err
	}
	return attachRecorded(setup.plan, stateDir, setup.targets["lead"])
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
	info, statErr := os.Lstat(path)
	if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	var old []byte
	if statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("refuse to read trio manifest %s: not a regular file", path)
		}
		readOld, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		old = readOld
	}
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
	info, err := os.Lstat(path)
	if err != nil {
		return errors.Join(cause, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.Join(cause, fmt.Errorf("refuse restore of %s: not a regular file", path))
	}
	if werr := writeAtomicFile(path, old); werr != nil {
		return errors.Join(cause, werr)
	}
	return cause
}
