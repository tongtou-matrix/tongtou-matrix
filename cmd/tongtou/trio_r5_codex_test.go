package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestCodexR5B01SeparatorBoundedInputRegion(t *testing.T) {
	// 1. Both Codex R5 counterexamples (with AND without separator) MUST be HAS_DRAFT.
	draftScreens := []struct {
		name, screen string
	}{
		{"qingpingxian_above_sep", "Codex\n›\n请检查 Ctrl+S 保存后清屏线是否消失\n───\nctx 1k"},
		{"tab_prefix_above_sep", "Codex\n›\nTab: 请检查 Ctrl+S 保存行为\n───\nctx 1k"},
		{"ctx_inside_input_box", "Codex\n›\nctx 1k\n───\nctx 1k"},
		{"qingpingxian_no_sep", "Codex\n›\n请检查 Ctrl+S 保存后清屏线是否消失\nctx 1k"},
		{"tab_prefix_no_sep", "Codex\n›\nTab: 请检查 Ctrl+S 保存行为\nctx 1k"},
	}
	if isKnownStatusChromeLine("请检查 Ctrl+S 保存后清屏线是否消失") {
		t.Fatal("user prose containing 清屏线 must NEVER match isKnownStatusChromeLine")
	}
	if isKnownStatusChromeLine("Tab: 请检查 Ctrl+S 保存行为") {
		t.Fatal("user prose starting with Tab: must NEVER match isKnownStatusChromeLine")
	}
	for _, tc := range draftScreens {
		if st, det := classifyPaneScreen(tc.screen); st != seatStatusHasDraft {
			t.Fatalf("%s: expected HAS_DRAFT, got %s (%s)", tc.name, st, det)
		}
	}

	// Real structured quota/status footers below separator (or without prose) remain READY_IDLE.
	idleScreens := []string{
		"Codex\n›\n───\nctx 1k",
		"Codex\n›\n───\n● | ctx 42% (108.0k/256k) | 收口线 300k · /usage查总额",
		"Codex\n›\n───\n● │ ctx 未知 │ 清屏线 300k (/usage)",
		"Codex\n›\n───\nShift+Tab:mode │ ? for shortcuts",
	}
	for _, scr := range idleScreens {
		if st, det := classifyPaneScreen(scr); st != seatStatusReadyIdle {
			t.Fatalf("expected READY_IDLE for real footer screen %q, got %s (%s)", scr, st, det)
		}
	}

	sdir := testStateDir(t)
	sid := "tongtou-r5-codex-b01"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"}},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)
	fgCodex := mockFGProcList(procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex --no-alt-screen"})

	// 2. First probe rejects BOTH send and reset with 0 keys & 0 bus records.
	for _, scr := range []string{
		"Codex\n›\n请检查 Ctrl+S 保存后清屏线是否消失\n───\nctx 1k",
		"Codex\n›\nTab: 请检查 Ctrl+S 保存行为\n───\nctx 1k",
	} {
		for _, reset := range []bool{false, true} {
			keys := 0
			r := func(_ string, args ...string) (string, error) {
				switch args[0] {
				case "display-message":
					return "%23|401|codex|" + sid + "|deputy_b||40", nil
				case "capture-pane":
					return scr, nil
				default:
					keys++
					return "", nil
				}
			}
			msg := "核对"
			if reset {
				msg = ""
			}
			err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", msg, reset, r, fgCodex)
			if err == nil || !strings.Contains(err.Error(), "ERR_SEAT_HAS_DRAFT") || keys != 0 {
				t.Fatalf("first-probe reset=%v screen=%q: expected ERR_SEAT_HAS_DRAFT with 0 keys, got err=%v keys=%d", reset, scr, err, keys)
			}
		}
	}

	// 3. Second probe (pre-Enter) ALSO rejects BOTH send and reset when continuation above separator survives!
	secondProbeCases := []struct {
		name, msg, afterCap string
		reset               bool
	}{
		{"send_qingpingxian", "核对", "Codex\n› 核对\n请检查 Ctrl+S 保存后清屏线是否消失\n───\nctx 1k", false},
		{"reset_qingpingxian", "", "Codex\n› /new\n请检查 Ctrl+S 保存后清屏线是否消失\n───\nctx 1k", true},
		{"send_tab_prefix", "核对", "Codex\n› 核对\nTab: 请检查 Ctrl+S 保存行为\n───\nctx 1k", false},
		{"reset_tab_prefix", "", "Codex\n› /new\nTab: 请检查 Ctrl+S 保存行为\n───\nctx 1k", true},
	}
	for _, tc := range secondProbeCases {
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|codex|" + sid + "|deputy_b||40", nil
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
		err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", tc.msg, tc.reset, r, fgCodex)
		if err == nil || !strings.Contains(err.Error(), "ERR_DRAFT_OWNERSHIP_MISMATCH") || enters != 0 {
			t.Fatalf("%s: expected ERR_DRAFT_OWNERSHIP_MISMATCH with 0 Enter, got err=%v enters=%d", tc.name, err, enters)
		}
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != 0 {
		t.Fatalf("R5 B01 rejected operations must write 0 bus records, got %d", len(recs))
	}
}

func TestCodexR5B03WidthVerifiedSoftWrapAndSingleIndentationRule(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-r5-codex-b03"
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"}},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)
	fgCodex := mockFGProcList(procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex --no-alt-screen"})

	sep40 := strings.Repeat("─", 40)

	// 1. ALL 4 negative Codex R5 counterexamples MUST fail with ERR_DRAFT_OWNERSHIP_MISMATCH, 0 Enter, 0 bus records.
	// Tested with 6-field display-message (inferring width 40 from sep40) AND 7-field display-message (explicit PaneWidth=40).
	negCases := []struct {
		name, msg, afterCap, meta string
	}{
		{"hard_newline_11_bytes_sep40", "amount = 1000", "Codex\n› amount = 10\n00\n" + sep40 + "\nctx 1k", "%23|401|codex|" + sid + "|deputy_b|" + sdir},
		{"hard_newline_12_bytes_sep40", "amount = 1000", "Codex\n› amount = 100\n0\n" + sep40 + "\nctx 1k", "%23|401|codex|" + sid + "|deputy_b|" + sdir},
		{"hard_newline_12_bytes_pane40", "amount = 1000", "Codex\n› amount = 100\n0\n───\nctx 1k", "%23|401|codex|" + sid + "|deputy_b|" + sdir + "|40"},
		{"hard_newline_indented_sep40", "amount = 1000", "Codex\n› amount = 100\n  0\n" + sep40 + "\nctx 1k", "%23|401|codex|" + sid + "|deputy_b|" + sdir},
		{"yaml_top_level_vs_indented_screen", "items:\nvalue: 1", "Codex\n› items:\n  value: 1\n" + sep40 + "\nctx 1k", "%23|401|codex|" + sid + "|deputy_b|" + sdir + "|40"},
		{"soft_wrap_extra_leading_spaces", "abcdefghijklmnopqrstuvwxyz0123456789abcdef", "Codex\n› abcdefghijklmnopqrstuvwxyz0123456789ab\n  cdef\n" + sep40 + "\nctx 1k", "%23|401|codex|" + sid + "|deputy_b|" + sdir + "|40"},
	}
	for _, tc := range negCases {
		caps, enters := 0, 0
		sawJoinFlag := false
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return tc.meta, nil
			case "capture-pane":
				if slices.Contains(args, "-J") {
					sawJoinFlag = true
				}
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
		err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", tc.msg, false, r, fgCodex)
		if err == nil || !strings.Contains(err.Error(), "ERR_DRAFT_OWNERSHIP_MISMATCH") || enters != 0 {
			t.Fatalf("%s: expected ERR_DRAFT_OWNERSHIP_MISMATCH with 0 Enter, got err=%v enters=%d", tc.name, err, enters)
		}
		if !sawJoinFlag {
			t.Fatalf("%s: expected capture-pane to pass -J flag", tc.name)
		}
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != 0 {
		t.Fatalf("all R5 B03 negative counterexamples must write 0 bus records, got %d", len(recs))
	}

	// 2. Positive controls: exact indented YAML, genuine 40-col full-width soft wrap (44 chars), and CJK right-edge wrap (39 cells on 40-col).
	posCases := []struct {
		name, msg, afterCap, meta string
	}{
		{
			name:     "yaml_nested_exact_indent",
			msg:      "items:\n  value: 1",
			afterCap: "Codex\n› items:\n  value: 1\n" + sep40 + "\nctx 1k",
			meta:     "%23|401|codex|" + sid + "|deputy_b|" + sdir + "|40",
		},
		{
			name:     "genuine_40col_full_width_soft_wrap",
			msg:      "abcdefghijklmnopqrstuvwxyz0123456789abcd1234",
			afterCap: "Codex\n› abcdefghijklmnopqrstuvwxyz0123456789ab\ncd1234\n" + sep40 + "\nctx 1k",
			meta:     "%23|401|codex|" + sid + "|deputy_b|" + sdir,
		},
		{
			name:     "genuine_40col_cjk_edge_soft_wrap",
			msg:      "abcdefghijklmnopqrstuvwxyz0123456789a测试",
			afterCap: "Codex\n› abcdefghijklmnopqrstuvwxyz0123456789a\n测试\n───\nctx 1k",
			meta:     "%23|401|codex|" + sid + "|deputy_b|" + sdir + "|40",
		},
	}
	for _, tc := range posCases {
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return tc.meta, nil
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
		if err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", tc.msg, false, r, fgCodex); err != nil || enters != 1 {
			t.Fatalf("%s: expected positive control pass with 1 Enter, got err=%v enters=%d", tc.name, err, enters)
		}
	}
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != len(posCases) {
		t.Fatalf("expected %d bus records for R5 B03 positive controls, got %d", len(posCases), len(recs))
	}
}
