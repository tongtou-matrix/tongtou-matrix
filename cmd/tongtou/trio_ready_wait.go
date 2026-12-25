package main

import (
	"fmt"
	"strings"
	"time"
)

func waitAndVerifyPlan(plan trioPlan, targets map[string]string, timeout time.Duration) error {
	if len(plan.Panes) != 3 {
		return fmt.Errorf("expected exactly 3 seats, got %d", len(plan.Panes))
	}
	roles := map[string]bool{}
	for _, pane := range plan.Panes {
		if roles[pane.Role] || (pane.Role != "lead" && pane.Role != "deputy_a" && pane.Role != "deputy_b") {
			return fmt.Errorf("seat role %q is not a unique trio role", pane.Role)
		}
		roles[pane.Role] = true
	}
	deadline := time.Now().Add(timeout)
	var last error
	for {
		ready := 0
		failed := error(nil)
		for _, pane := range plan.Panes {
			target := targets[pane.Role]
			if target == "" {
				target = plan.Session
			}
			probe := probeTmuxSeat(plan.TmuxPath, target, plan.Session, pane.Role, pane.CLI)
			state, err := classifySeatBoot(probe, pane.CLI, plan.Worktree)
			if state == "failed" {
				failed = err
				break
			}
			if state == "ready" {
				ready++
			} else {
				last = fmt.Errorf("%s still starting: %s", pane.Role, probe.Status)
			}
		}
		if failed != nil {
			return failed
		}
		if ready == 3 {
			return nil
		}
		if !time.Now().Before(deadline) {
			if last == nil {
				last = fmt.Errorf("seat readiness timed out")
			}
			return last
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
	if probe.MatchedProcess != "" && !strings.EqualFold(probe.ExpectedCLI, cli) {
		return "failed", fmt.Errorf("process %q is not %s", probe.MatchedProcess, cli)
	}
	switch probe.Status {
	case seatStatusShellOnly, seatStatusUnknown, seatStatusOffline, "":
		return "starting", nil
	case seatStatusReadyIdle, seatStatusBusy, seatStatusHasDraft:
		_, badge := trioSeatDefaultArgs(cli)
		screen := strings.ToLower(probe.ScreenText + " " + badge)
		if strings.Contains(screen, strings.ToLower(cli)) || (badge != "" && strings.Contains(probe.ScreenText, badge)) {
			if probe.WatermarkWT == "" || !sameWorktreePath(probe.WatermarkWT, worktree) {
				return "failed", fmt.Errorf("%s worktree watermark missing", cli)
			}
			return "ready", nil
		}
		return "starting", nil
	default:
		return "failed", fmt.Errorf("seat failed: %s %s", probe.Status, probe.Detail)
	}
}
