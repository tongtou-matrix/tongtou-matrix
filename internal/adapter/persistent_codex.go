package adapter

import (
	"encoding/json"
	"strconv"
	"strings"
)

func (io TurnIO) readFrame(dst any) error {
	raw, err := io.Receive()
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, dst) != nil {
		return errPersistentFrame
	}
	return nil
}

type codexFrame struct {
	ID, Result, Error json.RawMessage
	Method            string
	Params            json.RawMessage
}

func (io TurnIO) codexFrame() (codexFrame, error) {
	var f codexFrame
	if err := io.readFrame(&f); err != nil {
		return f, err
	}
	if len(f.Error) > 0 || f.Method == "error" {
		return f, errPersistentFrame
	}
	if f.Method != "" && f.ID != nil {
		return f, io.refuseRequest()
	}
	if f.Method == "" && f.ID == nil {
		return f, errPersistentFrame
	}
	return f, nil
}

type codexResult struct {
	Thread struct{ ID string }
	Turn   struct{ ID, Status string }
}

// app-server has exactly one outstanding client request on this connection.
// Notifications may precede the corresponding response.
func (p *PersistentProtocol) request(io TurnIO, method string, params map[string]any) (codexResult, error) {
	p.seq++
	var reply codexResult
	if err := io.Send(map[string]any{"id": p.seq, "method": method, "params": params}); err != nil {
		return reply, err
	}
	for {
		f, err := io.codexFrame()
		if err != nil {
			return reply, err
		}
		if f.ID == nil {
			switch f.Method {
			case "turn/completed", "item/agentMessage/delta", "item/completed":
				return reply, errPersistentFrame
			}
			continue
		}
		if string(f.ID) != strconv.Itoa(p.seq) || string(f.Result) == "null" || json.Unmarshal(f.Result, &reply) != nil {
			return reply, errPersistentFrame
		}
		return reply, nil
	}
}

func (p *PersistentProtocol) initialize(io TurnIO) error {
	client := map[string]string{"name": "tongtou_matrix", "title": "Tongtou Matrix", "version": "1"}
	if _, err := p.request(io, "initialize", map[string]any{"clientInfo": client, "capabilities": nil}); err != nil {
		return err
	}
	if err := io.Send(map[string]string{"method": "initialized"}); err != nil {
		return err
	}
	params := map[string]any{"approvalPolicy": "never", "sandbox": "read-only"}
	if p.writable {
		params["sandbox"] = "workspace-write"
	}
	if p.cwd != "" {
		params["cwd"] = p.cwd
	}
	if p.model != "" {
		params["model"] = p.model
	}
	reply, err := p.request(io, "thread/start", params)
	if err != nil {
		return err
	}
	if strings.TrimSpace(reply.Thread.ID) == "" {
		return errPersistentFrame
	}
	p.sessionID = reply.Thread.ID
	io.Session(p.sessionID)
	return nil
}

func (p *PersistentProtocol) codexTurn(prompt string, io TurnIO) error {
	if p.sessionID == "" {
		if err := p.initialize(io); err != nil {
			return err
		}
	}
	params := map[string]any{
		"threadId": p.sessionID,
		"input":    []map[string]any{{"type": "text", "text": prompt, "text_elements": []any{}}},
	}
	if p.effort != "" {
		params["effort"] = p.effort
	}
	reply, err := p.request(io, "turn/start", params)
	if err != nil {
		return err
	}
	turn := reply.Turn
	if !p.claimTurn(turn.ID) || (turn.Status != "" && turn.Status != "inProgress") {
		return errPersistentFrame
	}
	return p.readTurn(io)
}

type codexEvent struct {
	ThreadID, TurnID, ItemID, Delta string
	Turn                            struct {
		ID, Status string
		Error      *json.RawMessage
	}
	Item       struct{ Type, ID, Text string }
	TokenUsage struct {
		Last struct{ InputTokens, OutputTokens int64 }
	}
}

func (p *PersistentProtocol) readTurn(io TurnIO) error {
	var text codexText
	for {
		f, err := io.codexFrame()
		if err != nil {
			return err
		}
		switch f.Method {
		case "":
			return errPersistentFrame
		case "item/started", "item/agentMessage/delta", "item/completed", "turn/completed", "thread/tokenUsage/updated":
		default:
			continue
		}
		var event codexEvent
		if json.Unmarshal(f.Params, &event) != nil || event.ThreadID != p.sessionID {
			return errPersistentFrame
		}
		if f.Method == "turn/completed" {
			t := event.Turn
			if t.ID != p.lastTurn || t.Status != "completed" || t.Error != nil || !text.hasAnswer {
				return errPersistentFrame
			}
			return nil
		}
		if event.TurnID != p.lastTurn {
			return errPersistentFrame
		}
		if p.process != nil && (f.Method == "item/started" || f.Method == "item/completed") && event.Item.Type != "agentMessage" {
			p.process(f.Method, f.Params)
		}
		switch f.Method {
		case "thread/tokenUsage/updated":
			u := event.TokenUsage.Last
			io.tokens(u.OutputTokens, u.InputTokens)
		case "item/agentMessage/delta", "item/completed":
			if err := text.update(io, f.Method, &event); err != nil {
				return err
			}
		}
	}
}

type codexText struct {
	itemID    string
	partial   strings.Builder
	hasAnswer bool
}

func (t *codexText) update(io TurnIO, method string, event *codexEvent) error {
	id, chunk := event.ItemID, event.Delta
	if method == "item/completed" {
		if event.Item.Type != "agentMessage" {
			return nil
		}
		id = event.Item.ID
		if !strings.HasPrefix(event.Item.Text, t.partial.String()) {
			return errPersistentFrame
		}
		chunk = event.Item.Text[t.partial.Len():]
	}
	if id == "" || (t.itemID != "" && id != t.itemID) {
		return errPersistentFrame
	}
	if t.itemID == "" && t.hasAnswer {
		io.Emit("\n\n", false)
	}
	if chunk != "" {
		io.Emit(chunk, false)
		t.hasAnswer = t.hasAnswer || strings.TrimSpace(chunk) != ""
	}
	if method == "item/completed" {
		t.itemID = ""
		t.partial.Reset()
	} else {
		t.itemID = id
		t.partial.WriteString(chunk)
	}
	return nil
}
