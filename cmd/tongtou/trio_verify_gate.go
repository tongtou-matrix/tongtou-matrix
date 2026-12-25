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
	scope, scopeErr := bindPlanTargets(os.Getenv, plan.Session)
	return runTrioDeliveryGate(scope, scopeErr, crossWindowForPlan(plan, targets), func() error {
		return waitAndVerifyPlan(plan, targets, 12*time.Second)
	}, func() error {
		if err := publishTrioManifest(stateDir, plan, targets); err != nil {
			return err
		}
		if !cont && !raw && strings.TrimSpace(prompt) == "" {
			fmt.Fprintln(os.Stdout, formatTrioStartupBanner(plan, nil, nil))
		}
		return deliverTrioLead(plan, stateDir, target, pending)
	}, func() error {
		return attachRecorded(plan, stateDir, target)
	}, func() error {
		return rollbackCreatedTrioSessions(plan.TmuxPath, created, token)
	})
}

func finishReusedTrioLead(plan trioPlan, stateDir string, raw bool, prompt string) error {
	scope, scopeErr := bindPlanTargets(os.Getenv, plan.Session)
	targets := map[string]string{"lead": plan.Session, "deputy_a": plan.Session, "deputy_b": plan.Session}
	return runTrioDeliveryGate(scope, scopeErr, crossWindowForPlan(plan, targets), func() error {
		return waitAndVerifyPlan(plan, targets, 12*time.Second)
	}, func() error {
		return reattachTrioLead(plan, stateDir, raw, prompt)
	}, nil, nil)
}

func finishTmuxTrioLead(plan trioPlan, stateDir, lead, pending string, cont bool, created bool, targets map[string]string, token string, rollback func(string) error) error {
	scope, scopeErr := bindPlanTargets(os.Getenv, plan.Session)
	return runTrioDeliveryGate(scope, scopeErr, crossWindowForPlan(plan, targets), func() error {
		return waitAndVerifyPlan(plan, targets, 12*time.Second)
	}, func() error {
		if err := publishTrioManifest(stateDir, plan, targets); err != nil {
			return err
		}
		return startTmuxTrioBrief(plan, stateDir, lead, pending, cont)
	}, func() error {
		return attachRecorded(plan, stateDir, plan.Session)
	}, func() error {
		if !created || rollback == nil {
			return nil
		}
		if err := rollback("trio verify failed before dispatch"); err != nil {
			return errors.Join(err, rollbackCreatedTrioSessions(plan.TmuxPath, []string{plan.Session}, token))
		}
		return nil
	})
}

func attachRecorded(plan trioPlan, stateDir, target string) error {
	err := attachTmuxSession(plan.TmuxPath, target)
	phase := "attached"
	if err != nil {
		phase = "connect_failed"
	}
	if werr := writeTrioPhase(stateDir, plan.Session, phase); werr != nil {
		return errors.Join(err, werr)
	}
	return err
}
