package main

import (
	"bytes"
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

func planRosterSessions(plan trioPlan, targets map[string]string) (map[string]bool, error) {
	allow := map[string]bool{}
	session := strings.TrimSpace(plan.Session)
	if session != "" {
		allow[session] = true
		if plan.Continue {
			allow[session+"-a"] = true
			allow[session+"-b"] = true
		}
		for _, pane := range plan.Panes {
			role := strings.ReplaceAll(strings.TrimSpace(pane.Role), "_", "-")
			if role != "" {
				allow[session+"-"+role] = true
			}
			if cli := strings.ToLower(strings.TrimSpace(pane.CLI)); cli != "" {
				allow[session+"-"+cli] = true
			}
		}
	}
	seen := map[string]string{}
	for _, pane := range plan.Panes {
		target := strings.TrimSpace(targets[pane.Role])
		if target == "" {
			return nil, fmt.Errorf("cross-window: %s target is missing", pane.Role)
		}
		if prev, ok := seen["p:"+target]; ok {
			return nil, fmt.Errorf("cross-window: %s and %s share pane %q", prev, pane.Role, target)
		}
		seen["p:"+target] = pane.Role
		if isTmuxPaneID(target) {
			if _, err := paneSessionName(plan.TmuxPath, target); err != nil {
				return nil, fmt.Errorf("cross-window: %s pane %q session lookup failed: %w", pane.Role, target, err)
			}
			continue
		}
		if prev, ok := seen["s:"+target]; ok {
			return nil, fmt.Errorf("cross-window: %s and %s share session %q", prev, pane.Role, target)
		}
		seen["s:"+target] = pane.Role
	}
	return allow, nil
}

func crossWindowForPlan(plan trioPlan, targets map[string]string) func() error {
	return func() error {
		if len(targets) == 0 {
			return errors.New("cross-window: no controlled targets")
		}
		allow, err := planRosterSessions(plan, targets)
		if err != nil {
			return err
		}
		for role, target := range targets {
			target = strings.TrimSpace(target)
			if target == "" {
				return fmt.Errorf("cross-window: %s target is empty", role)
			}
			name := target
			if isTmuxPaneID(target) {
				resolved, err := paneSessionName(plan.TmuxPath, target)
				if err != nil {
					return fmt.Errorf("cross-window: %s pane %q session lookup failed: %w", role, target, err)
				}
				name = resolved
			}
			if !allow[name] {
				return fmt.Errorf("cross-window: %s target %q session %q is outside the plan roster", role, target, name)
			}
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

func readTrioConnectPhase(stateDir, session string) (string, error) {
	if !validTrioSessionRe.MatchString(session) {
		return "", errors.New("invalid trio session ID")
	}
	root, err := resolveStateDir(stateDir)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepathJoinTrio(root) + "/" + session + "-connect.phase")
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
	var claim manifestClaim
	if len(setup.created) > 0 {
		claim, err = publishTrioManifestClaim(stateDir, setup.plan, setup.targets)
		if err != nil {
			return fail(err)
		}
	}
	if err := splitITermSeats(uuid, top, bot); err != nil {
		return errors.Join(fail(err), claim.undo())
	}
	showITermTitle(setup.plan)
	if !cont && !raw && strings.TrimSpace(task) == "" {
		fmt.Fprintln(os.Stdout, formatTrioStartupBanner(setup.plan, checks, nil))
	}
	leadToken := setup.token
	if !setup.leadCreated {
		existing, rerr := readInstanceToken(setup.plan.TmuxPath, setup.targets["lead"])
		if rerr != nil {
			return fail(rerr)
		}
		leadToken = existing
	}
	if err := deliverTrioLead(setup.plan, stateDir, setup.targets["lead"], pending, leadToken); err != nil {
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

type manifestClaim struct {
	path    string
	old     []byte
	written []byte
}

func (c manifestClaim) undo() error {
	if c.path == "" {
		return nil
	}
	info, err := os.Lstat(c.path)
	if err != nil {
		if os.IsNotExist(err) && len(c.old) == 0 {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refuse to undo manifest %s: not a regular file", c.path)
	}
	cur, err := os.ReadFile(c.path)
	if err != nil {
		return err
	}
	if !bytes.Equal(cur, c.written) {
		return fmt.Errorf("refuse to undo manifest %s: not this round's bytes", c.path)
	}
	if len(c.old) == 0 {
		return os.Remove(c.path)
	}
	return writeAtomicFile(c.path, c.old)
}

func publishTrioManifest(dir string, plan trioPlan, targets map[string]string) error {
	_, err := publishTrioManifestClaim(dir, plan, targets)
	return err
}

func publishTrioManifestClaim(dir string, plan trioPlan, targets map[string]string) (manifestClaim, error) {
	root, err := resolveStateDir(dir)
	if err != nil {
		return manifestClaim{}, err
	}
	path := filepathJoinTrio(root) + "/" + plan.Session + ".json"
	info, statErr := os.Lstat(path)
	if statErr != nil && !os.IsNotExist(statErr) {
		return manifestClaim{}, statErr
	}
	var old []byte
	if statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return manifestClaim{}, fmt.Errorf("refuse to read trio manifest %s: not a regular file", path)
		}
		readOld, rerr := os.ReadFile(path)
		if rerr != nil {
			return manifestClaim{}, rerr
		}
		old = readOld
	}
	if err := saveTrioManifestWithState(dir, plan, targets); err != nil {
		return manifestClaim{}, restoreTrioManifest(path, old, err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		return manifestClaim{}, restoreTrioManifest(path, old, err)
	}
	if _, err := readTrioManifestFile(path, plan.Session); err != nil {
		return manifestClaim{}, restoreTrioManifest(path, old, err)
	}
	return manifestClaim{path: path, old: old, written: written}, nil
}

func killFreshTrioSession(tmuxPath, session string) error {
	if tmuxPath == "" || !rollbackSessionRe.MatchString(session) {
		return fmt.Errorf("refuse cleanup of unsafe name %q", session)
	}
	out, err := exec.Command(tmuxPath, "kill-session", "-t", "="+session).CombinedOutput()
	if err != nil {
		return fmt.Errorf("kill fresh %s: %w (%s)", session, err, strings.TrimSpace(string(out)))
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
