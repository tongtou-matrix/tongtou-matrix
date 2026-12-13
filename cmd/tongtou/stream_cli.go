package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func resolveAGYModelSlug(model, effort string) string {
	if model == "" {
		return ""
	}
	for _, sfx := range []string{"-low", "-medium", "-high", "-xhigh", "-max"} {
		if strings.HasSuffix(model, sfx) {
			return model
		}
	}
	bases := map[string]string{
		"gemini-4-neon":     "medium",
		"gemini-4-carbon":   "high",
		"gemini-4-hydrogen": "high",
		"claude-sonnet-5-5": "medium",
		"claude-opus-5-5":   "medium",
	}
	if model == "orchestrator" {
		return ""
	}
	if defEff, ok := bases[model]; ok {
		eff := effort
		if eff == "" {
			eff = defEff
		}
		if model != "gemini-4-hydrogen" && model != "gemini-4-neon" && model != "gemini-4-carbon" && eff == "xhigh" {
			eff = "high"
		}
		if model != "claude-sonnet-5-5" && eff == "max" {
			eff = "high"
		}
		// Neon/Carbon support low/medium/high slug suffixes; xhigh passes via --effort
		if (model == "gemini-4-neon" || model == "gemini-4-carbon") && eff == "xhigh" {
			return model + "-high"
		}
		return model + "-" + eff
	}
	return model
}

func runStreamCLI(ctx context.Context, name string, spec seatExecSpec, emit deltaFunc) error {
	if spec.SessionID != "" {
		err := runStreamCLIOnce(ctx, name, spec, emit)
		if err == nil || ctx.Err() != nil {
			return err
		}
		// Self-heal if a cached CLI session ID expired or was compacted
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
	switch name {
	case "agy":
		agyMode := "plan"
		if writable {
			agyMode = "accept-edits"
		}
		args = []string{"-p", fullPrompt, "--output-format", "stream-json", "--disable-slash-commands", "--mode", agyMode}
		if resumeID != "" {
			args = append(args, "-r", resumeID)
		}
		resolved := resolveAGYModelSlug(model, effort)
		if resolved != "" {
			args = append(args, "--model", resolved)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
	case "grok":
		grokPerm := "plan"
		if writable {
			grokPerm = "acceptEdits"
		}
		args = []string{"-p", fullPrompt, "--output-format", "streaming-json", "--permission-mode", grokPerm}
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

	runCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binPath, args...)
	configureSubprocessGroup(cmd)
	if spec.WorkDir != "" {
		cmd.Dir = spec.WorkDir
	}
	cmd.Env = append(os.Environ(), "AGY_CLI_AUTO_COMPACT_OVERRIDE=60%", "GROK_LAYOUT_INNER=1", "NO_COLOR=1", "TERM=dumb")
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
	wrapEmit := func(chunk string, reasoning bool) {
		if chunk == "" {
			return
		}
		if !reasoning {
			emittedText = true
		}
		emit(chunk, reasoning)
	}

	if jsonMode {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64<<10), 2<<20)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			if line[0] != '{' {
				// Non-JSON diagnostic line; ignore warnings unless nothing else arrives.
				continue
			}
			parseCLIJSONLine(name, line, &emittedText, spec.OnSession, wrapEmit)
		}
	} else {
		buf := make([]byte, 1024)
		for {
			n, rerr := stdout.Read(buf)
			if n > 0 {
				wrapEmit(stripANSI(string(buf[:n])), false)
			}
			if rerr != nil {
				break
			}
		}
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(redact.RedactCrashText(stripANSI(stderr.String())))
		if msg == "" {
			msg = waitErr.Error()
		}
		if len(msg) > 320 {
			msg = msg[:320] + "…"
		}
		if !emittedText {
			return fmt.Errorf("%s exited with error: %s", name, msg)
		}
		emit("\n\n> ["+name+" warning: "+msg+"]", false)
	}
	return nil
}

func parseCLIJSONLine(name, line string, emittedText *bool, onSession func(string), emit deltaFunc) {
	noteSession := func(id string) {
		if onSession != nil && cliSessionIDRe.MatchString(id) {
			onSession(id)
		}
	}
	switch name {
	case "agy":
		var ev struct {
			Event          string `json:"event"`
			ConversationID string `json:"conversation_id"`
			StepUpdate     struct {
				State        string `json:"state"`
				StepType     string `json:"step_type"`
				TextDelta    string `json:"text_delta"`
				ThoughtDelta string `json:"thought_delta"`
				ToolName     string `json:"tool_name"`
				ToolInfo     struct {
					Parameters map[string]any `json:"parameters"`
				} `json:"tool_info"`
			} `json:"step_update"`
			Result struct {
				ConversationID string `json:"conversation_id"`
				Response       string `json:"response"`
			} `json:"result"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		if ev.ConversationID != "" {
			noteSession(ev.ConversationID)
		} else if ev.Result.ConversationID != "" {
			noteSession(ev.Result.ConversationID)
		}
		if ev.Event == "step_update" {
			if ev.StepUpdate.ThoughtDelta != "" {
				emit(ev.StepUpdate.ThoughtDelta, true)
			}
			if ev.StepUpdate.StepType == "tool" && ev.StepUpdate.State == "ACTIVE" && ev.StepUpdate.ToolName != "" {
				detail := summarizeToolParams(ev.StepUpdate.ToolName, ev.StepUpdate.ToolInfo.Parameters)
				emit("▸ "+detail+"\n", true)
			}
			if ev.StepUpdate.TextDelta != "" {
				emit(ev.StepUpdate.TextDelta, false)
			}
		} else if ev.Event == "result" && !*emittedText && ev.Result.Response != "" {
			emit(ev.Result.Response, false)
		}

	case "grok":
		var ev struct {
			Type      string `json:"type"`
			Data      string `json:"data"`
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		if ev.SessionID != "" {
			noteSession(ev.SessionID)
		}
		switch ev.Type {
		case "thought":
			emit(ev.Data, true)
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
					Type string `json:"type"`
					Name string `json:"name"`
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
				emit("▸ "+ev.Event.ContentBlock.Name+"\n", true)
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
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		if ev.ThreadID != "" {
			noteSession(ev.ThreadID)
		}
		if ev.Type == "item.started" && ev.Item.Type == "command_execution" && ev.Item.Command != "" {
			cmdTxt := strings.ReplaceAll(ev.Item.Command, "\n", " ")
			if len(cmdTxt) > 96 {
				cmdTxt = cmdTxt[:96] + "…"
			}
			emit("▸ "+redact.RedactCrashText(cmdTxt)+"\n", true)
		}
		if ev.Type == "item.completed" && ev.Item.Text != "" {
			switch ev.Item.Type {
			case "reasoning":
				emit(ev.Item.Text+"\n", true)
			case "agent_message":
				emit(ev.Item.Text, false)
			}
		}
	}
}

func summarizeToolParams(tool string, params map[string]any) string {
	var arg string
	for _, k := range []string{"Path", "CommandLine", "Query", "Pattern", "Directory"} {
		if v, ok := params[k].(string); ok && v != "" {
			arg = strings.ReplaceAll(strings.TrimSpace(v), "\n", " ")
			break
		}
	}
	if len(arg) > 88 {
		arg = arg[:88] + "…"
	}
	if arg != "" {
		return tool + ": " + redact.RedactCrashText(arg)
	}
	return tool
}
