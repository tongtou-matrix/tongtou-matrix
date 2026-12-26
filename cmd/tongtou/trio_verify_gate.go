package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
)

type firstTurnMode int

const (
	firstTurnSkip firstTurnMode = iota
	firstTurnBound
)

type firstTurnScope struct {
	Mode          firstTurnMode
	SessionPrefix string
	Source        string
}

func resolveFirstTurnVerifyScope(getenv func(string) string) (firstTurnScope, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	taskRaw := getenv("GROK_WINDOW_TASK")
	busRaw := getenv("TONGTOU_BUS_SESSION")
	task, taskErr := normalizeBoundID("GROK_WINDOW_TASK", taskRaw)
	bus, busErr := normalizeBoundID("TONGTOU_BUS_SESSION", busRaw)
	if taskErr != nil {
		return firstTurnScope{}, taskErr
	}
	if busErr != nil {
		return firstTurnScope{}, busErr
	}
	switch {
	case task == "" && bus == "":
		return firstTurnScope{Mode: firstTurnSkip}, nil
	case task != "" && bus != "" && task != bus:
		return firstTurnScope{}, errors.New("first-turn conflict: GROK_WINDOW_TASK and TONGTOU_BUS_SESSION disagree")
	case task != "":
		return firstTurnScope{Mode: firstTurnBound, SessionPrefix: task, Source: "GROK_WINDOW_TASK"}, nil
	default:
		return firstTurnScope{Mode: firstTurnBound, SessionPrefix: bus, Source: "TONGTOU_BUS_SESSION"}, nil
	}
}

func normalizeBoundID(name, raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw {
		return "", fmt.Errorf("%s is empty or padded", name)
	}
	if !validTrioSessionRe.MatchString(trimmed) {
		return "", fmt.Errorf("%s contains illegal characters", name)
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", fmt.Errorf("%s contains illegal characters", name)
		}
	}
	return trimmed, nil
}

// runTrioDeliveryGate runs factory verification, then an optional cross-window
// probe, and only then deliver and attach. Conflict and verify failures roll
// back only the sessions this round created.
func runTrioDeliveryGate(scope firstTurnScope, scopeErr error, crossWindow func() error, factory func() error, deliver func() error, attach func() error, rollback func() error) error {
	fail := func(err error) error {
		if rollback == nil {
			return err
		}
		if rerr := rollback(); rerr != nil {
			return errors.Join(err, rerr)
		}
		return err
	}
	if scopeErr != nil {
		return fail(scopeErr)
	}
	if factory != nil {
		if err := factory(); err != nil {
			return fail(err)
		}
	}
	if scope.Mode != firstTurnSkip && crossWindow != nil {
		if err := crossWindow(); err != nil {
			return fail(err)
		}
	}
	if deliver != nil {
		if err := deliver(); err != nil {
			return fail(err)
		}
	}
	if attach == nil {
		return nil
	}
	if err := attach(); err != nil {
		return fail(err)
	}
	return nil
}

func finishReusedTrioLead(plan trioPlan, stateDir string, raw bool, prompt string) error {
	plan.Continue = true
	scope, scopeErr := bindPlanTargets(os.Getenv, plan.Session)
	if scopeErr != nil {
		return scopeErr
	}
	targets, err := distinctReusedTargets(stateDir, plan)
	if err != nil {
		return err
	}
	if err := planRosterSessions(plan, targets); err != nil {
		return err
	}
	var checks []trioSeatCheck
	return runTrioDeliveryGate(scope, scopeErr, crossWindowForPlan(plan, targets), func() error {
		var err error
		checks, err = waitAndVerifyPlan(plan, targets, 12*time.Second)
		if err != nil {
			return err
		}
		return requireStartupChecks(checks)
	}, func() error {
		if err := requireStartupChecks(checks); err != nil {
			return err
		}
		return reattachTrioLead(plan, stateDir, raw, prompt)
	}, nil, nil)
}

func finishTmuxTrioLead(plan trioPlan, stateDir, lead, pending, token string, cont bool, created bool, targets map[string]string, rollback func(string) error) error {
	plan.Continue = plan.Continue || cont
	scope, scopeErr := bindPlanTargets(os.Getenv, plan.Session)
	var checks []trioSeatCheck
	var claim manifestClaim
	return runTrioDeliveryGate(scope, scopeErr, crossWindowForPlan(plan, targets), func() error {
		var err error
		checks, err = waitAndVerifyPlan(plan, targets, 12*time.Second)
		if err != nil {
			return err
		}
		return requireStartupChecks(checks)
	}, func() error {
		if err := requireStartupChecks(checks); err != nil {
			return err
		}
		if created {
			var err error
			claim, err = publishTrioManifestClaim(stateDir, plan, targets)
			if err != nil {
				return err
			}
		}
		for _, pane := range plan.Panes[1:] {
			reportColdResume(plan, stateDir, pane, cont, "")
		}
		pending = reportColdResume(plan, stateDir, plan.Panes[0], cont, pending)
		return deliverTrioLead(plan, stateDir, lead, pending, token)
	}, func() error {
		return attachRecorded(plan, stateDir, plan.Session, pending, token)
	}, func() error {
		err := claim.undo()
		if created && rollback != nil {
			err = errors.Join(err, rollback(""))
		}
		return err
	})
}

func attachRecorded(plan trioPlan, stateDir, target, task, token string) error {
	err := attachTmuxSession(plan.TmuxPath, target)
	if task == "" {
		return err
	}
	phase := "attached"
	if err != nil {
		phase = "connect_failed"
	}
	return errors.Join(err, writeTrioPhase(stateDir, plan.Session, token, task, phase))
}
