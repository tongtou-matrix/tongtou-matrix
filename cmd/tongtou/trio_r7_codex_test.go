package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func setupR7CodexSeat(t *testing.T, sid string) (string, procListFn) {
	t.Helper()
	sdir := testStateDir(t)
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TONGTOU_SEAT", "lead")
	raw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "iterm2", Worktree: sdir, TmuxPath: "/usr/bin/tmux",
		Panes: []trioPaneManifest{{Role: "deputy_b", CLI: "codex", TmuxSession: sid + "-b"}},
	})
	_ = writeManifestForTest(t, sdir, sid, raw)
	fgCodex := mockFGProcList(procEntry{PID: 401, PPID: 1, Stat: "S+", Comm: "codex", Args: "codex --no-alt-screen"})
	return sdir, fgCodex
}

func TestCodexR7B01LongDraftNo25LineTruncation(t *testing.T) {
	sdir, fgCodex := setupR7CodexSeat(t, "tongtou-r7-codex-longdraft")
	sep40 := strings.Repeat("─", 40)

	// 22, 23, 24, 35 repeated "正文\n" lines -> 23, 24, 25, 36 non-empty lines between › and trailing "> ".
	for _, repeatN := range []int{22, 23, 24, 35} {
		body := strings.Repeat("正文\n", repeatN) + "Tab: 请检查 Ctrl+S 保存行为\n"
		firstScreen := "Codex\n›\n" + body + "> \n" + sep40 + "\nctx 1k"
		if st, det := classifyPaneScreen(firstScreen); st != seatStatusHasDraft {
			t.Fatalf("repeat=%d: first-probe expected HAS_DRAFT, got %s (%s)", repeatN, st, det)
		}

		// First probe: both dispatch ("核对") and reset ("/new") MUST fail closed with 0 keys.
		for _, reset := range []bool{false, true} {
			keys := 0
			r := func(_ string, args ...string) (string, error) {
				switch args[0] {
				case "display-message":
					return "%23|401|codex|tongtou-r7-codex-longdraft|deputy_b||40", nil
				case "capture-pane":
					return firstScreen, nil
				default:
					keys++
					return "", nil
				}
			}
			msg := "核对"
			if reset {
				msg = ""
			}
			err := runTrioControlledSendWithDeps(sdir, "tongtou-r7-codex-longdraft", "deputy_b", msg, reset, r, fgCodex)
			if err == nil || !strings.Contains(err.Error(), "ERR_SEAT_HAS_DRAFT") || keys != 0 {
				t.Fatalf("repeat=%d first-probe reset=%v: expected ERR_SEAT_HAS_DRAFT with 0 keys, got err=%v keys=%d", repeatN, reset, err, keys)
			}
		}

		// Second probe (even when first probe was clean idle): MUST reject with 0 Enter.
		for _, tc := range []struct {
			name, msg, typed string
			reset            bool
		}{
			{"dispatch", "核对", "核对", false},
			{"reset", "", "/new", true},
		} {
			afterCap := "Codex\n›\n" + body + "> " + tc.typed + "\n" + sep40 + "\nctx 1k"
			caps, enters := 0, 0
			r := func(_ string, args ...string) (string, error) {
				switch args[0] {
				case "display-message":
					return "%23|401|codex|tongtou-r7-codex-longdraft|deputy_b||40", nil
				case "capture-pane":
					caps++
					if caps == 1 {
						return "Codex\n›\n" + sep40 + "\nctx 1k", nil
					}
					return afterCap, nil
				case "send-keys":
					if slices.Contains(args, "Enter") {
						enters++
					}
				}
				return "", nil
			}
			err := runTrioControlledSendWithDeps(sdir, "tongtou-r7-codex-longdraft", "deputy_b", tc.msg, tc.reset, r, fgCodex)
			if err == nil || !strings.Contains(err.Error(), "ERR_DRAFT_OWNERSHIP_MISMATCH") || enters != 0 {
				t.Fatalf("repeat=%d second-probe %s: expected ERR_DRAFT_OWNERSHIP_MISMATCH with 0 Enter, got err=%v enters=%d", repeatN, tc.name, err, enters)
			}
		}
	}

	busPath, _ := resolveBusFile(sdir, "tongtou-r7-codex-longdraft")
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != 0 {
		t.Fatalf("long-draft rejected sends/resets must write 0 bus records, got %d", len(recs))
	}
}

func TestCodexR7B01AmbiguousEqualWidthTopBorders(t *testing.T) {
	sid := "tongtou-r7-codex-borders"
	sdir, fgCodex := setupR7CodexSeat(t, sid)
	sep40 := strings.Repeat("─", 40)

	negCases := []struct {
		name           string
		firstScreen    string
		secondDispatch string
		secondReset    string
		wantFirstStat  string
		wantFirstErr   string
		wantSecondErr  string
	}{
		{
			name:           "three_rules_chevron_prompt",
			firstScreen:    "Codex\n" + sep40 + "\n› draft line 1\nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n› \n" + sep40 + "\nctx 1k",
			secondDispatch: "Codex\n" + sep40 + "\n› draft line 1\nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n› 核对\n" + sep40 + "\nctx 1k",
			secondReset:    "Codex\n" + sep40 + "\n› draft line 1\nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n› /new\n" + sep40 + "\nctx 1k",
			wantFirstStat:  seatStatusUnknown,
			wantFirstErr:   "ERR_SEAT_UNKNOWN",
			wantSecondErr:  "ERR_PRE_ENTER_ABORT",
		},
		{
			name:           "three_rules_ascii_gt_prompt",
			firstScreen:    "Codex\n" + sep40 + "\n> draft line 1\nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n> \n" + sep40 + "\nctx 1k",
			secondDispatch: "Codex\n" + sep40 + "\n> draft line 1\nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n> 核对\n" + sep40 + "\nctx 1k",
			secondReset:    "Codex\n" + sep40 + "\n> draft line 1\nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n> /new\n" + sep40 + "\nctx 1k",
			wantFirstStat:  seatStatusUnknown,
			wantFirstErr:   "ERR_SEAT_UNKNOWN",
			wantSecondErr:  "ERR_PRE_ENTER_ABORT",
		},
		{
			name:           "three_rules_spoofed_middle_quote_box",
			firstScreen:    "Codex\n› draft line 1\n" + sep40 + "\n> quote\n" + sep40 + "\n› \n" + sep40 + "\nctx 1k",
			secondDispatch: "Codex\n› draft line 1\n" + sep40 + "\n> quote\n" + sep40 + "\n› 核对\n" + sep40 + "\nctx 1k",
			secondReset:    "Codex\n› draft line 1\n" + sep40 + "\n> quote\n" + sep40 + "\n› /new\n" + sep40 + "\nctx 1k",
			wantFirstStat:  seatStatusUnknown,
			wantFirstErr:   "ERR_SEAT_UNKNOWN",
			wantSecondErr:  "ERR_PRE_ENTER_ABORT",
		},
		{
			name:           "three_rules_empty_earlier_boxed_prompt",
			firstScreen:    "Codex\n" + sep40 + "\n› \nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n› \n" + sep40 + "\nctx 1k",
			secondDispatch: "Codex\n" + sep40 + "\n› \nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n› 核对\n" + sep40 + "\nctx 1k",
			secondReset:    "Codex\n" + sep40 + "\n› \nTab: 请检查 Ctrl+S 保存行为\n" + sep40 + "\n› /new\n" + sep40 + "\nctx 1k",
			wantFirstStat:  seatStatusHasDraft,
			wantFirstErr:   "ERR_SEAT_HAS_DRAFT",
			wantSecondErr:  "ERR_DRAFT_OWNERSHIP_MISMATCH",
		},
	}

	for _, tc := range negCases {
		if st, det := classifyPaneScreen(tc.firstScreen); st != tc.wantFirstStat {
			t.Fatalf("%s: first-probe expected %s, got %s (%s)", tc.name, tc.wantFirstStat, st, det)
		}
		// First probe: dispatch and reset MUST fail closed with 0 keys.
		for _, reset := range []bool{false, true} {
			keys := 0
			r := func(_ string, args ...string) (string, error) {
				switch args[0] {
				case "display-message":
					return "%23|401|codex|" + sid + "|deputy_b||40", nil
				case "capture-pane":
					return tc.firstScreen, nil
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
			if err == nil || !strings.Contains(err.Error(), tc.wantFirstErr) || keys != 0 {
				t.Fatalf("%s first-probe reset=%v: expected %s with 0 keys, got err=%v keys=%d", tc.name, reset, tc.wantFirstErr, err, keys)
			}
		}
		// Second probe: dispatch and reset MUST fail closed with 0 Enter.
		for _, sc := range []struct {
			kind, msg, afterCap string
			reset               bool
		}{
			{"dispatch", "核对", tc.secondDispatch, false},
			{"reset", "", tc.secondReset, true},
		} {
			caps, enters := 0, 0
			r := func(_ string, args ...string) (string, error) {
				switch args[0] {
				case "display-message":
					return "%23|401|codex|" + sid + "|deputy_b||40", nil
				case "capture-pane":
					caps++
					if caps == 1 {
						return "Codex\n" + sep40 + "\n› \n" + sep40 + "\nctx 1k", nil
					}
					return sc.afterCap, nil
				case "send-keys":
					if slices.Contains(args, "Enter") {
						enters++
					}
				}
				return "", nil
			}
			err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", sc.msg, sc.reset, r, fgCodex)
			if err == nil || !strings.Contains(err.Error(), tc.wantSecondErr) || enters != 0 {
				t.Fatalf("%s second-probe %s: expected %s with 0 Enter, got err=%v enters=%d", tc.name, sc.kind, tc.wantSecondErr, err, enters)
			}
		}
	}

	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != 0 {
		t.Fatalf("ambiguous top-border rejections must write 0 bus records, got %d", len(recs))
	}

	// Positive controls: standard 2-rule boxed composer & non-prompt assistant HR remain READY_IDLE.
	assistantHRIdle := "Grok 4.7\n" + sep40 + "\nAssistant summary section\n" + sep40 + "\n> \n" + sep40 + "\nGrok 4.7 (medium)"
	if st, det := classifyPaneScreen(assistantHRIdle); st != seatStatusReadyIdle {
		t.Fatalf("assistant HR without prompt above single composer box should be READY_IDLE, got %s (%s)", st, det)
	}
	posCases := []struct {
		name, firstCap, msg, afterCap string
		reset                         bool
	}{
		{
			name:     "codex_2rule_dispatch",
			firstCap: "Codex\n" + sep40 + "\n› \n" + sep40 + "\nctx 1k",
			msg:      "核对",
			afterCap: "Codex\n" + sep40 + "\n› 核对\n" + sep40 + "\nctx 1k",
		},
		{
			name:     "codex_2rule_reset",
			firstCap: "Codex\n" + sep40 + "\n› \n" + sep40 + "\nctx 1k",
			reset:    true,
			afterCap: "Codex\n" + sep40 + "\n› /new\n" + sep40 + "\nctx 1k",
		},
		{
			name:     "grok_2rule_dispatch",
			firstCap: "Grok Build 1.0.112\n" + sep40 + "\n> \n" + sep40 + "\nGrok 4.7 (medium)",
			msg:      "核对",
			afterCap: "Grok Build 1.0.112\n" + sep40 + "\n> 核对\n" + sep40 + "\nGrok 4.7 (medium)",
		},
	}
	for _, tc := range posCases {
		if st, det := classifyPaneScreen(tc.firstCap); st != seatStatusReadyIdle {
			t.Fatalf("%s: expected READY_IDLE, got %s (%s)", tc.name, st, det)
		}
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
		if err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", tc.msg, tc.reset, r, fgCodex); err != nil || enters != 1 {
			t.Fatalf("%s: expected pass with 1 Enter, got err=%v enters=%d", tc.name, err, enters)
		}
	}
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != len(posCases) {
		t.Fatalf("expected %d bus records for 2-rule positive controls, got %d", len(posCases), len(recs))
	}
}

func TestCodexR7B01FullLineStrictStatusFooterValidation(t *testing.T) {
	// 1. Unit checks: trailing prose or standalone non-anchor tokens MUST NEVER match footer.
	mustRejectFooters := []string{
		"ctx 1k 只是示例，请保留",
		"ctx 1k please keep this",
		"ctx 1k · 只是示例，请保留",
		"ctx 1k · /只是示例，请保留",
		"ctx 1k · /new",
		"ctx 1k | 请检查这个数值",
		"Grok 4.7 请保留正文",
		"Grok 4.7 请帮我检查这个 bug",
		"Grok 4.7 · 请保留正文",
		"Grok 4.7 (请保留正文)",
		"gpt-6.3-astra 请保留正文",
		"gpt-5.4 只是测试文本",
		"gpt-6.3-astra · 只是测试文本",
		"? for shortcuts 这是正文",
		"50% left 这是正文",
		"Shift+Tab:mode 这是正文",
		"Claude Sonnet 4.6 请帮我审查",
		"Gemini 4 Neon 请帮我看看",
		"~/Desktop/projects2",
		"high",
		"●",
		"ctx 1k · ",
	}
	for _, ln := range mustRejectFooters {
		if isKnownStatusFooterLine(ln) {
			t.Fatalf("isKnownStatusFooterLine must REJECT prose/non-footer line %q", ln)
		}
	}

	// Genuine full-line CLI status footers MUST match cleanly.
	mustAcceptFooters := []string{
		"ctx 1k",
		"● | ctx 11% | G5h 已用4.4% G周 已用78% | C5h 已用0% C周 已用65%",
		"● | ctx 42% (108.0k/256k) | 收口线 300k · /usage查总额",
		"● │ ctx 未知 │ 清屏线 300k (/usage)",
		"● | ctx 12% | Codex 5h 已用 12% · 周 45% | 3×建议/new",
		"Grok 4.7 (medium) · always-approve",
		"Grok Build 1.0.112",
		"gpt-6.3-astra high · ~/Desktop/projects2/TongtouMatrix/tongtou-matrix",
		"gpt-5.4 high · 95% left · ~/work/repo",
		"Gemini 4 Neon · high",
		"← for agents · ? for shortcuts",
		"▲ 1 warning · f2 to view",
		"Claude Sonnet 4.6 (high) · 88% context left",
	}
	for _, ln := range mustAcceptFooters {
		if !isKnownStatusFooterLine(ln) {
			t.Fatalf("isKnownStatusFooterLine must ACCEPT genuine footer %q", ln)
		}
	}

	// 2. End-to-end first-probe & second-probe rejection for prose-suffixed footer lines.
	sid := "tongtou-r7-codex-footer"
	sdir, fgCodex := setupR7CodexSeat(t, sid)
	negScreens := []struct {
		name, firstScreen, afterDispatch, afterReset string
	}{
		{
			name:          "ctx_prose_with_short_hr",
			firstScreen:   "Codex\n› \n───\nctx 1k 只是示例，请保留",
			afterDispatch: "Codex\n› 核对\n───\nctx 1k 只是示例，请保留",
			afterReset:    "Codex\n› /new\n───\nctx 1k 只是示例，请保留",
		},
		{
			name:          "ctx_prose_no_hr",
			firstScreen:   "Codex\n› \nctx 1k 只是示例，请保留",
			afterDispatch: "Codex\n› 核对\nctx 1k 只是示例，请保留",
			afterReset:    "Codex\n› /new\nctx 1k 只是示例，请保留",
		},
		{
			name:          "grok_model_prose_with_hr",
			firstScreen:   "Codex\n› \n───\nGrok 4.7 请保留正文",
			afterDispatch: "Codex\n› 核对\n───\nGrok 4.7 请保留正文",
			afterReset:    "Codex\n› /new\n───\nGrok 4.7 请保留正文",
		},
		{
			name:          "gpt_model_prose_no_hr",
			firstScreen:   "Codex\n› \ngpt-6.3-astra 请保留正文",
			afterDispatch: "Codex\n› 核对\ngpt-6.3-astra 请保留正文",
			afterReset:    "Codex\n› /new\ngpt-6.3-astra 请保留正文",
		},
		{
			name:          "shortcut_prose_no_hr",
			firstScreen:   "Codex\n› \n? for shortcuts 这是正文",
			afterDispatch: "Codex\n› 核对\n? for shortcuts 这是正文",
			afterReset:    "Codex\n› /new\n? for shortcuts 这是正文",
		},
	}

	for _, tc := range negScreens {
		if st, det := classifyPaneScreen(tc.firstScreen); st != seatStatusHasDraft {
			t.Fatalf("%s: first-probe expected HAS_DRAFT, got %s (%s)", tc.name, st, det)
		}
		for _, reset := range []bool{false, true} {
			keys := 0
			r := func(_ string, args ...string) (string, error) {
				switch args[0] {
				case "display-message":
					return "%23|401|codex|" + sid + "|deputy_b||40", nil
				case "capture-pane":
					return tc.firstScreen, nil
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
				t.Fatalf("%s first-probe reset=%v: expected ERR_SEAT_HAS_DRAFT with 0 keys, got err=%v keys=%d", tc.name, reset, err, keys)
			}
		}
		for _, sc := range []struct {
			kind, msg, afterCap string
			reset               bool
		}{
			{"dispatch", "核对", tc.afterDispatch, false},
			{"reset", "", tc.afterReset, true},
		} {
			caps, enters := 0, 0
			r := func(_ string, args ...string) (string, error) {
				switch args[0] {
				case "display-message":
					return "%23|401|codex|" + sid + "|deputy_b||40", nil
				case "capture-pane":
					caps++
					if caps == 1 {
						return "Codex\n› \n───\nctx 1k", nil
					}
					return sc.afterCap, nil
				case "send-keys":
					if slices.Contains(args, "Enter") {
						enters++
					}
				}
				return "", nil
			}
			err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", sc.msg, sc.reset, r, fgCodex)
			if err == nil || !strings.Contains(err.Error(), "ERR_DRAFT_OWNERSHIP_MISMATCH") || enters != 0 {
				t.Fatalf("%s second-probe %s: expected ERR_DRAFT_OWNERSHIP_MISMATCH with 0 Enter, got err=%v enters=%d", tc.name, sc.kind, err, enters)
			}
		}
	}

	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != 0 {
		t.Fatalf("prose-suffixed footer rejections must write 0 bus records, got %d", len(recs))
	}

	// 3. Positive controlled-send controls with genuine footers.
	posFooters := []string{
		"ctx 1k",
		"● | ctx 11% | G5h 已用4.4% G周 已用78% | C5h 已用0% C周 已用65%",
		"Grok 4.7 (medium) · always-approve",
		"gpt-6.3-astra high · ~/Desktop/projects2/TongtouMatrix/tongtou-matrix",
	}
	for _, ft := range posFooters {
		firstCap := "Codex\n› \n───\n" + ft
		afterCap := "Codex\n› 核对\n───\n" + ft
		if st, det := classifyPaneScreen(firstCap); st != seatStatusReadyIdle {
			t.Fatalf("positive footer %q: expected READY_IDLE, got %s (%s)", ft, st, det)
		}
		caps, enters := 0, 0
		r := func(_ string, args ...string) (string, error) {
			switch args[0] {
			case "display-message":
				return "%23|401|codex|" + sid + "|deputy_b||40", nil
			case "capture-pane":
				caps++
				if caps == 1 {
					return firstCap, nil
				}
				return afterCap, nil
			case "send-keys":
				if slices.Contains(args, "Enter") {
					enters++
				}
			}
			return "", nil
		}
		if err := runTrioControlledSendWithDeps(sdir, sid, "deputy_b", "核对", false, r, fgCodex); err != nil || enters != 1 {
			t.Fatalf("positive footer %q: expected pass with 1 Enter, got err=%v enters=%d", ft, err, enters)
		}
	}
	if recs, _, _ := readBusRecords(busPath, "", 0); len(recs) != len(posFooters) {
		t.Fatalf("expected %d bus records for positive footer controls, got %d", len(posFooters), len(recs))
	}
}
