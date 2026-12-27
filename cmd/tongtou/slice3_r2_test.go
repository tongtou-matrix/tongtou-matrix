package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageLeadHoldKeepsTaskOutOfArgv(t *testing.T) {
	plan := trioPlan{Session: "task-window-01", Worktree: t.TempDir(), Panes: []trioPanePlan{
		{Role: "lead", CLI: "agy"}, {Role: "deputy_a", CLI: "grok"}, {Role: "deputy_b", CLI: "codex"},
	}}
	hold, pending := stageTrioLeadHold(plan, map[string]string{"lead": plan.Session}, false, false, "UNIQUE_TASK_9")
	if strings.Contains(hold, "UNIQUE_TASK_9") || strings.Contains(hold, "--prompt-interactive") {
		t.Fatalf("task leaked into launch command: %s", hold)
	}
	if !strings.Contains(pending, "UNIQUE_TASK_9") {
		t.Fatalf("pending dropped the task: %s", pending)
	}
	rawHold, rawPending := stageTrioLeadHold(plan, nil, true, false, "RAW_TASK_9")
	if strings.Contains(rawHold, "RAW_TASK_9") || !strings.Contains(rawPending, "RAW_TASK_9") {
		t.Fatalf("raw hold=%s pending=%s", rawHold, rawPending)
	}
}

func TestBindPrefixBeforeSideEffects(t *testing.T) {
	_, err := bindPlanTargets(func(key string) string {
		if key == "TONGTOU_BUS_SESSION" {
			return "other-task"
		}
		return ""
	}, "task-window-01")
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("foreign bus: %v", err)
	}
	if _, err := bindPlanTargets(func(string) string { return "" }, "task-window-01"); err != nil {
		t.Fatalf("ordinary window: %v", err)
	}
	if err := crossWindowForPlan(trioPlan{Session: "task-window-01"}, map[string]string{"lead": "other-task"})(); err == nil {
		t.Fatal("foreign target accepted")
	}
}

func TestRollbackAcceptsRoleSuffixAndRefusesUnsafeName(t *testing.T) {
	longName := strings.Repeat("a", 48) + "-deputy-a"
	err := rollbackCreatedTrioSessions("/bin/echo", []string{longName}, "")
	if err != nil && strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("role suffix: %v", err)
	}
	err = rollbackCreatedTrioSessions("/bin/echo", []string{"bad name"}, "")
	if err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("unsafe name: %v", err)
	}
}

func TestDeliveryPhaseRefusesAutomaticResend(t *testing.T) {
	dir := testStateDir(t)
	plan := trioPlan{Session: "task-window-01", TmuxPath: "/bin/echo"}
	if err := writeTrioPhase(dir, plan.Session, "inst-r2", "please do the task", "maybe_delivered"); err != nil {
		t.Fatal(err)
	}
	err := deliverTrioLead(plan, dir, plan.Session, "please do the task", "inst-r2")
	if err == nil || !strings.Contains(err.Error(), "ERR_NO_AUTO_RESEND") {
		t.Fatalf("resend: %v", err)
	}
}

func TestHandoffP3NeverSpills(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	_, code, admitErr := admitHandoff(app, handoffRequest{
		FromRole: "lead", ToRole: "deputy_a", ToRoute: "cli:grok", Content: "core_p3 secret",
	})
	if admitErr == nil || code == 0 {
		t.Fatalf("p3 admitted code=%d err=%v", code, admitErr)
	}
	matches, _ := filepath.Glob(filepath.Join(app.studio.stateDir, "lossless", "*"))
	if len(matches) != 0 {
		t.Fatalf("p3 spilled: %v", matches)
	}
	if _, err := os.Stat(filepath.Join(app.studio.stateDir, "lossless")); err == nil {
		t.Fatal("lossless directory was created for forbidden content")
	}
}

func freezeEmptyMatrix(t *testing.T, dir, runID, whole, ballot, base string) {
	t.Helper()
	m := &IssueMatrix{RunID: runID, WholeFileSHA: whole, SynthesisSHA: whole, BallotSHA16: ballot}
	if err := m.FreezeRound1(base, nil); err != nil {
		t.Fatal(err)
	}
	if err := saveIssueMatrix(dir, runID, m); err != nil {
		t.Fatal(err)
	}
}
