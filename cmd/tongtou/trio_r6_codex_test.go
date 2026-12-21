package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCodexR6B01UnifiedInputBoundaryQuoteAndInteriorRule(t *testing.T) {
	sep40 := strings.Repeat("─", 40)

	// 1. First-probe classification for Codex R6 B01 Case 1 & layout variants.
	firstProbeBlock := []struct {
		name, screen, wantStatus, wantErr string
	}{
		{
			name:       "codex_r6_case1_markdown_quote_in_draft",
			screen:     "Codex\n›\nTab: 请检查 Ctrl+S 保存行为\n>\n" + sep40 + "\nctx 1k",
			wantStatus: seatStatusHasDraft,
			wantErr:    "ERR_SEAT_HAS_DRAFT",
		},
		{
			name:       "interior_short_hr_below_empty_prompt",
			screen:     "Codex\n›\n───\nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\nctx 1k",
			wantStatus: seatStatusHasDraft,
			wantErr:    "ERR_SEAT_HAS_DRAFT",
		},
		{
			name:       "same_glyph_empty_prompt_and_quote",
			screen:     "Grok 4.7\n>\nTab: 请检查 Ctrl+S 保存行为\n>\n" + sep40 + "\nctx 1k",
			wantStatus: seatStatusHasDraft,
			wantErr:    "ERR_SEAT_HAS_DRAFT",
		},
		{
			name:       "spoofed_fullwidth_hr_and_quote_inside_unboxed_draft",
			screen:     "Codex\n›\nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n>\n" + sep40 + "\nctx 1k",
			wantStatus: seatStatusHasDraft,
			wantErr:    "ERR_SEAT_HAS_DRAFT",
		},
		{
			name:       "ambiguous_multiple_nonempty_unbordered_prompts",
			screen:     "Grok 4.7\n> draft line 1\nTab: 请检查 Ctrl+S 保存行为\n>\n" + sep40 + "\nctx 1k",
			wantStatus: seatStatusUnknown,
			wantErr:    "ERR_SEAT_UNKNOWN",
		},
		{
			name:       "non_footer_line_below_bottom_separator",
			screen:     "Codex\n›\n" + sep40 + "\nunrecognized trailing prose",
			wantStatus: seatStatusHasDraft,
			wantErr:    "ERR_SEAT_HAS_DRAFT",
		},
	}

	sdir := testStateDir(t)
	sid := "tongtou-r6-codex-b01"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"}},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)
	fgCodex := mockFGProcList(procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex --no-alt-screen"})

	for _, tc := range firstProbeBlock {
		if st, det := classifyPaneScreen(tc.screen); st != tc.wantStatus {
			t.Fatalf("%s: expected %s, got %s (%s)", tc.name, tc.wantStatus, st, det)
		}
		for _, reset := range []bool{false, true} {
			keys := 0
			r := func(_ string, args ...string) (string, error) {
				switch args[0] {
				case "display-message":
					return "%23|401|codex|" + sid + "|deputy_b||40", nil
				case "capture-pane":
					return tc.screen, nil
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
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || keys != 0 {
				t.Fatalf("%s reset=%v: expected %s with 0 keys, got err=%v keys=%d", tc.name, reset, tc.wantErr, err, keys)
			}
		}
	}

	// 2. Second-probe (pre-Enter) MUST reject ALL Codex R6 B01 Case 1 & Case 2 counterexamples with 0 Enter & 0 bus records.
	secondProbeBlock := []struct {
		name, msg, afterCap, wantErr string
		reset                        bool
	}{
		{
			name:     "case1_send_after_quote",
			msg:      "核对",
			afterCap: "Codex\n›\nTab: 请检查 Ctrl+S 保存行为\n> 核对\n" + sep40 + "\nctx 1k",
			wantErr:  "ERR_DRAFT_OWNERSHIP_MISMATCH",
		},
		{
			name:     "case1_reset_after_quote",
			reset:    true,
			afterCap: "Codex\n›\nTab: 请检查 Ctrl+S 保存行为\n> /new\n" + sep40 + "\nctx 1k",
			wantErr:  "ERR_DRAFT_OWNERSHIP_MISMATCH",
		},
		{
			name:     "case2_send_with_interior_short_hr",
			msg:      "核对",
			afterCap: "Codex\n› 核对\n───\nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\nctx 1k",
			wantErr:  "ERR_DRAFT_OWNERSHIP_MISMATCH",
		},
		{
			name:     "case2_reset_with_interior_short_hr_qingpingxian",
			reset:    true,
			afterCap: "Codex\n› /new\n───\n请检查 Ctrl+S 保存后清屏线是否消失\n" + sep40 + "\nctx 1k",
			wantErr:  "ERR_DRAFT_OWNERSHIP_MISMATCH",
		},
		{
			name:     "case2_interior_short_hr_directly_above_real_border",
			msg:      "核对",
			afterCap: "Codex\n› 核对\n───\n" + sep40 + "\nctx 1k",
			wantErr:  "ERR_DRAFT_OWNERSHIP_MISMATCH",
		},
		{
			name:     "case2_non_footer_below_border",
			msg:      "核对",
			afterCap: "Codex\n› 核对\n" + sep40 + "\nTab: 请检查 Ctrl+S 保存行为",
			wantErr:  "ERR_DRAFT_OWNERSHIP_MISMATCH",
		},
		{
			name:     "case1_ambiguous_two_gt_candidates",
			msg:      "核对",
			afterCap: "Grok 4.7\n> earlier draft\n> 核对\n" + sep40 + "\nctx 1k",
			wantErr:  "ERR_PRE_ENTER_ABORT",
		},
	}
	for _, tc := range secondProbeBlock {
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|codex|" + sid + "|deputy_b||40", nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return "Codex\n›\n" + sep40 + "\nctx 1k", nil
				}
				return tc.afterCap, nil
			case "send-keys":
				if slices.Contains(args, "Enter") {
					enters++
				}
			}
			return "", nil
		}
		err := replayTrioScreen(t, sdir, sid, "deputy_b", tc.msg, tc.reset, r, fgCodex)
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) || enters != 0 {
			t.Fatalf("%s: expected %s with 0 Enter, got err=%v enters=%d", tc.name, tc.wantErr, err, enters)
		}
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, err := readBusLedger(busPath, "", 0); err != nil || len(recs) != 0 {
		t.Fatalf("R6 B01 rejected operations must write 0 bus records, got %d", len(recs))
	}

	// 3. Positive controls: boxed composer isolated by matching top+bottom borders, and Codex sending multi-line quote.
	boxedIdle := "Grok 4.7\n> earlier turn\nAssistant output:\n> quoted line\n" + sep40 + "\n> \n" + sep40 + "\nctx 1k"
	if st, det := classifyPaneScreen(boxedIdle); st != seatStatusReadyIdle {
		t.Fatalf("boxed composer with matching top/bottom borders should be READY_IDLE, got %s (%s)", st, det)
	}
	posCases := []struct {
		name, firstCap, msg, afterCap string
	}{
		{
			name:     "boxed_composer_multiline_quote",
			firstCap: boxedIdle,
			msg:      "核对\n> 引用行",
			afterCap: "Grok 4.7\n> earlier turn\nAssistant output:\n> quoted line\n" + sep40 + "\n> 核对\n> 引用行\n" + sep40 + "\nctx 1k",
		},
		{
			name:     "codex_multiline_markdown_quote_and_hr",
			firstCap: "Codex\n›\n" + sep40 + "\nctx 1k",
			msg:      "核对\n───\n> 引用行",
			afterCap: "Codex\n› 核对\n───\n> 引用行\n" + sep40 + "\nctx 1k",
		},
	}
	for _, tc := range posCases {
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|codex|" + sid + "|deputy_b||40", nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return tc.firstCap, nil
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
		t.Fatalf("expected %d bus records for B01 positive controls, got %d", len(posCases), len(recs))
	}
}

func TestCodexR6B03TrustTmuxJoinFlagPairedBoundaryAndRealTmux(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-r6-codex-b03"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"}},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)
	fgCodex := mockFGProcList(procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex --no-alt-screen"})

	sep40 := strings.Repeat("─", 40)
	meta40 := "%23|401|codex|" + sid + "|deputy_b|" + sdir + "|40"

	// 1. Deterministic paired replay of Codex R6 B03 4-row table (col 38, 39, 40 explicit vs col 40 -J joined soft-wrap).
	msgN27 := "amount = " + strings.Repeat("1", 27) + "0"
	msgN28 := "amount = " + strings.Repeat("1", 28) + "0"
	msgN29 := "amount = " + strings.Repeat("1", 29) + "0"

	negCases := []struct {
		name, msg, afterCap string
	}{
		{"n27_col38_explicit_nl", msgN27, "Codex\n› amount = " + strings.Repeat("1", 27) + "\n0\n" + sep40 + "\nctx 1k"},
		{"n28_col39_explicit_nl", msgN28, "Codex\n› amount = " + strings.Repeat("1", 28) + "\n0\n" + sep40 + "\nctx 1k"},
		{"n29_col40_explicit_nl", msgN29, "Codex\n› amount = " + strings.Repeat("1", 29) + "\n0\n" + sep40 + "\nctx 1k"},
		{"yaml_top_level_vs_indented", "items:\nvalue: 1", "Codex\n› items:\n  value: 1\n" + sep40 + "\nctx 1k"},
	}
	for _, tc := range negCases {
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return meta40, nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return "Codex\n›\n" + sep40 + "\nctx 1k", nil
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
		t.Fatalf("R6 B03 explicit-newline cases must write 0 bus records, got %d", len(recs))
	}

	posCases := []struct {
		name, msg, afterCap string
	}{
		{"n29_col40_soft_wrap_tmux_j", msgN29, "Codex\n› " + msgN29 + "\n" + sep40 + "\nctx 1k"},
		{"yaml_nested_exact_indent", "items:\n  value: 1", "Codex\n› items:\n  value: 1\n" + sep40 + "\nctx 1k"},
	}
	for _, tc := range posCases {
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return meta40, nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return "Codex\n›\n" + sep40 + "\nctx 1k", nil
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
			t.Fatalf("%s: expected pass with 1 Enter, got err=%v enters=%d", tc.name, err, enters)
		}
	}
	if recs, _, err := readBusRecords(busPath, "deputy_b", 0); err != nil || len(recs) != len(posCases) {
		t.Fatalf("expected %d bus records for deterministic positive controls, got %d", len(posCases), len(recs))
	}

	// 2. Real isolated tmux 40-col pane verification: capture actual `tmux capture-pane -p -J -S -40`
	// outputs for explicit hard newlines (col 39 & col 40) vs true terminal soft-wrap (col 40 ASCII & CJK),
	// and replay them through runTrioControlledSendWithDeps.
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		return
	}
	tmuxTmp, err := os.MkdirTemp("/tmp", "tt-r6-b03-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmuxTmp) })
	sock := filepath.Join(tmuxTmp, "tmux.sock")
	t.Cleanup(func() { _ = exec.Command(tmuxBin, "-S", sock, "kill-server").Run() })

	captureRealPane := func(sessName, ttyPayload string) string {
		if out, err := exec.Command(tmuxBin, "-S", sock, "-f", "/dev/null", "new-session", "-d", "-s", sessName, "-x", "40", "-y", "12", "sleep 30").CombinedOutput(); err != nil {
			t.Fatalf("tmux new-session %s failed: %v (%s)", sessName, err, string(out))
		}
		ttyOut, err := exec.Command(tmuxBin, "-S", sock, "display-message", "-p", "-t", sessName+":0.0", "#{pane_tty}").Output()
		if err != nil {
			t.Fatalf("tmux pane_tty failed: %v", err)
		}
		ttyPath := strings.TrimSpace(string(ttyOut))
		f, err := os.OpenFile(ttyPath, os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("open pane tty %s: %v", ttyPath, err)
		}
		_, _ = f.WriteString("\x1b[3J\x1b[2J\x1b[H" + ttyPayload)
		_ = f.Close()
		time.Sleep(100 * time.Millisecond)
		capOut, err := exec.Command(tmuxBin, "-S", sock, "capture-pane", "-p", "-J", "-S", "-40", "-t", sessName+":0.0").Output()
		if err != nil {
			t.Fatalf("tmux capture-pane -J failed: %v", err)
		}
		_ = exec.Command(tmuxBin, "-S", sock, "kill-session", "-t", "="+sessName).Run()
		return string(capOut)
	}

	cjkMsg := "abcdefghijklmnopqrstuvwxyz0123456789a测试"
	realCases := []struct {
		name, msg, ttyPayload string
		wantPass              bool
	}{
		{
			name:       "real_tmux_n28_col39_explicit_nl",
			msg:        msgN28,
			ttyPayload: "Codex\r\n› amount = " + strings.Repeat("1", 28) + "\r\n0\r\n" + sep40 + "\r\nctx 1k",
			wantPass:   false,
		},
		{
			name:       "real_tmux_n29_col40_explicit_nl",
			msg:        msgN29,
			ttyPayload: "Codex\r\n› amount = " + strings.Repeat("1", 29) + "\r\n0\r\n" + sep40 + "\r\nctx 1k",
			wantPass:   false,
		},
		{
			name:       "real_tmux_n29_col40_soft_wrap",
			msg:        msgN29,
			ttyPayload: "Codex\r\n› " + msgN29 + "\r\n" + sep40 + "\r\nctx 1k",
			wantPass:   true,
		},
		{
			name:       "real_tmux_cjk_edge_soft_wrap",
			msg:        cjkMsg,
			ttyPayload: "Codex\r\n› " + cjkMsg + "\r\n" + sep40 + "\r\nctx 1k",
			wantPass:   true,
		},
	}

	beforeRecs, _, _ := readBusRecords(busPath, "deputy_b", 0)
	expectedAdded := 0
	for i, tc := range realCases {
		realCap := captureRealPane(strings.ReplaceAll(tc.name, "_", "-")[:min(20, len(tc.name))]+string(rune('a'+i)), tc.ttyPayload)
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return meta40, nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return "Codex\n›\n" + sep40 + "\nctx 1k", nil
				}
				return realCap, nil
			case "send-keys":
				if slices.Contains(args, "Enter") {
					enters++
				}
			}
			return "", nil
		}
		err := replayTrioScreen(t, sdir, sid, "deputy_b", tc.msg, false, r, fgCodex)
		if tc.wantPass {
			expectedAdded++
			if err != nil || enters != 1 {
				t.Fatalf("%s: expected pass with 1 Enter, got err=%v enters=%d cap=%q", tc.name, err, enters, realCap)
			}
		} else {
			if err == nil || !strings.Contains(err.Error(), "ERR_DRAFT_OWNERSHIP_MISMATCH") || enters != 0 {
				t.Fatalf("%s: expected ERR_DRAFT_OWNERSHIP_MISMATCH with 0 Enter, got err=%v enters=%d cap=%q", tc.name, err, enters, realCap)
			}
		}
	}
	afterRecs, _, _ := readBusRecords(busPath, "deputy_b", 0)
	if len(afterRecs)-len(beforeRecs) != expectedAdded {
		t.Fatalf("real tmux replay bus delta: got %d, want %d", len(afterRecs)-len(beforeRecs), expectedAdded)
	}
}
