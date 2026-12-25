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
			return err
		}
	}
	if attach == nil {
		return nil
	}
	return attach()
}

func finishITermTrioLead(plan trioPlan, stateDir, target, pending string, cont, raw bool, prompt string, created []string, targets map[string]string, token string) error {
	plan.Continue = plan.Continue || cont
	scope, scopeErr := bindPlanTargets(os.Getenv, plan.Session)
	var checks []trioSeatCheck
	return runTrioDeliveryGate(scope, scopeErr, crossWindowForPlan(plan, targets), func() error {
		var err error
		checks, err = waitAndVerifyPlan(plan, targets, 12*time.Second)
		if err != nil {
			return err
		}
		if err := requireStartupChecks(checks); err != nil {
			return err
		}
		return nil
	}, func() error {
		if err := requireStartupChecks(checks); err != nil {
			return err
		}
		if len(created) > 0 {
			if _, err := publishTrioManifestClaim(stateDir, plan, targets); err != nil {
				return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, created, token))
			}
		}
		if !cont && !raw && strings.TrimSpace(prompt) == "" {
			fmt.Fprintln(os.Stdout, formatTrioStartupBanner(plan, checks, nil))
		}
		return deliverTrioLead(plan, stateDir, target, pending, token)
	}, func() error {
		return attachRecorded(plan, stateDir, target)
	}, func() error {
		return rollbackCreatedTrioSessions(plan.TmuxPath, created, token)
	})
}

func finishReusedTrioLead(plan trioPlan, stateDir string, raw bool, prompt string) error {
	plan.Continue = true
	targets, terr := distinctReusedTargets(stateDir, plan)
	scope, scopeErr := bindPlanTargets(os.Getenv, plan.Session)
	if terr != nil && scopeErr == nil {
		scopeErr = terr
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
			if _, err := publishTrioManifestClaim(stateDir, plan, targets); err != nil {
				if rollback != nil {
					if rerr := rollback(""); rerr != nil {
						return errors.Join(err, rerr)
					}
				}
				return err
			}
		}
		return startTmuxTrioBrief(plan, stateDir, lead, pending, token, cont)
	}, func() error {
		return attachRecorded(plan, stateDir, plan.Session)
	}, func() error {
		if !created || rollback == nil {
			return nil
		}
		return rollback("")
	})
}

func attachRecorded(plan trioPlan, stateDir, target string) error {
	err := attachTmuxSession(plan.TmuxPath, target)
	phase := "attached"
	if err != nil {
		phase = "connect_failed"
	}
	if werr := writeTrioConnectPhase(stateDir, plan.Session, phase); werr != nil {
		return errors.Join(err, werr)
	}
	return err
}
