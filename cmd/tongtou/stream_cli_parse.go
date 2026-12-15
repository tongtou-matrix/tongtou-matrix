package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

type claudeUsagePayload struct {
	InputTokens         int `json:"input_tokens"`
	CacheReadTokens     int `json:"cache_read_input_tokens"`
	CacheCreationTokens int `json:"cache_creation_input_tokens"`
	OutputTokens        int `json:"output_tokens"`
}

func (u claudeUsagePayload) toSeatUsage() seatUsage {
	inTotal := u.InputTokens + u.CacheReadTokens + u.CacheCreationTokens
	return seatUsage{
		InputTokens:         inTotal,
		OutputTokens:        u.OutputTokens,
		CachedTokens:        u.CacheReadTokens,
		CacheCreationTokens: u.CacheCreationTokens,
	}
}

func parseCLIJSONLine(name, workDir, line string, emittedText, emittedThought *bool, onSession func(string), onUsage func(seatUsage), emit deltaFunc) {
	noteSession := func(id string) {
		if onSession != nil && cliSessionIDRe.MatchString(id) {
			onSession(id)
		}
	}
	noteUsage := func(u seatUsage) {
		if onUsage != nil && (u.InputTokens > 0 || u.OutputTokens > 0 || u.CachedTokens > 0 || u.CacheCreationTokens > 0) {
			onUsage(u)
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
			noteUsage(seatUsage{
				InputTokens:  max(u.InputTokens, u.CacheReadTokens),
				OutputTokens: u.OutputTokens,
				CachedTokens: u.CacheReadTokens,
			})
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
			ru := ev.Result.Usage
			noteUsage(seatUsage{
				InputTokens:  max(ru.InputTokens, ru.CacheReadTokens),
				OutputTokens: ru.OutputTokens,
				CachedTokens: ru.CacheReadTokens,
			})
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
		noteUsage(seatUsage{
			InputTokens:  ev.Usage.InputTokens + ev.Usage.CacheReadTokens,
			OutputTokens: ev.Usage.OutputTokens,
			CachedTokens: ev.Usage.CacheReadTokens,
		})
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
			Type      string             `json:"type"`
			SessionID string             `json:"session_id"`
			Usage     claudeUsagePayload `json:"usage"`
			Message   struct {
				Usage claudeUsagePayload `json:"usage"`
			} `json:"message"`
			Event struct {
				Type         string             `json:"type"`
				Usage        claudeUsagePayload `json:"usage"`
				Message      struct {
					Usage claudeUsagePayload `json:"usage"`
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
			noteUsage(ev.Event.Message.Usage.toSeatUsage())
			noteUsage(ev.Event.Usage.toSeatUsage())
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
		case "assistant":
			noteUsage(ev.Message.Usage.toSeatUsage())
			noteUsage(ev.Usage.toSeatUsage())
		case "result":
			noteUsage(ev.Usage.toSeatUsage())
			noteUsage(ev.Message.Usage.toSeatUsage())
			if !*emittedText && ev.Result != "" {
				emit(ev.Result, false)
			}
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
				InputTokens       int `json:"input_tokens"`
				CachedInputTokens int `json:"cached_input_tokens"`
				OutputTokens      int `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return
		}
		if ev.ThreadID != "" {
			noteSession(ev.ThreadID)
		}
		if ev.Type == "turn.completed" {
			noteUsage(seatUsage{
				InputTokens:  ev.Usage.InputTokens,
				OutputTokens: ev.Usage.OutputTokens,
				CachedTokens: ev.Usage.CachedInputTokens,
			})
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
