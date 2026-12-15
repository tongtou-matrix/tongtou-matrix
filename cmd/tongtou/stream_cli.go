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

func resolveAGYModelSlug(model, effort string) string {
	model = strings.TrimSpace(model)
	effort = validEffort(effort)
	if model == "" {
		return ""
	}
	if model == "orchestrator" || strings.HasPrefix(model, "gemini-pro-orchestrator") {
		if model == "orchestrator" {
			return "gemini-pro-orchestrator"
		}
		return model
	}
	var embeddedEffort string
	base := model
	for _, sfx := range []string{"-xhigh", "-high", "-medium", "-low", "-max"} {
		if strings.HasSuffix(model, sfx) {
			base = strings.TrimSuffix(model, sfx)
			embeddedEffort = strings.TrimPrefix(sfx, "-")
			break
		}
	}
	bases := map[string]string{
		"gemini-4-neon":     "high",
		"gemini-4-carbon":   "high",
		"gemini-4-hydrogen": "high",
		"claude-sonnet-5-5": "medium",
		"claude-opus-5-5":   "medium",
	}
	if defEff, ok := bases[base]; ok {
		eff := effort
		if eff == "" {
			eff = embeddedEffort
		}
		if eff == "" {
			eff = defEff
		}
		supportsXHigh := base == "gemini-4-neon" || base == "gemini-4-hydrogen"
		if eff == "max" {
			if supportsXHigh {
				eff = "xhigh"
			} else {
				eff = "high"
			}
		}
		if eff == "xhigh" && !supportsXHigh {
			eff = "high"
		}
		return base + "-" + eff
	}
	return model
}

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

func runStreamCLIOnce(ctx context.Context, name string, spec seatExecSpec, emit deltaFunc) error {
	allowed := map[string]bool{"agy": true, "grok": true, "codex": true, "claude": true, "gemini": true, "qwen": true, "kimi": true}
	if !allowed[name] {
		return errors.New("unsupported CLI seat")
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

	var args []string
	jsonMode := true
	writable := spec.Permission == "workspace"
	if writable && strings.TrimSpace(spec.WorkDir) == "" {
		return errors.New("workspace write mode requires a bound project directory")
	}
	switch name {
	case "agy":
		args = []string{"-p", fullPrompt, "--output-format", "stream-json", "--disable-slash-commands", "--settings", agySettingsJSON(writable)}
		if writable {
			args = append(args, "--mode", "accept-edits")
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
		grokPerm := "plan"
		if writable {
			grokPerm = "acceptEdits"
		}
		args = []string{"-p", fullPrompt, "--output-format", "streaming-json", "--no-subagents", "--permission-mode", grokPerm}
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
		claudePerm := "plan"
		if writable {
			claudePerm = "acceptEdits"
		}
		args = []string{"-p", fullPrompt, "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--disable-slash-commands", "--autocompact", "auto", "--permission-mode", claudePerm}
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
		if resumeID != "" {
			args = []string{"exec", "resume", "--skip-git-repo-check", "--json", "-c", `approval_policy="never"`, "-c", `sandbox_mode="` + sandbox + `"`}
			if model != "" {
				args = append(args, "-m", model)
			}
			if effort == "low" || effort == "medium" || effort == "high" || effort == "xhigh" {
				args = append(args, "-c", `model_reasoning_effort="`+effort+`"`)
			}
			args = append(args, "--", resumeID, fullPrompt)
		} else {
			args = []string{"exec", "--skip-git-repo-check", "--color", "never", "--sandbox", sandbox, "--json", "-c", `approval_policy="never"`}
			if model != "" {
				args = append(args, "-m", model)
			}
			if effort == "low" || effort == "medium" || effort == "high" || effort == "xhigh" {
				args = append(args, "-c", `model_reasoning_effort="`+effort+`"`)
			}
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

	runCtx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binPath, args...)
	configureSubprocessGroup(cmd)
	if spec.WorkDir != "" {
		cmd.Dir = spec.WorkDir
	}
	cmd.Env = append(filteredCLIEnv(name), spec.ExtraEnv...)
	cmd.Stdin = nil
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
	emittedThought := false
	wrapEmit := func(chunk string, reasoning bool) {
		if chunk == "" {
			return
		}
		if !reasoning {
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
	_, _ = io.Copy(io.Discard, stdout)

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
		if len(msg) > 320 {
			msg = msg[:320] + "…"
		}
		return fmt.Errorf("%s exited with error: %s", name, msg)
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
			Data      string         `json:"data"`
			ToolName  string         `json:"toolName"`
			ToolSnake string         `json:"tool_name"`
			Name      string         `json:"name"`
			RawInput  map[string]any `json:"rawInput"`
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
