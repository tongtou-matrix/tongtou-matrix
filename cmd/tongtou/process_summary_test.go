package main

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestProcessSummaryProviders(t *testing.T) {
	for _, tc := range []struct {
		name, start, end, title, status, raw string
	}{
		{"codex", `{"type":"item.started","item":{"id":"1","type":"command_execution","command":"/bin/zsh -lc 'go test ./...'"}}`,
			`{"type":"item.completed","item":{"id":"1","type":"command_execution","aggregated_output":"PASS\n","exit_code":0}}`, "go test", "done", "PASS\n"},
		{"claude", `{"type":"stream_event","event":{"type":"content_block_start","content_block":{"id":"1","name":"Bash","type":"tool_use","input":{"command":"git status"}}}}`,
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"1","is_error":true,"content":"FAIL"}]}}`, "git status", "error", "FAIL"},
		{"agy", `{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","text_delta":"PRIVATE"}}`,
			`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"tool","tool_info":{"output":"PRIVATE"}}}`, "Read", "done", ""},
		{"grok", `{"type":"tool_call","toolCallId":"1","toolName":"run_terminal_command","rawInput":{"command":"go vet ./..."}}`,
			`{"type":"tool_call_update","toolCallId":"1","status":"completed","rawOutput":{"stdout":"FAIL","exitCode":1}}`, "go vet", "error", "FAIL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []processStep
			p := newProcessSummary(func(s processStep) { got = append(got, s) })
			for _, line := range []string{tc.start, tc.start, tc.end, tc.end} {
				p.frame(tc.name, line)
				var text, thought bool
				parseCLIJSONLine(tc.name, "", line, &text, &thought, nil, nil, func(s string, b bool) { t.Fatalf("tool leaked to model delta %q", s) }, p)
			}
			p.finish()
			if len(got) != 2 || got[0].Status != "running" || got[1].Status != tc.status || got[1].Raw != tc.raw ||
				got[1].Title != tc.title || got[1].ID != got[0].ID || got[1].Count != 1 {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestW7BoundedAndNoLateReuse(t *testing.T) {
	var got []processStep
	p := newProcessSummary(func(s processStep) { got = append(got, s) })
	for i := 0; i < maxProcessSteps*3; i++ {
		p.frame("codex", fmt.Sprintf(`{"type":"item.started","item":{"id":"x%d","type":"command_execution"}}`, i))
	}
	p.finish()
	p.finish()
	p.frame("codex", `{"type":"item.completed","item":{"id":"x0","type":"command_execution"}}`)
	if len(got) != 2*maxProcessSteps+1 || !got[maxProcessSteps].Truncated || got[len(got)-1].Status != "unknown" {
		t.Fatal(len(got))
	}
	got = nil
	p = newProcessSummary(func(s processStep) { got = append(got, s) })
	for range 2 {
		p.begin(seatExecSpec{})
		p.persistentFrame("item/started", []byte(`{"item":{"id":"c","type":"commandExecution","command":"go test"}}`))
		p.persistentFrame("item/completed", []byte(`{"item":{"id":"c","type":"commandExecution","exitCode":3,"durationMs":42,"aggregatedOutput":"FAIL"}}`))
	}
	if len(got) != 4 || got[3].Count != 2 || got[3].DurationMS != 42 || got[3].Status != "error" || got[3].Raw != "FAIL" ||
		got[3].ExitCode == nil || *got[3].ExitCode != 3 {
		t.Fatal(got)
	}
}

func TestW7PreviewPrivacy(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "runtime-value-1")
	p := newProcessSummary(func(s processStep) {
		raw, _ := json.Marshal(s)
		for _, secret := range []string{"PRIVATE", "sk-abcdef", "/Users/", "agent-id", "demo-user"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("leaked %q", secret)
			}
		}
	})
	p.studio = newStudioState("", "")
	if strings.Contains(p.cleanOutput("echo runtime-value-1"), "runtime-value-1") {
		t.Fatal("active credential was not scrubbed")
	}
	p.frame("codex", `{"type":"item.completed","item":{"id":"agent-id","type":"command_execution","command":"echo PRIVATE","aggregated_output":"sk-abcdef123456789 /Users/demo-user/.ssh/id_ed25519"}}`)
	p.frame("codex", `{"type":"item.completed","item":{"id":"dump","type":"command_execution","command":"cat .env","aggregated_output":"PRIVATE"}}`)
	p.frame("codex", `{"type":"item.completed","item":{"id":"shell","type":"command_execution","command":"go test && env","aggregated_output":"PRIVATE"}}`)
	sample := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("test fixture")})
	incomplete := string(sample[:strings.IndexByte(string(sample), '\n')+2])
	for _, text := range []string{"core_p3", "\x00", "PASSWORD=abc", incomplete, strings.Repeat("a", 65<<10), strings.Repeat("中文", 400) + " Bearer abcdefghijklmnop"} {
		if p.cleanOutput(text) != "[REDACTED]" {
			t.Errorf("unsafe output from %d bytes", len(text))
		}
	}
	if preview := p.cleanOutput(strings.Repeat("测试运行 ", 500)); len(preview) > maxProcessRaw || !utf8.ValidString(preview) || !strings.HasSuffix(preview, "…") {
		t.Fatal("bad UTF-8 bound")
	}
	p.begin(seatExecSpec{rootBridge: &peerBridgeSession{}})
	for _, raw := range []string{"PASS\n", "ok", "ok\tcommand-line-arguments\t0.032s"} {
		if p.cleanOutput(raw) != raw {
			t.Errorf("safe status suppressed %q", raw)
		}
	}
	for _, raw := range []string{"pass-incomplete", "aabbccdd", "PASS\npartial", "ok\t/private/project\t0.001s", "ok\x1b[0m"} {
		if p.cleanOutput(raw) != "[REDACTED]" {
			t.Fatal("private peer output visible")
		}
	}
}

func TestW7KeepRealDeltas(t *testing.T) {
	p := newProcessSummary(func(s processStep) { t.Fatal("unexpected tool", s) })
	line := `{"type":"item.completed","item":{"type":"agent_message","text":"● Ran (in prose)"}}`
	p.frame("codex", line)
	var text, thought bool
	var got string
	parseCLIJSONLine("codex", "", line, &text, &thought, nil, nil, func(s string, b bool) { got += s }, p)
	if got != "● Ran (in prose)" {
		t.Fatal(got)
	}
}

func TestW7StepIdentity(t *testing.T) {
	for _, id := range []string{"cmd1", ""} {
		for _, end := range []processEvent{
			{tool: "command_execution", command: "cat file"},
			{tool: "Read"},
		} {
			var got processStep
			p := newProcessSummary(func(step processStep) { got = step })
			p.record(processEvent{id: id, tool: "command_execution", command: "go test", status: "running"})
			end.id, end.status, end.output = id, "done", "unexpected output"
			p.record(end)
			if got.Raw != "[REDACTED]" || got.Count != 1 {
				t.Fatal("conflicting result", got)
			}
		}
	}
}

func TestW7ClaudeInputAndMixedSteps(t *testing.T) {
	var got processStep
	p := newProcessSummary(func(step processStep) { got = step })
	p.frame("claude", `{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","name":"Bash","id":"1","input":{}}}}`)
	p.frame("claude", `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"1","input":{"command":"go vet ./..."}}]}}`)
	p.frame("claude", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"1","content":"all checks passed"}]}}`)
	if got.Kind != "command" || got.Title != "go vet" || got.Raw != "all checks passed" || got.Count != 1 {
		t.Fatal(got)
	}
	p.frame("claude", `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","id":"2"}]}}`)
	if got.Kind != "tool" || got.Count != 2 || got.Title != "Read" {
		t.Fatal(got)
	}
}
