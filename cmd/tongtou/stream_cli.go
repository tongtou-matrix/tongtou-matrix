package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func runStreamCLI(ctx context.Context, name string, spec seatExecSpec, emit deltaFunc) error {
	if spec.SessionID != "" {
		emittedAny := false
		wrappedEmit := func(chunk string, reasoning bool) {
			if chunk != "" {
				emittedAny = true
			}
			emit(chunk, reasoning)
		}
		err := runStreamCLIOnce(ctx, name, spec, wrappedEmit)
		if err == nil || ctx.Err() != nil || emittedAny || !looksLikeStaleSessionErr(err) {
			return err
		}
		// Self-heal only when zero bytes/tools were emitted and the CLI rejected an expired session ID
		spec.SessionID = ""
	}
	return runStreamCLIOnce(ctx, name, spec, emit)
}

var cliSessionIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{5,127}$`)

func hasPeerBridgeEnv(extra []string) bool {
	for _, kv := range extra {
		if strings.HasPrefix(kv, "TONGTOU_PEER_CAP=") {
			return true
		}
	}
	return false
}

func buildCLIInvocationArgs(name string, spec seatExecSpec, fullPrompt, resumeID, model, effort string) ([]string, bool) {
	var args []string
	jsonMode := true
	writable := spec.Permission == "workspace"
	switch name {
	case "agy":
		args = []string{"-p", fullPrompt, "--output-format", "stream-json", "--disable-slash-commands", "--settings", agySettingsJSON(writable)}
		if writable {
			args = append(args, "--mode", "accept-edits")
		} else {
			args = append(args, "--sandbox")
		}
		if resumeID != "" {
			args = append(args, "-r", resumeID)
		}
		resolved := resolveAGYModelSlug(model, effort)
		if resolved != "" {
			args = append(args, "--model", resolved)
		}
		if effort != "" && !agySlugHasEffort(resolved) {
			args = append(args, "--effort", effort)
		}
	case "grok":
		args = []string{"-p", fullPrompt, "--output-format", "streaming-json", "--no-subagents", "--no-plan"}
		if writable {
			args = append(args, "--always-approve")
		} else {
			args = append(args,
				"--permission-mode", "dontAsk",
				"--disallowed-tools", "search_replace,write,run_terminal_command",
				"--allow", "Read", "--allow", "Grep", "--allow", "Glob", "--allow", "LS",
			)
		}
		if resumeID != "" {
			args = append(args, "-r", resumeID)
		}
		if model != "" {
			args = append(args, "-m", model)
		}
		if effort == "low" || effort == "medium" || effort == "high" {
			args = append(args, "--reasoning-effort", effort)
		}
		if spec.WorkDir != "" {
			args = append(args, "--cwd", spec.WorkDir)
		}
	case "claude":
		args = []string{"-p", fullPrompt, "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--disable-slash-commands", "--autocompact", "auto"}
		if writable {
			args = append(args, "--permission-mode", "acceptEdits")
		} else {
			args = append(args,
				"--permission-mode", "dontAsk",
				"--allowedTools", "Read,Grep,Glob,LS",
				"--disallowedTools", "Bash,Edit,Write,MultiEdit,NotebookEdit",
			)
		}
		if resumeID != "" {
			args = append(args, "--resume", resumeID)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
	case "codex":
		sandbox := "read-only"
		if writable {
			sandbox = "workspace-write"
		}
		commonCfg := []string{"-c", `approval_policy="never"`, "-c", `shell_environment_policy.inherit="all"`}
		if writable {
			commonCfg = append(commonCfg, "-c", `sandbox_workspace_write.network_access=true`)
		}
		if resumeID != "" {
			args = append([]string{"exec", "resume", "--skip-git-repo-check", "--json", "-c", `sandbox_mode="` + sandbox + `"`}, commonCfg...)
		} else {
			args = append([]string{"exec", "--skip-git-repo-check", "--color", "never", "--sandbox", sandbox, "--json"}, commonCfg...)
		}
		if model != "" {
			args = append(args, "-m", model)
		}
		if effort == "low" || effort == "medium" || effort == "high" || effort == "xhigh" {
			args = append(args, "-c", `model_reasoning_effort="`+effort+`"`)
		}
		if resumeID != "" {
			args = append(args, "--", resumeID, fullPrompt)
		} else {
			args = append(args, "--", fullPrompt)
		}
	case "gemini", "qwen":
		jsonMode = false
		args = []string{"-p", fullPrompt}
		if model != "" {
			args = append(args, "-m", model)
		}
	case "kimi":
		jsonMode = false
		args = []string{"--prompt", fullPrompt}
	}
	return args, jsonMode
}

func runStreamCLIOnce(ctx context.Context, name string, spec seatExecSpec, emit deltaFunc) error {
	allowed := map[string]bool{"agy": true, "grok": true, "codex": true, "claude": true, "gemini": true, "qwen": true, "kimi": true}
	if !allowed[name] {
		return errors.New("unsupported CLI seat")
	}
	if spec.Permission == "workspace" && strings.TrimSpace(spec.WorkDir) == "" {
		return errors.New("workspace write mode requires a bound project directory")
	}
	if spec.Permission != "workspace" && (name == "gemini" || name == "qwen" || name == "kimi") {
		return fmt.Errorf("%s CLI lacks a verified read-only no-shell flag; switch to Writable mode or use AGY/Grok/Codex/Claude/API routes for strict read-only audit", name)
	}
	binPath, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("%s CLI not installed on this machine", name)
	}
	resumeID := strings.TrimSpace(spec.SessionID)
	if !cliSessionIDRe.MatchString(resumeID) {
		resumeID = ""
		spec.SessionID = ""
	}
	fullPrompt := buildCLIFullPrompt(spec)
	model := strings.TrimSpace(spec.Model)
	if model == "default" {
		model = ""
	}
	if model != "" && !modelName.MatchString(model) {
		return errors.New("invalid model name")
	}
	effort := validEffort(spec.Effort)
	args, jsonMode := buildCLIInvocationArgs(name, spec, fullPrompt, resumeID, model, effort)

	runCtx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binPath, args...)
	configureSubprocessGroup(cmd)
	if spec.WorkDir != "" {
		cmd.Dir = spec.WorkDir
	}
	cmd.Env = append(filteredCLIEnv(name), spec.ExtraEnv...)
	cmd.Stdin = strings.NewReader("")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{buf: &stderr, max: 8192}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start %s: %v", name, err)
	}

	emittedText := false
	emittedAny := false
	emittedThought := false
	wrapEmit := func(chunk string, reasoning bool) {
		if chunk == "" {
			return
		}
		emittedAny = true
		if !reasoning && strings.TrimSpace(chunk) != "" {
			emittedText = true
		}
		emit(chunk, reasoning)
	}

	var readErr error
	if jsonMode {
		readErr = readBoundedNDJSONLines(stdout, func(line string) {
			if line[0] != '{' {
				return
			}
			parseCLIJSONLine(name, spec.WorkDir, line, &emittedText, &emittedThought, spec.OnSession, spec.OnUsage, wrapEmit)
		}, func() {
			wrapEmit("○ [Skipped oversized CLI JSON frame >4 MiB]\n", true)
		})
	} else {
		buf := make([]byte, 4096)
		for {
			n, rerr := stdout.Read(buf)
			if n > 0 {
				wrapEmit(stripANSI(string(buf[:n])), false)
			}
			if rerr != nil {
				if rerr != io.EOF {
					readErr = rerr
				}
				break
			}
		}
	}
	_ = stdout.Close()

	waitErr := cmd.Wait()
	if waitErr != nil || readErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(redact.RedactCrashText(stripANSI(stderr.String())))
		if msg == "" && waitErr != nil {
			msg = waitErr.Error()
		}
		if msg == "" && readErr != nil {
			msg = readErr.Error()
		}
		msg = truncateUTF8(msg, 320)
		return fmt.Errorf("%s exited with error: %s", name, msg)
	}
	if !emittedText {
		msg := strings.TrimSpace(redact.RedactCrashText(stripANSI(stderr.String())))
		if msg != "" {
			return fmt.Errorf("%s produced no final answer text: %s", name, truncateUTF8(msg, 320))
		}
		if !emittedAny {
			return fmt.Errorf("%s returned empty output", name)
		}
		return fmt.Errorf("%s produced no final answer text", name)
	}
	return nil
}

func parseCLIJSONLine(name, workDir, line string, emittedText, emittedThought *bool, onSession func(string), onUsage func(int, int), emit deltaFunc) {
	noteSession := func(id string) {
		if onSession != nil && cliSessionIDRe.MatchString(id) {
			onSession(id)
		}
	}
	noteUsage := func(inTok, outTok int) {
		if onUsage != nil && (inTok > 0 || outTok > 0) {
			onUsage(inTok, outTok)
		}
	}
	switch name {
	case "agy":
		var ev struct {
			Event          string `json:"event"`
			ConversationID string `json:"conversation_id"`
			StepUpdate     struct {
				ConversationID  string  `json:"conversation_id"`
				State           string  `json:"state"`
				StepType        string  `json:"step_type"`
				TextDelta       string  `json:"text_delta"`
				ThoughtDelta    string  `json:"thought_delta"`
				ToolName        string  `json:"tool_name"`
				DurationSeconds float64 `json:"duration_seconds"`
				Usage           struct {
					InputTokens     int `json:"input_tokens"`
					CacheReadTokens int `json:"cache_read_tokens"`
					OutputTokens    int `json:"output_tokens"`
					ThinkingTokens  int `json:"thinking_tokens"`
				} `json:"usage"`
				ToolInfo struct {
					Parameters map[string]any `json:"parameters"`
				} `json:"tool_info"`
			} `json:"step_update"`
			Result struct {
				ConversationID string `json:"conversation_id"`
				Response       string `json:"response"`
				Usage          struct {
					InputTokens     int `json:"input_tokens"`
					CacheReadTokens int `json:"cache_read_tokens"`
					OutputTokens    int `json:"output_tokens"`
				} `json:"usage"`
			} `json:"result"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		if ev.ConversationID != "" {
			noteSession(ev.ConversationID)
		} else if ev.StepUpdate.ConversationID != "" {
			noteSession(ev.StepUpdate.ConversationID)
		} else if ev.Result.ConversationID != "" {
			noteSession(ev.Result.ConversationID)
		}
		if ev.Event == "step_update" {
			u := ev.StepUpdate.Usage
			noteUsage(max(u.InputTokens, u.CacheReadTokens), u.OutputTokens)
			if ev.StepUpdate.ThoughtDelta != "" {
				*emittedThought = true
				emit(ev.StepUpdate.ThoughtDelta, true)
			}
			if ev.StepUpdate.StepType == "agent_response" && ev.StepUpdate.State == "DONE" &&
				ev.StepUpdate.Usage.ThinkingTokens > 0 && ev.StepUpdate.TextDelta == "" && !*emittedThought {
				dur := max(0.1, ev.StepUpdate.DurationSeconds)
				emit(fmt.Sprintf("○ Thought for %.1fs\n", dur), true)
			}
			if ev.StepUpdate.StepType == "tool" && ev.StepUpdate.State == "ACTIVE" && ev.StepUpdate.ToolName != "" {
				*emittedThought = false
				emit(formatTerminalToolStep(workDir, ev.StepUpdate.ToolName, ev.StepUpdate.ToolInfo.Parameters)+"\n", true)
			}
			if ev.StepUpdate.TextDelta != "" {
				emit(ev.StepUpdate.TextDelta, false)
			}
		} else if ev.Event == "result" {
			noteUsage(max(ev.Result.Usage.InputTokens, ev.Result.Usage.CacheReadTokens), ev.Result.Usage.OutputTokens)
			if !*emittedText && ev.Result.Response != "" {
				emit(ev.Result.Response, false)
			}
		}

	case "grok":
		var ev struct {
			Type      string         `json:"type"`
			Status    string         `json:"status"`
			Data      string         `json:"data"`
			ToolName  string         `json:"toolName"`
			ToolSnake string         `json:"tool_name"`
			Name      string         `json:"name"`
			RawInput  map[string]any `json:"rawInput"`
			RawOutput map[string]any `json:"rawOutput"`
			Args      map[string]any `json:"args"`
			SessionID string         `json:"sessionId"`
			Usage     struct {
				InputTokens     int `json:"input_tokens"`
				CacheReadTokens int `json:"cache_read_input_tokens"`
				OutputTokens    int `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		if ev.SessionID != "" {
			noteSession(ev.SessionID)
		}
		noteUsage(ev.Usage.InputTokens+ev.Usage.CacheReadTokens, ev.Usage.OutputTokens)
		switch ev.Type {
		case "thought":
			if ev.Data != "" {
				*emittedThought = !strings.HasSuffix(ev.Data, "\n")
				emit(ev.Data, true)
			}
		case "tool_call", "tool_use", "tool":
			prefix := ""
			if *emittedThought {
				prefix = "\n"
				*emittedThought = false
			}
			tName := firstNonEmpty(ev.ToolName, ev.ToolSnake, ev.Name)
			params := ev.RawInput
			if len(params) == 0 {
				params = ev.Args
			}
			if tName != "" {
				emit(prefix+formatTerminalToolStep(workDir, tName, params)+"\n", true)
			} else if strings.TrimSpace(ev.Data) != "" {
				emit(prefix+"● Ran ("+cleanWorkspaceDisplayArg(workDir, ev.Data)+")\n", true)
			}
		case "tool_call_update":
			if ev.Status == "completed" && len(ev.RawOutput) > 0 {
				if cmdStr := strParam(ev.RawOutput, "command"); cmdStr != "" {
					emit(formatTerminalToolStep(workDir, "run_terminal_command", map[string]any{"command": cmdStr})+"\n", true)
				}
			}
		case "text":
			emit(ev.Data, false)
		}

	case "claude":
		var ev struct {
			Type      string `json:"type"`
			SessionID string `json:"session_id"`
			Event     struct {
				Type         string `json:"type"`
				ContentBlock struct {
					Type  string         `json:"type"`
					Name  string         `json:"name"`
					Input map[string]any `json:"input"`
				} `json:"content_block"`
				Delta struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					Thinking string `json:"thinking"`
				} `json:"delta"`
			} `json:"event"`
			Result string `json:"result"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		if ev.SessionID != "" {
			noteSession(ev.SessionID)
		}
		if ev.Type == "stream_event" {
			if ev.Event.Type == "content_block_start" && ev.Event.ContentBlock.Type == "tool_use" && ev.Event.ContentBlock.Name != "" {
				emit(formatTerminalToolStep(workDir, ev.Event.ContentBlock.Name, ev.Event.ContentBlock.Input)+"\n", true)
			}
			if ev.Event.Type == "content_block_delta" {
				switch ev.Event.Delta.Type {
				case "thinking_delta":
					emit(ev.Event.Delta.Thinking, true)
				case "text_delta":
					emit(ev.Event.Delta.Text, false)
				}
			}
		} else if ev.Type == "result" && !*emittedText && ev.Result != "" {
			emit(ev.Result, false)
		}

	case "codex":
		var ev struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
			Item     struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Command string `json:"command"`
			} `json:"item"`
			Usage struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		if ev.ThreadID != "" {
			noteSession(ev.ThreadID)
		}
		if ev.Type == "turn.completed" {
			noteUsage(ev.Usage.InputTokens, ev.Usage.OutputTokens)
		}
		if ev.Type == "item.started" && ev.Item.Type == "command_execution" && ev.Item.Command != "" {
			emit(formatTerminalToolStep(workDir, "command_execution", map[string]any{"command": ev.Item.Command})+"\n", true)
		}
		if ev.Type == "item.completed" && ev.Item.Text != "" {
			switch ev.Item.Type {
			case "reasoning":
				txt := strings.TrimSpace(ev.Item.Text)
				if txt != "" {
					emit("○ "+strings.ReplaceAll(txt, "\n", " ")+"\n", true)
				}
			case "agent_message":
				if *emittedText {
					emit("\n\n"+ev.Item.Text, false)
				} else {
					emit(ev.Item.Text, false)
				}
			}
		}
	}
}
