package main

import (
	"strings"
	"testing"
)

func TestSinglePassReviewDisciplineBuiltIntoTerminalWebAndBlade(t *testing.T) {
	// 1. Web multi-seat Lead & Reviewer system prompts include the exact rule in both zh-CN and en.
	if !strings.Contains(singlePassReviewRuleZH, "「表中一项出错，必查整张表」") ||
		!strings.Contains(singlePassReviewRuleEN, "when one row in a table/list fails, audit the entire table") {
		t.Fatalf("singlePassReviewRule missing table-wide generalization phrase")
	}
	for _, tc := range []struct {
		locale string
		want   string
	}{
		{"zh-CN", singlePassReviewRuleZH},
		{"en", singlePassReviewRuleEN},
	} {
		for _, mode := range []string{"trio", "quad"} {
			for _, role := range []string{"lead", "deputy_a", "deputy_b", "blade"} {
				sys := roleSystemPromptForSeat(role, "cli:agy", mode, "read_only", tc.locale, true)
				if !strings.Contains(sys, tc.want) {
					t.Fatalf("roleSystemPromptForSeat(%s,%s,%s) missing single-pass discipline: %q", role, mode, tc.locale, sys)
				}
			}
		}
		if solo := roleSystemPrompt("lead", "solo", tc.locale); strings.Contains(solo, tc.want) {
			t.Fatalf("solo prompt (%s) should stay concise without multi-seat review rule: %q", tc.locale, solo)
		}

		// 2. Web convergence prompts (Phase 2 cross-exam, Phase 3 synthesis, re-negotiation, Phase 4 vote).
		seats := []threadSeatTurn{
			{Role: "lead", Label: "AGY", Output: "Lead proposal"},
			{Role: "deputy_a", Label: "Grok", Output: "Critic proposal"},
		}
		critiques := []threadSeatTurn{{Role: "deputy_a", Label: "Grok", Output: "Found edge case"}}
		votes := []seatVoteRecord{{Role: "deputy_a", Verdict: "CONTEST", Blockers: 1, Note: "fix boundary"}}
		for name, got := range map[string]string{
			"crossExam":   crossExamPrompt(tc.locale, "audit auth", seats, "deputy_a"),
			"verdict":     verdictPrompt(tc.locale, "audit auth", seats, critiques),
			"renegotiate": renegotiatePrompt(tc.locale, "prev synth", votes, nil),
			"renegHist":   renegotiatePromptWithHistory(tc.locale, 1, 3, "prev synth", votes, nil, nil),
			"vote":        votePrompt(tc.locale, "0123456789abcdef", "final synth"),
		} {
			if !strings.Contains(got, tc.want) {
				t.Fatalf("%s(%s) missing single-pass discipline: %q", name, tc.locale, got)
			}
		}

		// 3. 4th Blade system prompts (audit & plan) in both zh-CN and en.
		for _, mode := range []string{"audit", "plan"} {
			if got := bladeSystemPrompt(mode, tc.locale); !strings.Contains(got, tc.want) {
				t.Fatalf("bladeSystemPrompt(%s,%s) missing single-pass discipline: %q", mode, tc.locale, got)
			}
		}
	}

	// 4. Terminal Trio Lead bootstrap brief embeds the discipline.
	plan := trioPlan{
		Session: "tt-disc-01", Worktree: "/tmp/demo",
		Panes: []trioPanePlan{
			{Role: "lead", CLI: "agy"},
			{Role: "deputy_a", CLI: "grok"},
			{Role: "deputy_b", CLI: "codex"},
		},
	}
	brief := buildTrioLeadBriefWithPrompt(plan, map[string]string{"deputy_a": "tt-disc-01-a", "deputy_b": "tt-disc-01-b"}, "审查认证边界")
	if !strings.Contains(brief, singlePassReviewRuleZH) {
		t.Fatalf("trio lead brief missing single-pass discipline: %q", brief)
	}

	// 5. Web UI Lineup Workflow charter surfaces single-pass discipline in both languages.
	wf := defaultWorkflowSpec()
	if len(wf) < 3 ||
		!strings.Contains(wf[1].DescZH, "首轮一次性列清") ||
		!strings.Contains(wf[1].DescEN, "Round 1") ||
		!strings.Contains(wf[2].DescZH, "集中从根因修平") ||
		!strings.Contains(wf[2].DescEN, "root causes in one consolidated pass") {
		t.Fatalf("defaultWorkflowSpec missing single-pass review charter: %+v", wf)
	}
}
