package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func mockFGProcList(procs ...procEntry) procListFn {
	return func() ([]procEntry, error) { return procs, nil }
}

func setTestFGProcs(t *testing.T, procs ...procEntry) {
	t.Helper()
	orig := trioProcLister
	trioProcLister = mockFGProcList(procs...)
	t.Cleanup(func() { trioProcLister = orig })
}

func TestCodexR4B01StrictStatusChromeAndFailClosedProcEnum(t *testing.T) {
	// 1. User prose containing Ctrl+S above separator MUST be HAS_DRAFT (NEVER READY_IDLE).
	ctrlDraftScreen := "Codex\n›\n请检查 Ctrl+S 保存行为\n───\nctx 1k"
	if isKnownStatusChromeLine("请检查 Ctrl+S 保存行为") {
		t.Fatal("user prose containing Ctrl+S must NEVER match isKnownStatusChromeLine")
	}
	if st, det := classifyPaneScreen(ctrlDraftScreen); st != seatStatusHasDraft {
		t.Fatalf("expected HAS_DRAFT for Ctrl+S draft screen, got %s (%s)", st, det)
	}

	sdir := testStateDir(t)
	sid := "tongtou-r4-codex-b01"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"}},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)

	fgCodex := mockFGProcList(procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex --no-alt-screen"})
	for _, reset := range []bool{false, true} {
		keys := 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|codex|" + sid + "|deputy_b", nil
			case "capture-pane":
				return ctrlDraftScreen, nil
			default:
				keys++
				return "", nil
			}
		}
		msg := "核对"
		if reset {
			msg = ""
		}
		err := replayTrioScreen(t, sdir, sid, "deputy_b", msg, reset, r, fgCodex)
		if err == nil || !strings.Contains(err.Error(), "ERR_SEAT_HAS_DRAFT") || keys != 0 {
			t.Fatalf("Ctrl+S draft reset=%v: expected ERR_SEAT_HAS_DRAFT with 0 keys, got err=%v keys=%d", reset, err, keys)
		}
	}

	// 2. Process enumeration returning error with valid PID, matching paneCmd, and empty prompt -> UNKNOWN (NOT READY_IDLE).
	errLister := func() ([]procEntry, error) { return nil, errors.New("ps failed: permission denied") }
	if ok, _ := hasLiveCLIProcessWithList(401, "codex", "codex", errLister); ok {
		t.Fatal("hasLiveCLIProcessWithList must fail closed when process enumeration errors")
	}
	idleRunner := func(_ string, args ...string) (string, error) {
		if args[0] == "display-message" {
			return "%23|401|codex|" + sid + "|deputy_b", nil
		}
		return "Codex\n›\n───\nctx 1k", nil
	}
	probe := probeTmuxSeatWithDeps("/usr/bin/tmux", "%23", sid, "deputy_b", "codex", idleRunner, errLister)
	if probe.Status != seatStatusUnknown {
		t.Fatalf("ps error with matching paneCmd must return UNKNOWN (never READY_IDLE), got %+v", probe)
	}
	for _, reset := range []bool{false, true} {
		keys := 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|codex|" + sid + "|deputy_b", nil
			case "capture-pane":
				return "Codex\n›\n───\nctx 1k", nil
			default:
				keys++
				return "", nil
			}
		}
		msg := "核对"
		if reset {
			msg = ""
		}
		err := replayTrioScreen(t, sdir, sid, "deputy_b", msg, reset, r, errLister)
		if err == nil || !strings.Contains(err.Error(), "ERR_SEAT_UNKNOWN") || keys != 0 {
			t.Fatalf("ps error reset=%v: expected ERR_SEAT_UNKNOWN with 0 keys, got err=%v keys=%d", reset, err, keys)
		}
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, err := readBusLedger(busPath, "", 0); err != nil || len(recs) != 0 {
		t.Fatalf("B01 rejected sends/resets must write 0 bus records, got %d", len(recs))
	}
}

func TestCodexR4B03HardNewlineAndIndentationPreservation(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-r4-codex-b03"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"}},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)

	fgCodex := mockFGProcList(procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex --no-alt-screen"})

	// Exact 3 Codex R4 counterexamples + lost blank line -> ALL rejected with ERR_DRAFT_OWNERSHIP_MISMATCH, 0 Enter, 0 bus records.
	negCases := []struct {
		name, msg, afterCap string
	}{
		{"extra_ctrl_s_continuation", "核对", "Codex\n› 核对\n请检查 Ctrl+S 保存行为\n───\nctx 1k"},
		{"collapsed_hard_newline", "核对\n只看 A", "Codex\n› 核对 只看 A\n───\nctx 1k"},
		{"altered_python_indent", "if ok:\n    print(1)\nprint(2)", "Codex\n› if ok:\n    print(1)\n    print(2)\n───\nctx 1k"},
		{"lost_blank_line", "line 1\n\nline 2", "Codex\n› line 1\nline 2\n───\nctx 1k"},
	}
	for _, tc := range negCases {
		caps := 0
		enters := 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|codex|" + sid + "|deputy_b", nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return "Codex\n›\n───\nctx 1k", nil
				}
				return tc.afterCap, nil
			case "send-keys":
				if slices.Contains(args, "Enter") {
					enters++
				}
			}
			return "", nil
		}
		err := replayTrioScreen(t, sdir, sid, "deputy_b", tc.msg, false, r, fgCodex)
		if err == nil || !strings.Contains(err.Error(), "ERR_DRAFT_OWNERSHIP_MISMATCH") || enters != 0 {
			t.Fatalf("%s: expected ERR_DRAFT_OWNERSHIP_MISMATCH with 0 Enter, got err=%v enters=%d", tc.name, err, enters)
		}
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, err := readBusLedger(busPath, "", 0); err != nil || len(recs) != 0 {
		t.Fatalf("all 4 B03 counterexamples must write 0 bus records, got %d", len(recs))
	}

	// Positive controls: exact Python/YAML indentation, blank line, and tmux -J joined soft-wrap PASS.
	posCases := []struct {
		name, msg, afterCap string
	}{
		{"python_exact_raw", "if ok:\n    print(1)\nprint(2)", "Codex\n› if ok:\n    print(1)\nprint(2)\n───\nctx 1k"},
		{"yaml_exact_indent", "items:\n  value: 1", "Codex\n› items:\n  value: 1\n───\nctx 1k"},
		{"blank_line_exact", "line 1\n\nline 2", "Codex\n› line 1\n\nline 2\n───\nctx 1k"},
		{"true_soft_wrap_tmux_j", "abcdefghijklmnopqrstuvwxyz0123456789", "Codex\n› abcdefghijklmnopqrstuvwxyz0123456789\n" + strings.Repeat("─", 22) + "\nctx 1k"},
	}
	for _, tc := range posCases {
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|codex|" + sid + "|deputy_b", nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return "Codex\n›\n───\nctx 1k", nil
				}
				return tc.afterCap, nil
			case "send-keys":
				if slices.Contains(args, "Enter") {
					enters++
				}
			}
			return "", nil
		}
		if err := replayTrioScreen(t, sdir, sid, "deputy_b", tc.msg, false, r, fgCodex); err != nil || enters != 1 {
			t.Fatalf("%s: expected positive control pass with 1 Enter, got err=%v enters=%d", tc.name, err, enters)
		}
	}
	if recs, _, err := readBusRecords(busPath, "deputy_b", 0); err != nil || len(recs) != len(posCases) {
		t.Fatalf("expected %d bus records for positive controls, got %d", len(posCases), len(recs))
	}
}

func TestCodexR4B07BladeReceiptIsolationFromTeamBladeManifest(t *testing.T) {
	mockAGYLogin(t)
	origRunner, origLook := bladeStreamRunner, bladeLookPath
	t.Cleanup(func() { bladeStreamRunner, bladeLookPath = origRunner, origLook })
	bladeLookPath = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
	bladeStreamRunner = func(_ context.Context, _ string, _ seatExecSpec, emit deltaFunc) error {
		emit("Verified.\nVERDICT: ACCEPT\nBLOCKERS: 0\n", false)
		return nil
	}

	for _, order := range [][]string{{"team", "team-blade"}, {"team-blade", "team"}} {
		sdir := testStateDir(t)
		repo := t.TempDir()
		runGitTest(t, repo, "init", "-q")
		_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n"), 0o600)
		runGitTest(t, repo, "add", "app.go")
		runGitTest(t, repo, "commit", "-q", "-m", "init")

		for _, sid := range order {
			plan, err := buildTrioPlan("tmux", sid, repo, "agy", "grok", "codex")
			if err != nil {
				t.Fatalf("buildTrioPlan(%s): %v", sid, err)
			}
			if err := saveTrioManifestWithState(sdir, plan, map[string]string{"lead": "%0", "deputy_a": "%1", "deputy_b": "%2"}); err != nil {
				t.Fatalf("saveTrioManifestWithState(%s): %v", sid, err)
			}
		}

		teamPath := filepath.Join(sdir, "trio", "team.json")
		teamBladePath := filepath.Join(sdir, "trio", "team-blade.json")
		origTeamBytes, err := os.ReadFile(teamPath)
		if err != nil {
			t.Fatal(err)
		}
		origTeamBladeBytes, err := os.ReadFile(teamBladePath)
		if err != nil {
			t.Fatal(err)
		}

		synthFile := filepath.Join(t.TempDir(), "spec.md")
		synthBody := "# Dual Session Isolation\nVerify blade receipts live under blade-receipts/.\n"
		_ = os.WriteFile(synthFile, []byte(synthBody), 0o600)
		sha16, shaErr := sealedDigest("bus-verdict", synthBody)
		if shaErr != nil {
			t.Fatal(shaErr)
		}

		// Repeated publishes for "team" across two tasks must NEVER touch trio/team.json or trio/team-blade.json!
		for _, tid := range []string{"round1", "round2"} {
			code, out, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo,
				"--target-file", synthFile, "--target-sha16", sha16, "--task-id", tid,
				"--state-dir", sdir, "--bus-session", "team", "--json")
			if code != 0 {
				t.Fatalf("order=%v tid=%s blade failed: code=%d out=%s diag=%s", order, tid, code, out, diag)
			}
		}

		afterTeamBytes, _ := os.ReadFile(teamPath)
		afterTeamBladeBytes, _ := os.ReadFile(teamBladePath)
		if !bytes.Equal(origTeamBytes, afterTeamBytes) {
			t.Fatalf("order=%v: trio/team.json bytes mutated!", order)
		}
		if !bytes.Equal(origTeamBladeBytes, afterTeamBladeBytes) {
			t.Fatalf("order=%v: trio/team-blade.json bytes mutated!", order)
		}
		tbManifest, err := loadTrioManifestFromState(sdir, "team-blade")
		if err != nil || tbManifest.Session != "team-blade" || len(tbManifest.Panes) != 3 {
			t.Fatalf("order=%v: team-blade manifest corrupted: err=%v m=%+v", order, err, tbManifest)
		}

		// Cross-vendor seal on "team" (deputy_a + blade) passes cleanly for both round1 and round2!
		_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", "team",
			"--from", "deputy_a", "--to", "all", "--task-id", "round2", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "xai")
		code, sealOut, diag := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", "team",
			"--file", synthFile, "--task-id", "round2", "--require-votes", "deputy_a,blade", "--require-cross-vendor", "--json")
		if code != 0 {
			t.Fatalf("order=%v: cross-vendor seal failed: code=%d diag=%q", order, code, diag)
		}
		var sResp struct {
			CrossVendorVerified bool `json:"cross_vendor_verified"`
		}
		_ = json.Unmarshal([]byte(sealOut), &sResp)
		if !sResp.CrossVendorVerified {
			t.Fatalf("order=%v: expected cross_vendor_verified=true, got %s", order, sealOut)
		}
	}
}

func TestCodexR4B12PromptFileExactIndentationAndVisibleSHA16(t *testing.T) {
	mockAGYLogin(t)
	origRunner, origLook := bladeStreamRunner, bladeLookPath
	t.Cleanup(func() { bladeStreamRunner, bladeLookPath = origRunner, origLook })
	bladeLookPath = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }

	var capturedPrompt string
	bladeStreamRunner = func(_ context.Context, _ string, spec seatExecSpec, emit deltaFunc) error {
		capturedPrompt = spec.Prompt
		emit("Exact prompt verified.\nVERDICT: ACCEPT\nBLOCKERS: 0\n", false)
		return nil
	}

	sdir := testStateDir(t)
	sid := "tongtou-r4-codex-b12"
	plan := trioPlan{Session: sid, Panes: []trioPanePlan{{Role: "lead", CLI: "codex", Provider: "openai"}}}
	if err := saveTrioManifestWithState(sdir, plan, map[string]string{"lead": "%0"}); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	tmpDir := t.TempDir()

	cases := []struct {
		name, taskID, body string
	}{
		{"indented_4_spaces", "t-indent", "    print(1)\nprint(2)"},
		{"unindented", "t-plain", "print(1)\nprint(2)"},
	}
	seenSHAs := map[string]bool{}
	for _, tc := range cases {
		pf := filepath.Join(tmpDir, tc.name+".txt")
		if err := os.WriteFile(pf, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		wantSHA, shaErr := sealedDigest("bus-verdict", tc.body)
		if shaErr != nil {
			t.Fatal(shaErr)
		}
		seenSHAs[wantSHA] = true

		capturedPrompt = ""
		code, out, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo,
			"--prompt-file", pf, "--target-sha16", wantSHA, "--task-id", tc.taskID,
			"--state-dir", sdir, "--bus-session", sid, "--json")
		if code != 0 {
			t.Fatalf("%s blade run failed: code=%d diag=%q", tc.name, code, diag)
		}
		if capturedPrompt != tc.body {
			t.Fatalf("%s: sent prompt mutated! got=%q want=%q", tc.name, capturedPrompt, tc.body)
		}
		recomputedSentSHA, shaErr := sealedDigest("bus-verdict", capturedPrompt)
		if shaErr != nil {
			t.Fatal(shaErr)
		}
		if recomputedSentSHA != wantSHA {
			t.Fatalf("%s: sent prompt sha16=%s != wantSHA=%s", tc.name, recomputedSentSHA, wantSHA)
		}
		var resp struct {
			Sealed           bool   `json:"sealed"`
			TargetBound      bool   `json:"target_bound"`
			TargetRedacted   bool   `json:"target_redacted"`
			TargetSHA16      string `json:"target_sha16"`
			TargetVisibleSHA string `json:"target_visible_sha16"`
			BusKind          string `json:"bus_kind"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("%s decode json: %v (%s)", tc.name, err, out)
		}
		if !resp.Sealed || !resp.TargetBound || resp.TargetRedacted || resp.BusKind != "vote" ||
			resp.TargetSHA16 != wantSHA || resp.TargetVisibleSHA != recomputedSentSHA {
			t.Fatalf("%s: expected exact bound vote matching sent prompt sha16=%s, got %+v", tc.name, wantSHA, resp)
		}
		if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
			"--file", pf, "--task-id", tc.taskID, "--require-votes", "blade"); code != 0 {
			t.Fatalf("%s: bus seal --require-votes blade failed: code=%d diag=%q", tc.name, code, diag)
		}
	}
	if len(seenSHAs) != 2 {
		t.Fatalf("indented and unindented drafts must produce distinct sha256_16 digests, got %v", seenSHAs)
	}
}
