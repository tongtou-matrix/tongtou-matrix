package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

func tracker(ctx context.Context) *progressTracker {
	if e := currentExecution(ctx); e != nil {
		return &e.track
	}
	return nil
}

func progressEmit(ctx context.Context, emit deltaFunc) deltaFunc {
	p := tracker(ctx)
	return func(chunk string, reasoning bool) {
		if ctx.Err() != nil {
			return
		}
		if reasoning && chunk != "" {
			p.touch(time.Now())
		} else {
			p.text(time.Now(), chunk)
		}
		emit(chunk, reasoning)
	}
}

type monitoredBody struct {
	io.ReadCloser
	p *progressTracker
}

func (r monitoredBody) Read(b []byte) (int, error) {
	n, err := r.ReadCloser.Read(b)
	if n > 0 {
		r.p.touch(time.Now())
	}
	return n, err
}

func observeResponse(ctx context.Context, resp *http.Response) {
	if p := tracker(ctx); p != nil {
		resp.Body = monitoredBody{resp.Body, p}
	}
}

// Record only structured lifecycle transitions, never rendered tool text.
func (p *progressTracker) toolFrame(line string) {
	if p == nil {
		return
	}
	var frame struct {
		Type   string
		Item   struct{ ID, Type string }
		ToolID string `json:"tool_call_id"`
	}
	if json.Unmarshal([]byte(line), &frame) != nil {
		return
	}
	switch frame.Type {
	case "item.started", "item.completed":
		switch frame.Item.Type {
		case "command_execution", "web_search", "file_change", "mcp_tool_call":
			p.phase(time.Now(), frame.Item.ID, frame.Type == "item.started")
		}
	case "tool_call", "tool_result":
		p.phase(time.Now(), frame.ToolID, frame.Type == "tool_call")
	}
}
