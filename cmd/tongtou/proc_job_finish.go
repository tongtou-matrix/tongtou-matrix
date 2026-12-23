package main

import "time"

// gracefulBudget keeps the force and reap inside the same grace deadline.
// A 3s grace uses 2s for SIGTERM and leaves 1s for SIGKILL plus wait.
func gracefulBudget(grace time.Duration) time.Duration {
	if grace <= 0 {
		grace = directChildShutdown
	}
	reserve := 500 * time.Millisecond
	if reserve >= grace {
		reserve = grace / 3
	}
	window := grace * 2 / 3
	if maxWindow := grace - reserve; window > maxWindow {
		window = maxWindow
	}
	if window < 0 {
		return 0
	}
	return window
}

func (t *ManagedProcessTree) finish(grace time.Duration, diag string, extras []ProcIdentity) (AppJobReport, ConsoleJobReport) {
	mode := t.rt.Mode()
	leader := t.rt.Direct()
	start := time.Now()
	deadline := start.Add(grace)
	graceEnd := start.Add(gracefulBudget(grace))
	if graceEnd.After(deadline) {
		graceEnd = deadline
	}
	earlyG, earlyC := t.rt.Enumerate()
	t.rt.NoteRegistered(append(append([]ProcIdentity{}, earlyG...), earlyC...))
	_ = t.rt.CloseStdin()

	poll := 50 * time.Millisecond
	if until := time.Until(graceEnd); poll > until {
		poll = until
		if poll < 0 {
			poll = 0
		}
	}
	exited := t.rt.WaitFor(poll) == nil
	if !exited && time.Now().Before(graceEnd) {
		_ = t.rt.SignalGraceful()
		remain := time.Until(graceEnd)
		if remain < 0 {
			remain = 0
		}
		exited = t.rt.WaitFor(remain) == nil
	}

	var forceErr error
	leaderForced := false
	if mode == modeFallback {
		if !exited {
			forceErr = t.rt.ForceDirect()
			leaderForced = forceErr == nil
		}
	} else {
		forceErr = t.rt.ForceGroup()
		if !exited && forceErr == nil {
			leaderForced = true
		}
	}
	if remain := time.Until(deadline); remain > 0 {
		_ = t.rt.WaitFor(remain)
	}

	lateG, lateC := t.rt.Enumerate()
	grands := mergeIdentities(earlyG, lateG)
	consoles := mergeIdentities(earlyC, lateC)
	failures := forceFailure(leader, forceErr)
	groupReaped := mode != modeFallback && forceErr == nil
	grandForced := make([]bool, len(grands))
	for i, g := range grands {
		if mode == modeFallback {
			grandForced[i], failures = terminateStored(g, failures)
			continue
		}
		grandForced[i] = groupReaped && g.CreateTimeUnixNano != 0
	}
	extraIDs := make([]ProcIdentity, 0, len(extras))
	extraForced := make([]bool, 0, len(extras))
	for _, extra := range extras {
		if extra.PID == leader.PID {
			continue
		}
		extraIDs = append(extraIDs, extra)
		live, ok := lookupProcessCreateTime(extra.PID)
		forced := false
		if mayTerminate(extra.PID, extra.CreateTimeUnixNano, live, ok) {
			forced, failures = terminateStored(extra, failures)
		}
		extraForced = append(extraForced, forced)
	}
	waitKnownDead(deadline, leader, leaderForced, grands, grandForced, extraIDs, extraForced)

	limit := time.Until(deadline)
	if limit < 200*time.Millisecond {
		limit = 200 * time.Millisecond
	}
	t.rt.Release()
	t.rt.JoinOutputs(limit)
	failures = appendOutputCut(failures, t.rt.OutputIncomplete())

	direct := []directOutcome{{Identity: leader, Outcome: identityOutcome(leader, leaderForced)}}
	scope := append([]directOutcome(nil), direct...)
	for i, extra := range extraIDs {
		outcome := identityOutcome(extra, extraForced[i])
		row := directOutcome{Identity: extra, Outcome: outcome}
		direct = append(direct, row)
		scope = append(scope, row)
	}
	for i, g := range grands {
		scope = append(scope, directOutcome{Identity: g, Outcome: identityOutcome(g, grandForced[i])})
	}

	app := AppJobReport{
		Code:                    reportApp,
		Mode:                    mode,
		Diagnostic:              diag,
		ResourceLimitsEnforced:  t.rt.Limits() && mode == modeJob,
		Direct:                  direct,
		EnumeratedGrandchildren: grands,
		AuditResiduals:          failures,
		ZeroOrphansInScope:      scopeClean(scope),
	}
	if mode == modeFallback {
		app.AuditResiduals = append(app.AuditResiduals, AuditResidual{
			Kind:   residualUnenumerated,
			Detail: residualNotGuaranteed,
		})
	}
	for _, row := range scope {
		if row.Outcome == outcomeSkippedReuse {
			app.AuditResiduals = append(app.AuditResiduals, AuditResidual{
				Kind:     residualPIDReuse,
				Detail:   residualNotGuaranteed,
				Identity: row.Identity,
			})
		}
	}
	consoleDetail := residualClaimWithdrawn
	if mode == modeFallback {
		consoleDetail = residualNotGuaranteed
	}
	con := ConsoleJobReport{
		Code:                      reportConsole,
		Mode:                      mode,
		Diagnostic:                diag,
		ExternalConsoleGuaranteed: false,
		Observed:                  consoles,
		AuditResiduals: []AuditResidual{{
			Kind:   residualExternalConsole,
			Detail: consoleDetail,
		}},
	}
	return app, con
}

func forceFailure(id ProcIdentity, err error) []AuditResidual {
	if err == nil || err == errPIDReused || err == errAlreadyExited {
		return nil
	}
	return []AuditResidual{{
		Kind:     residualTerminateFailed,
		Detail:   err.Error(),
		Identity: id,
	}}
}

func terminateStored(id ProcIdentity, failures []AuditResidual) (bool, []AuditResidual) {
	if id.CreateTimeUnixNano == 0 {
		return false, failures
	}
	err := terminatePID(id.PID, id.CreateTimeUnixNano)
	if err == nil {
		return true, failures
	}
	if err != errAlreadyExited && err != errPIDReused {
		failures = append(failures, AuditResidual{
			Kind:     residualTerminateFailed,
			Detail:   err.Error(),
			Identity: id,
		})
	}
	return false, failures
}

func waitKnownDead(deadline time.Time, leader ProcIdentity, leaderForced bool, grands []ProcIdentity, grandForced []bool, extras []ProcIdentity, extraForced []bool) {
	for time.Now().Before(deadline) {
		if !stillTracked(leader, leaderForced) && !idsPending(grands, grandForced) && !idsPending(extras, extraForced) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func appendOutputCut(failures []AuditResidual, cut bool) []AuditResidual {
	if !cut {
		return failures
	}
	return append(failures, AuditResidual{Kind: residualIncompleteOutput, Detail: residualNotGuaranteed})
}

func stillTracked(id ProcIdentity, forced bool) bool {
	if !forced || id.CreateTimeUnixNano == 0 || !processAlive(id.PID) {
		return false
	}
	live, ok := lookupProcessCreateTime(id.PID)
	return ok && live == id.CreateTimeUnixNano
}

func idsPending(ids []ProcIdentity, forced []bool) bool {
	for i, id := range ids {
		if i < len(forced) && stillTracked(id, forced[i]) {
			return true
		}
	}
	return false
}

func mergeIdentities(first, second []ProcIdentity) []ProcIdentity {
	index := make(map[int]int, len(first)+len(second))
	out := make([]ProcIdentity, 0, len(first)+len(second))
	for _, id := range first {
		if _, ok := index[id.PID]; ok {
			continue
		}
		index[id.PID] = len(out)
		out = append(out, id)
	}
	for _, id := range second {
		if at, ok := index[id.PID]; ok {
			if out[at].Image == "" {
				out[at].Image = id.Image
			}
			continue
		}
		index[id.PID] = len(out)
		out = append(out, id)
	}
	return out
}

func identityOutcome(id ProcIdentity, forced bool) string {
	if id.PID <= 0 {
		return outcomeUnknown
	}
	live, ok := lookupProcessCreateTime(id.PID)
	alive := processAlive(id.PID)
	if id.CreateTimeUnixNano == 0 || !ok {
		if !alive && id.CreateTimeUnixNano != 0 {
			if forced {
				return outcomeKilled
			}
			return outcomeExited
		}
		return outcomeUnknown
	}
	if live != id.CreateTimeUnixNano {
		return outcomeSkippedReuse
	}
	if alive {
		return outcomeAlive
	}
	if forced {
		return outcomeKilled
	}
	return outcomeExited
}

func scopeClean(rows []directOutcome) bool {
	if len(rows) == 0 {
		return false
	}
	for _, row := range rows {
		switch row.Outcome {
		case outcomeExited, outcomeKilled, outcomeSkippedReuse:
		default:
			return false
		}
	}
	return true
}
