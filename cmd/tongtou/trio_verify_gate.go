package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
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
func runTrioDeliveryGate(scope firstTurnScope, scopeErr error, crossWindow func() error, factory func() error, deliver func() error, attach func() error, rollback func()) error {
	if scopeErr != nil {
		if rollback != nil {
			rollback()
		}
		return scopeErr
	}
	if factory != nil {
		if err := factory(); err != nil {
			if rollback != nil {
				rollback()
			}
			return err
		}
	}
	if scope.Mode != firstTurnSkip && crossWindow != nil {
		if err := crossWindow(); err != nil {
			if rollback != nil {
				rollback()
			}
			return err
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

func rollbackCreatedTrioSessions(tmuxPath string, sessions []string) {
	if tmuxPath == "" {
		return
	}
	for _, session := range sessions {
		if !validTrioSessionRe.MatchString(session) {
			continue
		}
		_ = exec.Command(tmuxPath, "kill-session", "-t", "="+session).Run()
	}
}

func finishITermTrioLead(plan trioPlan, stateDir, target, pending string, cont, raw bool, prompt string, created []string) error {
	scope, scopeErr := resolveFirstTurnVerifyScope(os.Getenv)
	var checks []trioSeatCheck
	return runTrioDeliveryGate(scope, scopeErr, nil, func() error {
		var verifyErr error
		checks, verifyErr = runTrioVerifyLiveReport(stateDir, plan.Session, false)
		return verifyErr
	}, func() error {
		if !cont && !raw && strings.TrimSpace(prompt) == "" {
			fmt.Fprintln(os.Stdout, formatTrioStartupBanner(plan, checks, nil))
		}
		return deliverTrioLead(plan, stateDir, target, pending)
	}, func() error {
		return attachTmuxSession(plan.TmuxPath, target)
	}, func() {
		rollbackCreatedTrioSessions(plan.TmuxPath, created)
	})
}

func finishReusedTrioLead(plan trioPlan, stateDir string, raw bool, prompt string) error {
	scope, scopeErr := resolveFirstTurnVerifyScope(os.Getenv)
	return runTrioDeliveryGate(scope, scopeErr, nil, func() error {
		_, err := runTrioVerifyLiveReport(stateDir, plan.Session, false)
		return err
	}, func() error {
		return reattachTrioLead(plan, stateDir, raw, prompt)
	}, nil, nil)
}

func finishTmuxTrioLead(plan trioPlan, stateDir, lead, pending string, cont bool, created bool, rollback func(string) error) error {
	scope, scopeErr := resolveFirstTurnVerifyScope(os.Getenv)
	return runTrioDeliveryGate(scope, scopeErr, nil, func() error {
		_, err := runTrioVerifyLiveReport(stateDir, plan.Session, false)
		return err
	}, func() error {
		return startTmuxTrioBrief(plan, stateDir, lead, pending, cont)
	}, func() error {
		return attachTmuxSession(plan.TmuxPath, plan.Session)
	}, func() {
		if created && rollback != nil {
			_ = rollback("trio verify failed before dispatch")
		}
	})
}
