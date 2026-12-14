package main

import (
	"encoding/json"
	"os"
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

func TestParseCLIJSONLineAllSeatsParity(t *testing.T) {
	wd := "/tmp/demo-project"

	// 1. Seat A (AGY)
	var reasonBuf, textBuf strings.Builder
	emittedText, emittedThought := false, false
	var gotSession string
	var gotTok int
	emit := func(chunk string, reasoning bool) {
		if reasoning {
			reasonBuf.WriteString(chunk)
		} else {
			emittedText = true
			textBuf.WriteString(chunk)
		}
	}
	agyLines := []string{
		`{"event":"step_update","step_update":{"conversation_id":"77100a2f-8cc2-4fcd-a542-cb1094c782a5","step_index":1,"state":"DONE","step_type":"agent_response","duration_seconds":3.38,"usage":{"thinking_tokens":26}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"parameters":{"Path":"/tmp/demo-project/go.mod"}}}}`,
		`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"agent_response","text_delta":"All good."}}`,
		`{"event":"result","result":{"conversation_id":"77100a2f-8cc2-4fcd-a542-cb1094c782a5","usage":{"input_tokens":16200,"output_tokens":80}}}`,
	}
	for _, l := range agyLines {
		parseCLIJSONLine("agy", wd, l, &emittedText, &emittedThought,
			func(sid string) { gotSession = sid },
			func(inT, outT int) { gotTok = max(gotTok, inT+outT) }, emit)
	}
	if gotSession != "77100a2f-8cc2-4fcd-a542-cb1094c782a5" || gotTok != 16280 {
		t.Fatalf("agy session=%q tok=%d", gotSession, gotTok)
	}
	if reasonBuf.String() != "○ Thought for 3.4s\n● Explored 1 file (go.mod)\n" || textBuf.String() != "All good." {
		t.Fatalf("agy trace=%q text=%q", reasonBuf.String(), textBuf.String())
	}

	// 2. Seat B (Grok camelCase toolName + rawInput.target_file + usage)
	reasonBuf.Reset()
	textBuf.Reset()
	emittedText, emittedThought = false, false
	gotTok = 0
	grokLines := []string{
		`{"type":"tool_call","toolName":"read_file","rawInput":{"target_file":"/tmp/demo-project/go.mod","limit":30}}`,
		`{"type":"text","data":"Grok "} `,
		`{"type":"text","data":"verified."}`,
		`{"type":"end","sessionId":"01a275d6-7443-75c2-ac66-083c9bab261c","usage":{"input_tokens":26689,"output_tokens":40}}`,
	}
	for _, l := range grokLines {
		parseCLIJSONLine("grok", wd, l, &emittedText, &emittedThought, nil,
			func(inT, outT int) { gotTok = max(gotTok, inT+outT) }, emit)
	}
	if reasonBuf.String() != "● Explored 1 file (go.mod)\n" || textBuf.String() != "Grok verified." || gotTok != 26729 {
		t.Fatalf("grok trace=%q text=%q tok=%d", reasonBuf.String(), textBuf.String(), gotTok)
	}

	// 3. Seat C (Codex multi-agent_message paragraph spacing + turn.completed usage)
	reasonBuf.Reset()
	textBuf.Reset()
	emittedText, emittedThought = false, false
	gotTok = 0
	codexLines := []string{
		`{"type":"item.completed","item":{"type":"agent_message","text":"Checking go.mod."}}`,
		`{"type":"item.started","item":{"type":"command_execution","command":"/bin/zsh -lc 'cat /tmp/demo-project/go.mod'"}}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"Module verified."}}`,
		`{"type":"turn.completed","usage":{"input_tokens":48000,"output_tokens":120}}`,
	}
	for _, l := range codexLines {
		parseCLIJSONLine("codex", wd, l, &emittedText, &emittedThought, nil,
			func(inT, outT int) { gotTok = max(gotTok, inT+outT) }, emit)
	}
	if reasonBuf.String() != "● Ran (cat go.mod)\n" || textBuf.String() != "Checking go.mod.\n\nModule verified." || gotTok != 48120 {
		t.Fatalf("codex trace=%q text=%q tok=%d", reasonBuf.String(), textBuf.String(), gotTok)
	}
}

func TestScrubLocalTextPreservesSlashAndProjectPathsWhileScrubbingSecrets(t *testing.T) {
	s := newStudioState("", "")
	if got := s.scrubLocalText("/clear"); got != "/clear" {
		t.Fatalf("/clear was corrupted to %q", got)
	}
	if got := s.scrubLocalText("请检查 /Users/demo/Desktop/AI量化 和 sk-secret1234567890 及 /Users/demo/.ssh/id_rsa"); strings.Contains(got, "sk-secret") || strings.Contains(got, ".ssh") || !strings.Contains(got, "/Users/demo/Desktop/AI量化") {
		t.Fatalf("unexpected scrubLocalText result: %q", got)
	}
}

func TestWorkspaceBrowseAndClearSeatEndpoints(t *testing.T) {
	stateDir := testStateDir(t)
	workDir := t.TempDir()
	if err := os.MkdirAll(workDir+"/subproj/.git", 0o755); err != nil {
		t.Fatal(err)
	}
	packWrite(t, workDir+"/subproj/.git/HEAD", []byte("ref: refs/heads/main\n"))
	app, err := newConfiguredWebApp("zh-CN", stateDir, workDir, false)
	if err != nil {
		t.Fatal(err)
	}
	resp := webRequest(app, "/api/v1/workspace/browse?dir="+workDir, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if resp.Code != 200 {
		t.Fatalf("browse failed: %d %s", resp.Code, resp.Body.String())
	}
	var out struct {
		Dirs []browseDirEntry `json:"dirs"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil || len(out.Dirs) != 1 || out.Dirs[0].Name != "subproj" || !out.Dirs[0].IsGit {
		t.Fatalf("unexpected browse dirs: %+v err=%v", out.Dirs, err)
	}

	clr := workbenchRequest(app, "POST", "threads/clear-seat", `{"thread_id":"th-nonexistent","role":"deputy_b"}`, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if clr.Code != 200 {
		t.Fatalf("clear-seat failed: %d %s", clr.Code, clr.Body.String())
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
