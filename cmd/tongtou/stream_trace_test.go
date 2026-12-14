package main

import (
	"strings"
	"testing"
)

func TestResolveAGYModelSlugNoEffortConflict(t *testing.T) {
	cases := []struct {
		model  string
		effort string
		want   string
	}{
		{"gemini-4-neon", "high", "gemini-4-neon-high"},
		{"gemini-4-neon-high", "low", "gemini-4-neon-low"},
		{"gemini-4-neon-high", "medium", "gemini-4-neon-medium"},
		{"gemini-4-neon", "xhigh", "gemini-4-neon-xhigh"},
		{"gemini-4-carbon", "xhigh", "gemini-4-carbon-high"},
		{"gemini-4-carbon-high", "low", "gemini-4-carbon-low"},
		{"claude-sonnet-5-5", "max", "claude-sonnet-5-5-high"},
		{"claude-sonnet-5-5-medium", "high", "claude-sonnet-5-5-high"},
		{"orchestrator", "", "gemini-pro-orchestrator"},
	}
	for _, tc := range cases {
		got := resolveAGYModelSlug(tc.model, tc.effort)
		if got != tc.want {
			t.Fatalf("resolveAGYModelSlug(%q, %q) = %q, want %q", tc.model, tc.effort, got, tc.want)
		}
	}
}

func TestFormatTerminalToolStepWorkspaceRelativeAndRedacted(t *testing.T) {
	wd := "/tmp/demo-project"

	gotRead := formatTerminalToolStep(wd, "read_file", map[string]any{
		"Path":      "/tmp/demo-project/web/lifecycle.js",
		"StartLine": float64(10),
		"EndLine":   float64(50),
	})
	if gotRead != "● Explored 1 file (web/lifecycle.js:10-50)" {
		t.Fatalf("unexpected read_file trace: %q", gotRead)
	}
	if strings.Contains(gotRead, "[PATH]") {
		t.Fatalf("workspace relative path must not be wiped to [PATH]: %q", gotRead)
	}

	gotCmd := formatTerminalToolStep(wd, "command_execution", map[string]any{
		"command": "/bin/zsh -lc 'cd /tmp/demo-project && git status -s /tmp/demo-project/cmd/tongtou'",
	})
	if gotCmd != "● Ran (git status -s cmd/tongtou)" {
		t.Fatalf("unexpected shell trace: %q", gotCmd)
	}

	gotSecret := formatTerminalToolStep(wd, "run_command", map[string]any{
		"CommandLine": "curl -H 'Authorization: Bearer sk-abcdef1234567890' https://example.com",
	})
	if strings.Contains(gotSecret, "sk-abcdef1234567890") {
		t.Fatalf("secret token leaked in tool trace: %q", gotSecret)
	}

	gotOutside := formatTerminalToolStep(wd, "read_file", map[string]any{
		"Path": "/Users/alice/.ssh/id_ed25519",
	})
	if strings.Contains(gotOutside, "alice") || strings.Contains(gotOutside, ".ssh") {
		t.Fatalf("outside-workspace host path leaked: %q", gotOutside)
	}
}

func TestParseCLIJSONLineAGYTerminalParity(t *testing.T) {
	wd := "/tmp/demo-project"
	var reasonBuf, textBuf strings.Builder
	emittedText := false
	emittedThought := false
	var gotSession string

	emit := func(chunk string, reasoning bool) {
		if reasoning {
			reasonBuf.WriteString(chunk)
		} else {
			emittedText = true
			textBuf.WriteString(chunk)
		}
	}

	lines := []string{
		`{"event":"step_update","step_update":{"conversation_id":"77100a2f-8cc2-4fcd-a542-cb1094c782a5","step_index":1,"state":"DONE","step_type":"agent_response","duration_seconds":3.38,"usage":{"thinking_tokens":26}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"parameters":{"Path":"/tmp/demo-project/go.mod"}}}}`,
		`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"agent_response","text_delta":"All good."}}`,
	}
	for _, l := range lines {
		parseCLIJSONLine("agy", wd, l, &emittedText, &emittedThought, func(sid string) { gotSession = sid }, emit)
	}

	if gotSession != "77100a2f-8cc2-4fcd-a542-cb1094c782a5" {
		t.Fatalf("got session %q", gotSession)
	}
	wantReason := "○ Thought for 3.4s\n● Explored 1 file (go.mod)\n"
	if reasonBuf.String() != wantReason {
		t.Fatalf("reason trace = %q, want %q", reasonBuf.String(), wantReason)
	}
	if textBuf.String() != "All good." {
		t.Fatalf("text = %q", textBuf.String())
	}
}

func TestAGYSettingsJSONBlocksNestedSubagents(t *testing.T) {
	ro := agySettingsJSON(false)
	rw := agySettingsJSON(true)
	for _, must := range []string{"invoke_subagent", "run_workflow", "write_file", "replace_file_content"} {
		if !strings.Contains(ro, must) {
			t.Fatalf("read-only settings missing %q: %s", must, ro)
		}
	}
	if !strings.Contains(rw, "invoke_subagent") || strings.Contains(rw, `"write_file"`) {
		t.Fatalf("workspace-write settings should block nested subagents while allowing file edits: %s", rw)
	}
}
