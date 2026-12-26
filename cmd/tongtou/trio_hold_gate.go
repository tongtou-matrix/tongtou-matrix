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
		if target == "" || target == scope.SessionPrefix {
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
		if err := removeOwnedTrioSession(tmuxPath, session, token, ""); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func trioTaskPhaseName(session, token, task string) (string, error) {
	if !validTrioSessionRe.MatchString(session) {
		return "", errors.New("invalid trio session ID")
	}
	if strings.TrimSpace(task) == "" {
		return "", errors.New("delivery phase requires a task")
	}
	if !rollbackSessionRe.MatchString(token) {
		return "", errors.New("delivery phase requires an instance token")
	}
	sum := sha256.Sum256([]byte(task))
	return session + "-" + token + "-" + hex.EncodeToString(sum[:8]) + ".phase", nil
}

func trioPhasePath(stateDir, session, token, task string) (string, error) {
	name, err := trioTaskPhaseName(session, token, task)
	if err != nil {
		return "", err
	}
	root, err := resolveStateDir(stateDir)
	if err != nil {
		return "", err
	}
	dir := filepathJoinTrio(root)
	if err := privateDirectory(dir); err != nil {
		return "", err
	}
	return dir + "/" + name, nil
}

func claimTrioPhase(stateDir, session, token, task, phase string) error {
	path, err := trioPhasePath(stateDir, session, token, task)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return errors.New("ERR_NO_AUTO_RESEND: delivery may already have reached the seat")
		}
		return err
	}
	_, werr := f.Write([]byte(phase + "\n"))
	if err = joinClose(werr, f); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func writeTrioPhase(stateDir, session, token, task, phase string) error {
	path, err := trioPhasePath(stateDir, session, token, task)
	if err != nil {
		return err
	}
	return writeAtomicFile(path, []byte(phase+"\n"))
}

func readTrioPhase(stateDir, session, token, task string) (string, error) {
	if strings.TrimSpace(task) == "" {
		return "", nil
	}
	path, err := trioPhasePath(stateDir, session, token, task)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

func openITermTrio(plan trioPlan, stateDir, uuid string, raw, cont bool, task string) error {
	scope, err := bindPlanTargets(os.Getenv, plan.Session)
	if err != nil {
		return err
	}
	setup := newITermSetup(plan, stateDir, cont)
	var claim manifestClaim
	fail := func(cause error) error {
		return errors.Join(cause, claim.undo(), rollbackCreatedTrioSessions(plan.TmuxPath, setup.created, setup.token))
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
	setup.plan.Continue = setup.plan.Continue || setup.cont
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
	leadToken := setup.token
	if !setup.leadCreated {
		existing, rerr := readInstanceToken(setup.plan.TmuxPath, setup.targets["lead"])
		if rerr != nil {
			return fail(rerr)
		}
		leadToken = existing
	}
	if len(setup.created) > 0 {
		claim, err = publishTrioManifestClaim(stateDir, setup.plan, setup.targets)
		if err != nil {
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
	if err := deliverTrioLead(setup.plan, stateDir, setup.targets["lead"], pending, leadToken); err != nil {
		return fail(err)
	}
	if err := attachRecorded(setup.plan, stateDir, setup.targets["lead"], pending, leadToken); err != nil {
		return fail(err)
	}
	return nil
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
	out, err := controlOutput(exec.Command(plan.TmuxPath, "respawn-pane", "-k", "-t", tmuxExactPaneTarget(target), "-c", plan.Worktree, wrapTmuxShellFallback(cmd)), true)
	if err != nil {
		return fmt.Errorf("respawn %s: %w (%s)", target, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func timeNowUnix() int64 { return time.Now().UnixNano() }

func filepathJoinTrio(root string) string { return root + "/trio" }
