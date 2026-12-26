package main

import (
	"cmp"
	"encoding/json"
	"strconv"
	"strings"
)

// Collect only named tool frames. Text, diagnostics and usage stay on
// their existing paths. A result snapshot is the unit of redaction.
func (p *processSummary) frame(name, line string) {
	if p == nil || p.closed {
		return
	}
	data := []byte(line)
	switch name {
	case "codex":
		var f struct {
			Type string
			Item processItem
		}
		if json.Unmarshal(data, &f) == nil {
			p.codex(f.Type, f.Item)
		}
	case "grok":
		p.grok(data)
	case "agy", "agy-claude":
		p.agy(data)
	case "claude":
		var f struct {
			Type   string
			Parent *string `json:"parent_tool_use_id"`
			Event  struct {
				Type  string
				Block json.RawMessage `json:"content_block"`
			}
			Message struct{ Content json.RawMessage }
		}
		if json.Unmarshal(data, &f) != nil || f.Parent != nil {
			return
		}
		switch f.Type {
		case "stream_event":
			if f.Event.Type == "content_block_start" {
				p.persistentFrame(f.Event.Type, f.Event.Block)
			}
		case "assistant", "user":
			p.persistentFrame(f.Type, f.Message.Content)
		}
	}
}

// The persistent protocol calls this only after validating the current
// session and (on app-server) turn. Never snoop the unvalidated OS pipe.
func (p *processSummary) persistentFrame(kind string, data []byte) {
	switch kind {
	case "item/started", "item/completed":
		var params struct{ Item processItem }
		if json.Unmarshal(data, &params) == nil {
			p.codex(kind, params.Item)
		}
	case "content_block_start":
		var block processBlock
		if json.Unmarshal(data, &block) == nil && block.Type == "tool_use" {
			p.claude(block)
		}
	case "user", "assistant":
		var blocks []processBlock
		if json.Unmarshal(data, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			if (kind == "user" && b.Type == "tool_result") || (kind == "assistant" && b.Type == "tool_use") {
				p.claude(b)
			}
		}
	}
}

type processItem struct {
	ID, Type, Command, Status string
	Output                    string `json:"aggregated_output"`
	Aggregate                 string `json:"aggregatedOutput"`
	Code                      *int   `json:"exit_code"`
	Exit                      *int   `json:"exitCode"`
	Duration                  int64  `json:"duration_ms"`
	Elapsed                   int64  `json:"durationMs"`
}

func (p *processSummary) codex(kind string, i processItem) {
	switch i.Type {
	case "command_execution", "commandExecution", "web_search", "webSearch", "file_change", "fileChange", "mcp_tool_call", "mcpToolCall":
	default:
		return
	}
	ev := processEvent{id: i.ID, tool: i.Type, command: i.Command}
	switch kind {
	case "item.started", "item/started":
		ev.status = "running"
	case "item.completed", "item/completed":
		ev.status = processResult(i.Status)
		ev.output = cmp.Or(i.Output, i.Aggregate)
		ev.exit = i.Code
		if ev.exit == nil {
			ev.exit = i.Exit
		}
		ev.duration = max(i.Duration, i.Elapsed)
	default:
		return
	}
	p.record(ev)
}

func processResult(status string) string {
	switch strings.ToLower(status) {
	case "failed", "failure", "error", "declined", "denied", "cancelled", "canceled":
		return "error"
	case "", "done", "completed", "success", "succeeded":
		return "done"
	}
	return "unknown"
}

type processBlock struct {
	ID, Type, Name string
	Input          struct{ Command string }
	ResultID       string `json:"tool_use_id"`
	IsError        bool   `json:"is_error"`
	Content        json.RawMessage
}

func (p *processSummary) claude(b processBlock) {
	if b.Type == "tool_use" {
		p.record(processEvent{id: b.ID, tool: b.Name, command: b.Input.Command, status: "running"})
		return
	}
	if b.ResultID == "" {
		return
	}
	ev := processEvent{id: b.ResultID, status: "done"}
	if b.IsError {
		ev.status = "error"
	}
	// Structured content may contain images or other non-terminal data.
	if json.Unmarshal(b.Content, &ev.output) != nil {
		var blocks []struct{ Type, Text string }
		if json.Unmarshal(b.Content, &blocks) == nil && len(blocks) == 1 && blocks[0].Type == "text" {
			ev.output = blocks[0].Text
		}
	}
	p.record(ev)
}

func (p *processSummary) agy(data []byte) {
	var f struct {
		Event string
		Step  struct {
			Type    string `json:"step_type"`
			State   string
			Index   *int    `json:"step_index"`
			Name    string  `json:"tool_name"`
			Seconds float64 `json:"duration_seconds"`
			Info    struct {
				Parameters struct{ CommandLine, Command string }
				Output     json.RawMessage
				Exit       *int `json:"exit_code"`
			} `json:"tool_info"`
		} `json:"step_update"`
	}
	if json.Unmarshal(data, &f) != nil || f.Event != "step_update" || f.Step.Type != "tool" {
		return
	}
	s := f.Step
	ev := processEvent{tool: s.Name, command: firstNonEmpty(s.Info.Parameters.CommandLine, s.Info.Parameters.Command)}
	if s.Index != nil {
		ev.id = strconv.Itoa(*s.Index)
	}
	switch s.State {
	case "ACTIVE":
		ev.status = "running"
	case "DONE", "ERROR", "FAILED", "CANCELLED":
		ev.status = processResult(s.State)
		ev.exit = s.Info.Exit
		ev.duration = int64(s.Seconds * 1000)
		_ = json.Unmarshal(s.Info.Output, &ev.output)
	default:
		return
	}
	p.record(ev)
}

func (p *processSummary) grok(data []byte) {
	var f struct {
		ID, Type, Name, ToolName, ToolCallID, Status string
		CallID                                       string `json:"tool_call_id"`
		Tool                                         string `json:"tool_name"`
		RawInput, Args                               struct{ Command string }
		RawOutput                                    struct {
			Command, Stdout, Output string
			Exit                    *int `json:"exit_code"`
			Code                    *int `json:"exitCode"`
		}
	}
	if json.Unmarshal(data, &f) != nil {
		return
	}
	ev := processEvent{id: firstNonEmpty(f.ToolCallID, f.CallID, f.ID), tool: firstNonEmpty(f.ToolName, f.Tool, f.Name)}
	switch f.Type {
	case "tool_call", "tool_use", "tool":
		ev.command = firstNonEmpty(f.RawInput.Command, f.Args.Command)
		ev.status = "running"
		if ev.tool == "" {
			ev.tool = "tool"
		}
	case "tool_result", "tool_call_update":
		if f.Type == "tool_call_update" && (f.Status == "" || processResult(f.Status) == "unknown") {
			return
		}
		ev.status = processResult(f.Status)
		ev.command = f.RawOutput.Command
		if ev.tool == "" && ev.command != "" {
			ev.tool = "run_terminal_command"
		}
		ev.output = cmp.Or(f.RawOutput.Stdout, f.RawOutput.Output)
		ev.exit = f.RawOutput.Exit
		if ev.exit == nil {
			ev.exit = f.RawOutput.Code
		}
	default:
		return
	}
	p.record(ev)
}
