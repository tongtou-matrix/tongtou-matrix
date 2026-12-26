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

// All modifying operations precede Reap. The platform verifies the entire
// PGID or Job, including descendants absent from the diagnostic snapshot.
func (t *ManagedProcessTree) stop(grace time.Duration) (bool, error) {
	end := t.deadline.Add(gracefulBudget(grace) - grace)
	_ = t.rt.CloseStdin()
	if !t.matches() {
		return false, errPIDReused
	}
	exited := t.rt.WaitFor(min(50*time.Millisecond, time.Until(end))) == nil
	if !exited && time.Now().Before(end) && t.matches() {
		_ = t.rt.SignalGraceful()
		exited = t.rt.WaitFor(time.Until(end)) == nil
	}
	if !t.matches() {
		return false, errPIDReused
	}
	if t.rt.Mode() == modeFallback {
		if exited {
			return false, nil
		}
		return true, t.rt.ForceDirect()
	}
	return !exited, t.rt.ForceGroup()
}

func (t *ManagedProcessTree) finish(grace time.Duration, diag string, extras []ProcIdentity) (AppJobReport, ConsoleJobReport) {
	leader := t.rt.Direct()
	mode := t.rt.Mode()
	app := AppJobReport{Code: reportApp, Mode: mode, Diagnostic: diag, ResourceLimitsEnforced: t.rt.Limits() && mode == modeJob}
	con := ConsoleJobReport{Code: reportConsole, Mode: mode, Diagnostic: diag}
	detail := residualClaimWithdrawn
	if mode == modeFallback {
		detail = residualNotGuaranteed
		app.EnumeratedGrandchildren, con.Observed = t.rt.Enumerate()
	}
	con.AuditResiduals = []AuditResidual{{Kind: residualExternalConsole, Detail: detail}}
	forced, err := t.stop(grace)
	failures := forceFailure(leader, err)
	ids := app.EnumeratedGrandchildren
	killed := make([]bool, len(ids))
	if mode == modeFallback && t.matches() {
		for i, id := range ids {
			killed[i], failures = terminateStored(id, failures)
		}
	}
	clean := t.rt.Reap(t.deadline) && err == nil && t.matches()
	t.rt.JoinOutputs(time.Until(t.deadline))
	t.rt.Release()
	app.AuditResiduals = appendOutputCut(failures, t.rt.OutputIncomplete())
	if mode == modeFallback {
		app.AuditResiduals = append(app.AuditResiduals, AuditResidual{Kind: residualUnenumerated, Detail: residualNotGuaranteed})
		waitKnownDead(t.deadline, leader, forced, ids, killed)
	}
	t.reportOutcome(&app, leader, extras, killed, clean, forced)
	return app, con
}

func (t *ManagedProcessTree) reportOutcome(app *AppJobReport, leader ProcIdentity, extras []ProcIdentity, killed []bool, clean, forced bool) {
	outcome := outcomeExited
	if forced {
		outcome = outcomeKilled
	}
	if !clean {
		outcome = identityOutcome(leader, forced)
	}
	app.Direct = []directOutcome{{Identity: leader, Outcome: outcome}}
	// A PID supplied by a caller alone is not a tree membership proof.
	// Only the fallback's own pre-stop enumeration can authorize a signal.
	for _, id := range extras {
		if id.PID == leader.PID {
			continue
		}
		app.Direct = append(app.Direct, directOutcome{Identity: id, Outcome: identityOutcome(id, false)})
	}
	scope := append([]directOutcome(nil), app.Direct...)
	for i, id := range app.EnumeratedGrandchildren {
		scope = append(scope, directOutcome{Identity: id, Outcome: identityOutcome(id, killed[i])})
	}
	for _, row := range scope {
		if row.Outcome == outcomeSkippedReuse {
			app.AuditResiduals = append(app.AuditResiduals, AuditResidual{Kind: residualPIDReuse, Detail: residualNotGuaranteed, Identity: row.Identity})
		}
	}
	app.ZeroOrphansInScope = clean && scopeClean(scope) && !time.Now().After(t.deadline)
	if !app.ZeroOrphansInScope {
		app.AuditResiduals = append(app.AuditResiduals, AuditResidual{Kind: "quarantine", Detail: errGroupUnconfirmed.Error(), Identity: leader})
	}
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

func waitKnownDead(deadline time.Time, leader ProcIdentity, leaderForced bool, grands []ProcIdentity, grandForced []bool) {
	for time.Now().Before(deadline) {
		if !stillTracked(leader, leaderForced) && !idsPending(grands, grandForced) {
			return
		}
		time.Sleep(min(10*time.Millisecond, time.Until(deadline)))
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
