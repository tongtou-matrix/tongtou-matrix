package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

func waitAndVerifyPlan(plan trioPlan, targets map[string]string, timeout time.Duration) ([]trioSeatCheck, error) {
	if len(plan.Panes) != 3 {
		return nil, fmt.Errorf("expected exactly 3 seats, got %d", len(plan.Panes))
	}
	roles := map[string]bool{}
	for _, pane := range plan.Panes {
		if roles[pane.Role] || (pane.Role != "lead" && pane.Role != "deputy_a" && pane.Role != "deputy_b") {
			return nil, fmt.Errorf("seat role %q is not a unique trio role", pane.Role)
		}
		roles[pane.Role] = true
	}
	deadline := time.Now().Add(timeout)
	var last error
	for {
		ready := 0
		failed := error(nil)
		checks := make([]trioSeatCheck, 0, 3)
		for _, pane := range plan.Panes {
			target := targets[pane.Role]
			if target == "" {
				return nil, fmt.Errorf("%s target is empty", pane.Role)
			}
			probe := probeTmuxSeat(plan.TmuxPath, target, plan.Session, pane.Role, pane.CLI)
			state, err := classifySeatBoot(probe, pane.CLI, plan.Worktree)
			if state == "failed" {
				failed = err
				break
			}
			if state == "dispatch_ready" {
				_, badge := trioSeatDefaultArgs(pane.CLI)
				checks = append(checks, trioSeatCheck{
					Role: pane.Role, CLI: pane.CLI, ModeBadge: badge, Session: target, Status: probe.Status, Detail: probe.Detail,
				})
				ready++
			} else {
				last = fmt.Errorf("%s still %s: %s", pane.Role, state, probe.Status)
			}
		}
		if failed != nil {
			return nil, failed
		}
		if ready == 3 {
			return checks, nil
		}
		if !time.Now().Before(deadline) {
			if last == nil {
				last = fmt.Errorf("seat readiness timed out")
			}
			return nil, last
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func classifySeatBoot(probe seatLiveProbe, cli, worktree string) (string, error) {
	if probe.Status == seatStatusWatermarkMismatch {
		return "failed", fmt.Errorf("watermark mismatch: %s", probe.Detail)
	}
	if probe.WatermarkWT != "" && !sameWorktreePath(probe.WatermarkWT, worktree) {
		return "failed", fmt.Errorf("worktree %q != %q", probe.WatermarkWT, worktree)
	}
	switch probe.Status {
	case seatStatusShellOnly, seatStatusUnknown, seatStatusOffline, "":
		return "starting", nil
	case seatStatusHasDraft:
		return "failed", fmt.Errorf("seat has uncommitted draft; not dispatch-ready")
	case seatStatusBusy:
		if !observedProcessIsCLI(probe, cli) {
			return "failed", fmt.Errorf("process %q is not %s", observedProcess(probe), cli)
		}
		return "busy", nil
	case seatStatusReadyIdle:
		if !observedProcessIsCLI(probe, cli) {
			return "failed", fmt.Errorf("process %q is not %s", observedProcess(probe), cli)
		}
		if probe.MatchedProcess != "" && processArgsContradict(probe.MatchedProcess, cli) {
			return "failed", fmt.Errorf("process args contradict configured model or effort for %s", cli)
		}
		if !screenShowsModelAndEffort(probe.ScreenText, cli) {
			return "starting", nil
		}
		if probe.WatermarkWT == "" || !sameWorktreePath(probe.WatermarkWT, worktree) {
			return "failed", fmt.Errorf("%s worktree watermark missing", cli)
		}
		return "dispatch_ready", nil
	default:
		return "failed", fmt.Errorf("seat failed: %s %s", probe.Status, probe.Detail)
	}
}

func observedProcess(probe seatLiveProbe) string {
	if probe.MatchedProcess != "" {
		return probe.MatchedProcess
	}
	return probe.PaneCommand
}

func observedProcessIsCLI(probe seatLiveProbe, cli string) bool {
	seen := observedProcess(probe)
	return seen != "" && (tokenMatchesCLI(seen, cli) || processMatchesCLI(seen, seen, cli))
}

func seatModelEffort(cli string) (string, string) {
	args, _ := trioSeatDefaultArgs(cli)
	var model, effort string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--model", "-m":
			if i+1 < len(args) {
				model = strings.Trim(args[i+1], `"'`)
			}
		case "--effort":
			if i+1 < len(args) {
				effort = strings.Trim(args[i+1], `"'`)
			}
		default:
			if rest, ok := strings.CutPrefix(args[i], "model_reasoning_effort="); ok {
				effort = strings.Trim(rest, `"'`)
			}
		}
	}
	return model, effort
}

func foldModelText(s string) string {
	r := strings.NewReplacer("(", " ", ")", " ", "·", " ", "-", " ", "_", " ")
	return strings.Join(strings.Fields(strings.ToLower(r.Replace(s))), " ")
}

func effortWordMatches(text, effort string) bool {
	effort = strings.ToLower(strings.TrimSpace(effort))
	if effort == "" {
		return true
	}
	re := regexp.MustCompile(`(?i)(^|[^a-z0-9])` + regexp.QuoteMeta(effort) + `([^a-z0-9]|$)`)
	return re.MatchString(text)
}

func parseObservedModelEffort(raw string) (model string, hasModel bool, effort string, hasEffort bool) {
	fields := strings.Fields(raw)
	for i := 0; i < len(fields); i++ {
		f := strings.Trim(fields[i], `"'`)
		switch {
		case f == "--model" || f == "-m":
			if i+1 < len(fields) {
				model, hasModel = strings.Trim(fields[i+1], `"'`), true
				i++
			}
		case f == "--effort":
			if i+1 < len(fields) {
				effort, hasEffort = strings.Trim(fields[i+1], `"'`), true
				i++
			}
		default:
			if rest, ok := strings.CutPrefix(f, "model_reasoning_effort="); ok {
				effort, hasEffort = strings.Trim(rest, `"'`), true
			}
		}
	}
	return model, hasModel, effort, hasEffort
}

func processArgsContradict(raw, cli string) bool {
	model, effort := seatModelEffort(cli)
	if model == "" && effort == "" {
		return false
	}
	seenModel, hasModel, seenEffort, hasEffort := parseObservedModelEffort(raw)
	if hasModel && model != "" && foldModelText(seenModel) != foldModelText(model) {
		return true
	}
	if hasEffort && effort != "" && foldModelText(seenEffort) != foldModelText(effort) {
		return true
	}
	return false
}

func screenShowsModelAndEffort(screen, cli string) bool {
	model, effort := seatModelEffort(cli)
	if model == "" {
		return true
	}
	foldedScreen, foldedModel := foldModelText(screen), foldModelText(model)
	if !strings.Contains(foldedScreen, foldedModel) {
		return false
	}
	if effort == "" || effortWordMatches(foldedModel, effort) {
		return true
	}
	return effortWordMatches(screen, effort)
}
