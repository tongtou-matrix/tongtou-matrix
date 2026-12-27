package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

const maxSafeTokenCount int64 = 1_000_000_000

func safeTokenInt(v *int64) (int, bool, bool) {
	if v == nil {
		return 0, false, true
	}
	if *v < 0 || *v > maxSafeTokenCount {
		return 0, false, false
	}
	return int(*v), true, true
}

func safeSumTokens(vals ...int) (int, bool) {
	var total int64
	for _, v := range vals {
		if v < 0 || int64(v) > maxSafeTokenCount {
			return 0, false
		}
		total += int64(v)
		if total > maxSafeTokenCount {
			return 0, false
		}
	}
	return int(total), true
}

func parseClaudeUsageRaw(raw json.RawMessage) (seatUsage, bool) {
	if len(raw) == 0 {
		return seatUsage{}, false
	}
	var p struct {
		InputTokens         *int64 `json:"input_tokens"`
		CacheReadTokens     *int64 `json:"cache_read_input_tokens"`
		CacheCreationTokens *int64 `json:"cache_creation_input_tokens"`
		OutputTokens        *int64 `json:"output_tokens"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return seatUsage{}, false
	}
	inTok, hasIn, ok1 := safeTokenInt(p.InputTokens)
	cRead, hasRead, ok2 := safeTokenInt(p.CacheReadTokens)
	cCreate, hasCreate, ok3 := safeTokenInt(p.CacheCreationTokens)
	outTok, hasOut, ok4 := safeTokenInt(p.OutputTokens)
	if !ok1 || !ok2 || !ok3 || !ok4 || (!hasIn && !hasRead && !hasCreate && !hasOut) {
		return seatUsage{}, false
	}
	inTotal, okSum := safeSumTokens(inTok, cRead, cCreate)
	if !okSum {
		return seatUsage{}, false
	}
	if _, okTot := safeSumTokens(inTotal, outTok); !okTot {
		return seatUsage{}, false
	}
	return seatUsage{
		InputTokens:         inTotal,
		OutputTokens:        outTok,
		CachedTokens:        cRead,
		HasCached:           hasRead,
		CacheCreationTokens: cCreate,
	}, true
}

func parseCodexUsageRaw(raw json.RawMessage) (seatUsage, bool) {
	if len(raw) == 0 {
		return seatUsage{}, false
	}
	var p struct {
		InputTokens       *int64 `json:"input_tokens"`
		CachedInputTokens *int64 `json:"cached_input_tokens"`
		OutputTokens      *int64 `json:"output_tokens"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return seatUsage{}, false
	}
	inTok, hasIn, ok1 := safeTokenInt(p.InputTokens)
	cRead, hasRead, ok2 := safeTokenInt(p.CachedInputTokens)
	outTok, hasOut, ok3 := safeTokenInt(p.OutputTokens)
	if !ok1 || !ok2 || !ok3 || (!hasIn && !hasRead && !hasOut) {
		return seatUsage{}, false
	}
	if _, ok := safeSumTokens(inTok, outTok); !ok {
		return seatUsage{}, false
	}
	return seatUsage{
		InputTokens:  inTok,
		OutputTokens: outTok,
		CachedTokens: cRead,
		HasCached:    hasRead,
	}, true
}

func parseGrokUsageRaw(raw json.RawMessage) (seatUsage, bool) {
	if len(raw) == 0 {
		return seatUsage{}, false
	}
	var p struct {
		InputTokens     *int64 `json:"input_tokens"`
		CacheReadTokens *int64 `json:"cache_read_input_tokens"`
		OutputTokens    *int64 `json:"output_tokens"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return seatUsage{}, false
	}
	inTok, hasIn, ok1 := safeTokenInt(p.InputTokens)
	cRead, hasRead, ok2 := safeTokenInt(p.CacheReadTokens)
	outTok, hasOut, ok3 := safeTokenInt(p.OutputTokens)
	if !ok1 || !ok2 || !ok3 || (!hasIn && !hasRead && !hasOut) {
		return seatUsage{}, false
	}
	inTotal, okSum := safeSumTokens(inTok, cRead)
	if !okSum {
		return seatUsage{}, false
	}
	if _, okTot := safeSumTokens(inTotal, outTok); !okTot {
		return seatUsage{}, false
	}
	return seatUsage{
		InputTokens:  inTotal,
		OutputTokens: outTok,
		CachedTokens: cRead,
		HasCached:    hasRead,
	}, true
}

func parseAGYUsageRaw(raw json.RawMessage) (seatUsage, int, bool) {
	if len(raw) == 0 {
		return seatUsage{}, 0, false
	}
	var p struct {
		InputTokens     *int64 `json:"input_tokens"`
		CacheReadTokens *int64 `json:"cache_read_tokens"`
		OutputTokens    *int64 `json:"output_tokens"`
		ThinkingTokens  *int64 `json:"thinking_tokens"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return seatUsage{}, 0, false
	}
	inTok, hasIn, ok1 := safeTokenInt(p.InputTokens)
	cRead, hasRead, ok2 := safeTokenInt(p.CacheReadTokens)
	outTok, hasOut, ok3 := safeTokenInt(p.OutputTokens)
	thinkTok, _, ok4 := safeTokenInt(p.ThinkingTokens)
	if !ok1 || !ok2 || !ok3 || !ok4 || (!hasIn && !hasRead && !hasOut) {
		return seatUsage{}, thinkTok, false
	}
	inTotal := max(inTok, cRead)
	if _, okTot := safeSumTokens(inTotal, outTok); !okTot {
		return seatUsage{}, thinkTok, false
	}
	return seatUsage{
		InputTokens:  inTotal,
		OutputTokens: outTok,
		CachedTokens: cRead,
		HasCached:    hasRead,
	}, thinkTok, true
}

// Keep failure details separate from model text and tool output.
func parseCLIJSONLine(name, workDir, line string, emittedText, emittedThought *bool, onSession func(string), onUsage func(seatUsage), emit deltaFunc, summary ...*processSummary) (failure string) {
	// Structured process events replace only the legacy rendered tool lines.
	// Never classify a model delta as tool output based on its text.
	structured := len(summary) != 0 && summary[0] != nil
	noteSession := func(id string) {
		if onSession != nil && cliSessionIDRe.MatchString(id) {
			onSession(id)
		}
	}
	noteUsage := func(u seatUsage, ok bool) {
		if ok && onUsage != nil && (u.InputTokens > 0 || u.OutputTokens > 0 || u.CachedTokens > 0 || u.CacheCreationTokens > 0 || u.HasCached) {
			onUsage(u)
		}
	}
	switch name {
	case "agy":
		var ev struct {
			Event          string `json:"event"`
			ConversationID string `json:"conversation_id"`
			StepUpdate     struct {
				ConversationID  string          `json:"conversation_id"`
				State           string          `json:"state"`
				StepType        string          `json:"step_type"`
				TextDelta       string          `json:"text_delta"`
				ThoughtDelta    string          `json:"thought_delta"`
				ToolName        string          `json:"tool_name"`
				DurationSeconds float64         `json:"duration_seconds"`
				Usage           json.RawMessage `json:"usage"`
				ToolInfo        struct {
					Parameters map[string]any `json:"parameters"`
				} `json:"tool_info"`
			} `json:"step_update"`
			Result struct {
				ConversationID string          `json:"conversation_id"`
				Response       string          `json:"response"`
				Usage          json.RawMessage `json:"usage"`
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
		if ev.Event == "error" || ev.Event == "failed" {
			return cliFailureFrame(line)
		}
		if ev.Event == "step_update" {
			u, thinkTok, ok := parseAGYUsageRaw(ev.StepUpdate.Usage)
			noteUsage(u, ok)
			if structured && ev.StepUpdate.StepType == "tool" {
				return
			}
			if ev.StepUpdate.ThoughtDelta != "" {
				*emittedThought = true
				emit(ev.StepUpdate.ThoughtDelta, true)
			}
			if ev.StepUpdate.StepType == "agent_response" && ev.StepUpdate.State == "DONE" &&
				thinkTok > 0 && ev.StepUpdate.TextDelta == "" && !*emittedThought {
				dur := max(0.1, ev.StepUpdate.DurationSeconds)
				emit(fmt.Sprintf("○ Thought for %.1fs\n", dur), true)
			}
			if ev.StepUpdate.StepType == "tool" && ev.StepUpdate.State == "ACTIVE" && ev.StepUpdate.ToolName != "" {
				*emittedThought = false
				if step := formatTerminalToolStep(workDir, ev.StepUpdate.ToolName, ev.StepUpdate.ToolInfo.Parameters); step != "" {
					emit(step+"\n", true)
				}
			}
			if ev.StepUpdate.TextDelta != "" {
				emit(ev.StepUpdate.TextDelta, false)
			}
		} else if ev.Event == "result" {
			u, _, ok := parseAGYUsageRaw(ev.Result.Usage)
			u.IsAggregate = true
			noteUsage(u, ok)
			if !*emittedText && ev.Result.Response != "" {
				emit(ev.Result.Response, false)
			}
		}

	case "grok":
		var ev struct {
			Type      string          `json:"type"`
			Status    string          `json:"status"`
			Data      string          `json:"data"`
			ToolName  string          `json:"toolName"`
			ToolSnake string          `json:"tool_name"`
			Name      string          `json:"name"`
			RawInput  map[string]any  `json:"rawInput"`
			RawOutput map[string]any  `json:"rawOutput"`
			Args      map[string]any  `json:"args"`
			SessionID string          `json:"sessionId"`
			Usage     json.RawMessage `json:"usage"`
		}
		err := json.Unmarshal([]byte(line), &ev)
		// Failure frames can use an object for data instead of text.
		if ev.Type == "error" || ev.Type == "failed" {
			return cliFailureFrame(line)
		}
		if err != nil {
			return
		}
		if ev.SessionID != "" {
			noteSession(ev.SessionID)
		}
		u, ok := parseGrokUsageRaw(ev.Usage)
		if ev.Type == "result" || ev.Type == "done" || ev.Type == "summary" || ev.Type == "session_end" {
			u.IsAggregate = true
		}
		noteUsage(u, ok)
		switch ev.Type {
		case "thought":
			if ev.Data != "" {
				*emittedThought = !strings.HasSuffix(ev.Data, "\n")
				emit(ev.Data, true)
			}
		case "tool_call", "tool_use", "tool":
			if structured {
				return
			}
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
				if step := formatTerminalToolStep(workDir, tName, params); step != "" {
					emit(prefix+step+"\n", true)
				}
			} else if strings.TrimSpace(ev.Data) != "" {
				emit(prefix+"● Ran ("+cleanWorkspaceDisplayArg(workDir, ev.Data)+")\n", true)
			}
		case "tool_call_update":
			if !structured && ev.Status == "completed" && len(ev.RawOutput) > 0 {
				if cmdStr := strParam(ev.RawOutput, "command"); cmdStr != "" {
					if step := formatTerminalToolStep(workDir, "run_terminal_command", map[string]any{"command": cmdStr}); step != "" {
						emit(step+"\n", true)
					}
				}
			}
		case "text":
			emit(ev.Data, false)
		}

	case "claude":
		var ev struct {
			Type      string          `json:"type"`
			SessionID string          `json:"session_id"`
			Usage     json.RawMessage `json:"usage"`
			Message   struct {
				Usage json.RawMessage `json:"usage"`
			} `json:"message"`
			Event struct {
				Type    string          `json:"type"`
				Usage   json.RawMessage `json:"usage"`
				Message struct {
					Usage json.RawMessage `json:"usage"`
				} `json:"message"`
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
		switch ev.Type {
		case "stream_event":
			u1, ok1 := parseClaudeUsageRaw(ev.Event.Message.Usage)
			noteUsage(u1, ok1)
			u2, ok2 := parseClaudeUsageRaw(ev.Event.Usage)
			noteUsage(u2, ok2)
			if !structured && ev.Event.Type == "content_block_start" && ev.Event.ContentBlock.Type == "tool_use" && ev.Event.ContentBlock.Name != "" {
				if step := formatTerminalToolStep(workDir, ev.Event.ContentBlock.Name, ev.Event.ContentBlock.Input); step != "" {
					emit(step+"\n", true)
				}
			}
			if ev.Event.Type == "content_block_delta" {
				switch ev.Event.Delta.Type {
				case "thinking_delta":
					emit(ev.Event.Delta.Thinking, true)
				case "text_delta":
					emit(ev.Event.Delta.Text, false)
				}
			}
		case "assistant":
			u1, ok1 := parseClaudeUsageRaw(ev.Message.Usage)
			noteUsage(u1, ok1)
			u2, ok2 := parseClaudeUsageRaw(ev.Usage)
			noteUsage(u2, ok2)
		case "result":
			u1, ok1 := parseClaudeUsageRaw(ev.Usage)
			u1.IsAggregate = true
			noteUsage(u1, ok1)
			u2, ok2 := parseClaudeUsageRaw(ev.Message.Usage)
			u2.IsAggregate = true
			noteUsage(u2, ok2)
			if !*emittedText && ev.Result != "" {
				emit(ev.Result, false)
			}
		}

	case "codex":
		var ev struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
			Message  string `json:"message"`
			Error    struct {
				Message string `json:"message"`
			} `json:"error"`
			Item struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Message string `json:"message"`
				Command string `json:"command"`
				Query   string `json:"query"`
				Path    string `json:"path"`
				Changes []struct {
					Path string `json:"path"`
					Kind string `json:"kind"`
				} `json:"changes"`
			} `json:"item"`
			Usage json.RawMessage `json:"usage"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		if ev.ThreadID != "" {
			noteSession(ev.ThreadID)
		}
		if ev.Type == "turn.completed" {
			u, ok := parseCodexUsageRaw(ev.Usage)
			noteUsage(u, ok)
		}
		if ev.Type == "error" || ev.Type == "turn.failed" {
			if msg := firstNonEmpty(ev.Message, ev.Error.Message); msg != "" {
				failure = cliDiagnosticText(msg, maxCLIDetail)
				emit("⚠ "+strings.ReplaceAll(failure, "\n", " ")+"\n", true)
			}
		}
		if !structured && ev.Type == "item.started" {
			switch ev.Item.Type {
			case "command_execution":
				if ev.Item.Command != "" {
					if step := formatTerminalToolStep(workDir, "command_execution", map[string]any{"command": ev.Item.Command}); step != "" {
						emit(step+"\n", true)
					}
				}
			case "web_search":
				if step := formatTerminalToolStep(workDir, "web_search", map[string]any{"query": ev.Item.Query}); step != "" {
					emit(step+"\n", true)
				}
			}
		}
		if ev.Type == "item.completed" {
			switch ev.Item.Type {
			case "reasoning":
				if txt := strings.TrimSpace(ev.Item.Text); txt != "" {
					emit("○ "+strings.ReplaceAll(txt, "\n", " ")+"\n", true)
				}
			case "agent_message":
				if ev.Item.Text != "" {
					if *emittedText {
						emit("\n\n"+ev.Item.Text, false)
					} else {
						emit(ev.Item.Text, false)
					}
				}
			case "file_change":
				if structured {
					return
				}
				var paths []string
				for _, ch := range ev.Item.Changes {
					if p := cleanWorkspaceDisplayArg(workDir, ch.Path); p != "" {
						paths = append(paths, p)
					}
				}
				if len(paths) == 0 {
					if p := cleanWorkspaceDisplayArg(workDir, ev.Item.Path); p != "" {
						paths = append(paths, p)
					}
				}
				switch {
				case len(paths) == 1:
					emit("● Edited 1 file ("+paths[0]+")\n", true)
				case len(paths) > 1:
					shown := paths
					suffix := ""
					if len(shown) > 3 {
						shown = shown[:3]
						suffix = ", …"
					}
					emit(fmt.Sprintf("● Edited %d files (%s%s)\n", len(paths), strings.Join(shown, ", "), suffix), true)
				default:
					emit("● Edited 1 file\n", true)
				}
			case "error":
				if msg := firstNonEmpty(ev.Item.Message, ev.Item.Text); msg != "" {
					failure = cliDiagnosticText(msg, maxCLIDetail)
					emit("⚠ "+strings.ReplaceAll(failure, "\n", " ")+"\n", true)
				}
			}
		}
	}
	return failure
}
