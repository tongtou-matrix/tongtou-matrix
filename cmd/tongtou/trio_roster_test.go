package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func rosterPlan(t *testing.T, dir string, clis ...string) trioPlan {
	t.Helper()
	p, err := buildTrioPlan("tmux", "mesh-launch", dir, clis[0], clis[1], clis[2])
	if err != nil {
		t.Fatal(err)
	}
	return p
}

const rosterWriteCondition = "Only when assigned an implementation task with actual write access"

func checkTrioRosterRule(t *testing.T, roster string) {
	t.Helper()
	for _, want := range []string{"[Peer Mesh]", rosterWriteCondition, "edit affected source modules incrementally in place",
		"no fragment-only or manual coding handoffs", "report actual checks",
		"in discussion, review, read-only, or unauthorized turns, do not edit files or claim writes."} {
		if strings.Count(roster, want) != 1 {
			t.Fatalf("expected %q once in %q", want, roster)
		}
	}
}

func TestTrioLeadDeliveryRule(t *testing.T) {
	p := rosterPlan(t, t.TempDir(), "agy", "grok", "codex")
	const task = "修复登录竞态"
	const condition = "仅当本轮受命实施且实际具备写权限时"
	brief := buildTrioLeadBriefWithPrompt(p, nil, task)
	for _, want := range []string{"[Peer Mesh] Teammates: deputy_a, deputy_b.", condition, "增量修改受影响模块的原生源码",
		"不得仅交付碎片补丁", "推给用户手工完成", "如实报告验证结果", "讨论、复审、只读或未授权时不得改文件或声称已落盘"} {
		if strings.Count(brief, want) != 1 {
			t.Fatalf("expected %q once in %q", want, brief)
		}
	}
	if strings.Contains(brief, rosterWriteCondition) || !strings.HasSuffix(brief, "\n任务："+task) {
		t.Fatal(brief)
	}
	wait := buildTrioLeadBriefWithPrompt(p, nil, "  ")
	args, pending := prepareTrioLead(p, nil, true, false, task)
	for _, payload := range []string{wait, strings.Join(args, " "), pending} {
		if strings.Contains(payload, "[Peer Mesh]") || strings.Contains(payload, condition) || strings.Contains(payload, rosterWriteCondition) {
			t.Fatalf("injected into blank or raw launch: %q", payload)
		}
	}
}

func TestTrioRosterModes(t *testing.T) {
	dir := filepath.Join(testStateDir(t), "one's state")
	t.Setenv("CODEX_HOME", dir)
	p := rosterPlan(t, t.TempDir(), "claude", "grok", "codex")
	if err := p.prepareRosters(dir, false, ""); err != nil {
		t.Fatal(err)
	}
	sub := map[string]string{"lead": "%0", "deputy_a": "%1", "deputy_b": "%2"}
	if err := saveTrioManifestWithState(dir, p, sub); err != nil {
		t.Fatal(err)
	}
	m, err := loadTrioManifestFromState(dir, p.Session)
	if err != nil {
		t.Fatal(err)
	}
	for i, pane := range m.Panes {
		flag := []string{"--append-system-prompt", "--rules", "developer_instructions="}[i]
		if pane.RosterMode != "tier1" || !strings.Contains(pane.Command, flag) {
			t.Fatal(pane)
		}
		roster, inject, err := trioDispatchRoster(dir, m, pane.Role)
		if err != nil || inject || !strings.Contains(roster, trioStateFlag(dir)) || !strings.Contains(roster, shellSingleQuote(selfBinaryPath())) {
			t.Fatal(roster, inject, err)
		}
		checkTrioRosterRule(t, roster)
		checkTrioRosterRule(t, pane.Command)
		for _, other := range m.Panes {
			if strings.Contains(roster, other.Role) == (other.Role == pane.Role) {
				t.Fatal(roster, pane.Role)
			}
		}
		if err := exec.Command("/bin/sh", "-n", "-c", pane.Command).Run(); err != nil {
			t.Fatal(err)
		}
	}
	cmd, pending := tmuxTrioLeadCommand(p, nil, false, false, "")
	if cmd != p.Panes[0].Command || pending != "" {
		t.Fatal(cmd, pending)
	}
	for _, cli := range []string{"agy", "gemini", "qwen", "kimi"} {
		p = rosterPlan(t, t.TempDir(), cli, "kimi", "qwen")
		if err = p.prepareRosters(dir, false, ""); err != nil {
			t.Fatal(err)
		}
		if err = saveTrioManifestWithState(dir, p, sub); err != nil {
			t.Fatal(err)
		}
		m, err = loadTrioManifestFromState(dir, p.Session)
		if err != nil {
			t.Fatal(err)
		}
		verifyTierTwo(t, dir, m)
	}
}

func verifyTierTwo(t *testing.T, dir string, m trioSessionManifest) {
	t.Helper()
	for _, pane := range m.Panes {
		roster, inject, err := trioDispatchRoster(dir, m, pane.Role)
		if err != nil || !inject || pane.RosterMode != "tier2" || strings.Contains(pane.Command, "[Peer Mesh]") || strings.Contains(pane.Command, rosterWriteCondition) {
			t.Fatal(pane, err)
		}
		checkTrioRosterRule(t, roster)
		path := filepath.Join(dir, "trio", pane.RosterID+".roster")
		data, err := os.ReadFile(path)
		if err != nil || string(data) != roster {
			t.Fatal(err, string(data))
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0600 {
			t.Fatal(fi, err)
		}
	}
}

func TestTrioPassiveRejectionAndRaw(t *testing.T) {
	dir := testStateDir(t)
	p := rosterPlan(t, dir, "grok", "agy", "gemini")
	p.Panes[0].Command = `/bin/sh -c 'if [ "$#" -gt 0 ]; then exit 2; fi; printf restored' stub`
	if err := p.prepareRosters(dir, false, ""); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/sh", "-c", p.Panes[0].Command).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Tier-2") || !strings.HasSuffix(string(out), "restored") {
		t.Fatal(string(out), err)
	}
	m := trioSessionManifest{Panes: []trioPaneManifest{{Role: "lead", trioRosterInfo: p.Panes[0].trioRosterInfo}}}
	if _, inject, err := trioDispatchRoster(dir, m, "lead"); err != nil || !inject {
		t.Fatal(inject, err)
	}
	p.removeUnpublishedRosters(dir)
	files, err := os.ReadDir(filepath.Join(dir, "trio"))
	if err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	p = rosterPlan(t, dir, "codex", "grok", "kimi")
	if err = p.prepareRosters(dir, true, ""); err != nil {
		t.Fatal(err)
	}
	for _, pane := range p.Panes {
		if pane.RosterMode != "raw" || pane.RosterID != "" || strings.Contains(pane.Command, "[Peer Mesh]") || strings.Contains(pane.Command, rosterWriteCondition) {
			t.Fatal(pane)
		}
	}
	p = rosterPlan(t, dir, "agy", "grok", "codex")
	if err = p.prepareRosters(dir, false, "root task"); err != nil {
		t.Fatal(err)
	}
	args, pending := prepareTrioLead(p, nil, false, false, "root task")
	if p.Panes[0].RosterMode != "brief" || pending != "" || strings.Count(strings.Join(args, " "), "[Peer Mesh]") != 1 {
		t.Fatal(args, pending)
	}
}

func TestTrioPassivePreservesCodexConfig(t *testing.T) {
	dir := testStateDir(t)
	t.Setenv("CODEX_HOME", dir)
	const previous = `developer_instructions = "existing custom instruction"`
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(previous), 0600); err != nil {
		t.Fatal(err)
	}
	p := rosterPlan(t, dir, "codex", "grok", "claude")
	original := p.Panes[0].Command
	if err := p.prepareRosters(dir, false, ""); err != nil {
		t.Fatal(err)
	}
	if p.Panes[0].Command != original || p.Panes[0].RosterMode != "tier2" {
		t.Fatal("overrode configured instructions")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != previous {
		t.Fatal(err, "modified original config")
	}
}

func TestTrioReplyEnvelope(t *testing.T) {
	dir := testStateDir(t)
	const sid = "tt-mesh"
	t.Setenv("TONGTOU_SEAT", "deputy_b")
	args := []string{"--state-dir", dir, "--session", sid, "--to", "deputy_a", "--body", "ready", "--reply-to", "dispatch-004"}
	if err := runBusSend(args); err != nil {
		t.Fatal(err)
	}
	if err := runBusSend(append(args, "--summary", "conflict")); err == nil {
		t.Fatal("ambiguous reply accepted")
	}
	if err := runBusSend(append(args[:len(args)-1], "bad\nreply")); err == nil {
		t.Fatal("bad id accepted")
	}
	bus, err := resolveBusFile(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	recs, tail, err := readBusRecords(bus, "deputy_a", 0)
	if err != nil || tail != 1 || len(recs) != 1 || busReplyTo(recs[0]) != "dispatch-004" || recs[0].Envelope.TaskID != sid || recs[0].Envelope.Summary != "ready" {
		t.Fatal(recs, err)
	}
}

func TestTrioITermTmuxSetupAndRollback(t *testing.T) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	dir := testStateDir(t)
	path := filepath.Join(dir, "tmux")
	socket := "tt-sim-" + rand.Text()[:10]
	script := fmt.Sprintf("#!/bin/sh\nexec %s -L %s -f /dev/null \"$@\"\n", shellSingleQuote(tmux), socket)
	if err = os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	defer exec.Command(path, "kill-server").Run()
	p := rosterPlan(t, dir, "agy", "grok", "codex")
	p.TmuxPath = path
	p.Backend = "iterm2"
	if out, err := exec.Command(path, "new-session", "-d", "-s", "keep").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	setup := newITermSetup(p, dir, false)
	for i, pane := range p.Panes {
		cmd, err := setup.prepare(i)
		target := p.Session + "-" + strings.ReplaceAll(pane.Role, "_", "-")
		if err != nil || !strings.Contains(cmd, "="+target) {
			t.Fatal(target, cmd, err)
		}
		out, err := exec.Command(path, "display-message", "-p", "-t", tmuxExactPaneTarget(target), "#{@tongtou_role}|#{@tongtou_session}").CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != pane.Role+"|"+p.Session {
			t.Fatal(err, string(out))
		}
	}
	conflict := newITermSetup(p, dir, false)
	if _, err = conflict.prepare(0); err == nil {
		t.Fatal("conflict accepted")
	}
	conflict.rollback()
	if err := exec.Command(path, "has-session", "-t", "="+setup.targets["lead"]).Run(); err != nil {
		t.Fatal(err)
	}
	setup.rollback()
	left, err := exec.Command(path, "list-sessions", "-F", "#{session_name}").CombinedOutput()
	if err != nil || strings.TrimSpace(string(left)) != "keep" {
		t.Fatal(string(left), err)
	}
}
