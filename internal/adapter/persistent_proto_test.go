package adapter

import (
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

type persistentWire struct {
	sent, frames           []string
	text, thought, session string
	pending                []bool
	in, out                int64
	writeErr               error
}

func (w *persistentWire) send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.sent = append(w.sent, string(data))
	return w.writeErr
}

func (w *persistentWire) read() ([]byte, error) {
	if len(w.frames) == 0 {
		return nil, io.EOF
	}
	data := []byte(w.frames[0])
	w.frames = w.frames[1:]
	return data, nil
}

func (w *persistentWire) run(p *PersistentProtocol, prompt string) error {
	return p.Turn(prompt, w.send, w.read, func(s string, thinking bool) {
		if thinking {
			w.thought += s
		} else {
			w.text += s
		}
	}, func(id string) { w.session = id }, func(in, out int64) { w.in, w.out = in, out }, func(v bool) { w.pending = append(w.pending, v) })
}

const (
	initOK   = `{"id":1,"result":{"userAgent":"codex" }}`
	threadOK = `{"id":2,"result":{"thread":{"id":"thread1"}}}`
	turnOK   = `{"id":3,"result":{"turn":{"id":"turn1","status":"inProgress"}}}`
	turnText = `{"method":"item/agentMessage/delta","params":{"threadId":"thread1","turnId":"turn1","itemId":"m","delta":"hi"}}`
	turnItem = `{"method":"item/completed","params":{"threadId":"thread1","turnId":"turn1","item":{"type":"agentMessage","id":"m","text":"hi!"}}}`
	turnDone = `{"method":"turn/completed","params":{"threadId":"thread1","turn":{"id":"turn1","status":"completed","error":null}}}`
	claudeOK = `{"type":"result","session_id":"session1","uuid":"answer1","subtype":"success","is_error":false,"result":"hi!",` +
		`"usage":{"input_tokens":4,"output_tokens":3,"cache_read_input_tokens":1,"cache_creation_input_tokens":2}}`
)

func TestPersistentCodexMultiplexedNotifications(t *testing.T) {
	p := NewPersistentProtocol("codex", "/project", "model", "high", false)
	w := persistentWire{frames: []string{
		initOK, `{"method":"thread/started"}`, threadOK, turnOK, turnText, turnItem,
		`{"method":"thread/tokenUsage/updated","params":{"threadId":"thread1","turnId":"turn1","tokenUsage":{"last":{"inputTokens":5,"outputTokens":2}}}}`,
		turnDone,
		`{"id":4,"result":{"turn":{"id":"turn2"}}}`,
		strings.ReplaceAll(turnItem, "turn1", "turn2"), strings.ReplaceAll(turnDone, "turn1", "turn2"),
	}}
	if err := w.run(p, "one"); err != nil {
		t.Fatal(err)
	}
	if w.session != "thread1" || w.text != "hi!" || w.in != 5 || w.out != 2 {
		t.Fatalf("turn one: %+v", w)
	}
	if err := w.run(p, "two"); err != nil {
		t.Fatal(err)
	}
	if len(w.sent) != 5 || w.text != "hi!hi!" || len(w.frames) != 0 {
		t.Fatalf("turn two: %+v", w)
	}
	for i, method := range []string{"initialize", "initialized", "thread/start", "turn/start", "turn/start"} {
		if !strings.Contains(w.sent[i], `"method":"`+method+`"`) {
			t.Fatal(w.sent[i])
		}
	}
	for _, want := range []string{`"cwd":"/project"`, `"sandbox":"read-only"`, `"approvalPolicy":"never"`, `"model":"model"`} {
		if !strings.Contains(w.sent[2], want) {
			t.Fatal(w.sent[2])
		}
	}
	for _, want := range []string{`"threadId":"thread1"`, `"text":"two"`, `"effort":"high"`} {
		if !strings.Contains(w.sent[4], want) {
			t.Fatal(w.sent[4])
		}
	}
}

func TestPersistentClaudeBidi(t *testing.T) {
	p := NewPersistentProtocol("claude", "", "", "", false)
	w := persistentWire{frames: []string{
		`{"type":"system","subtype":"init","session_id":"session1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"note"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi!"}]}}`,
		claudeOK, strings.ReplaceAll(claudeOK, "answer1", "answer2"),
	}}
	if err := w.run(p, "one"); err != nil {
		t.Fatal(err)
	}
	if w.session != "session1" || w.text != "hi!" || w.thought != "note" || w.in != 7 || w.out != 3 {
		t.Fatalf("%+v", w)
	}
	if err := w.run(p, "two"); err != nil {
		t.Fatal(err)
	}
	if len(w.sent) != 2 || w.text != "hi!hi!" || len(w.frames) != 0 {
		t.Fatalf("%+v", w)
	}
	if !strings.Contains(w.sent[0], `"session_id":""`) || !strings.Contains(w.sent[1], `"session_id":"session1"`) ||
		!strings.Contains(w.sent[1], `"message":{"content":"two","role":"user"}`) {
		t.Fatal(w.sent)
	}
}

func TestPersistentCodecQuarantinesFailures(t *testing.T) {
	for _, tc := range []struct {
		name, cli string
		frames    []string
	}{
		{"malformed", "codex", []string{"{"}},
		{"mismatched RPC", "codex", []string{threadOK}},
		{"rpc error", "codex", []string{initOK, `{"id":2,"error":{"code":1}}`}},
		{"partial answer", "codex", []string{initOK, threadOK, turnOK, turnText}},
		{"wrong turn", "codex", []string{initOK, threadOK, turnOK, turnText, strings.ReplaceAll(turnDone, "turn1", "other")}},
		{"wrong thread", "codex", []string{initOK, threadOK, turnOK, strings.ReplaceAll(turnText, "thread1", "other"), turnDone}},
		{"failed", "codex", []string{initOK, threadOK, turnOK, turnText, strings.ReplaceAll(turnDone, `"completed"`, `"failed"`)}},
		{"empty", "codex", []string{initOK, threadOK, turnOK, turnDone}},
		{"api error", "claude", []string{strings.ReplaceAll(claudeOK, "false", "true")}},
		{"missing status", "claude", []string{strings.ReplaceAll(claudeOK, `"is_error":false,`, "")}},
		{"missing turn ID", "claude", []string{strings.ReplaceAll(claudeOK, `"uuid":"answer1",`, "")}},
		{"wrong session", "claude", []string{`{"type":"system","session_id":"elsewhere"}`, claudeOK}},
		{"no terminal", "claude", []string{`{"type":"assistant"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPersistentProtocol(tc.cli, "", "", "", true)
			w := persistentWire{frames: tc.frames}
			if w.run(p, "one") == nil {
				t.Fatal("accepted incomplete or unrelated result")
			}
			n := len(w.sent)
			if w.run(p, "two") == nil || len(w.sent) != n {
				t.Fatal("reused failed protocol")
			}
		})
	}
}

func TestPersistentClaudeRejectsStaleOrConflictingResult(t *testing.T) {
	p := NewPersistentProtocol("claude", "", "", "", false)
	w := persistentWire{frames: []string{claudeOK, strings.ReplaceAll(claudeOK, "answer1", "answer2"), claudeOK}}
	if err := w.run(p, "one"); err != nil {
		t.Fatal(err)
	}
	if err := w.run(p, "two"); err != nil {
		t.Fatal(err)
	}
	if w.run(p, "three") == nil || w.text != "hi!hi!" {
		t.Fatal("duplicate result confirmed a new turn")
	}
	p = NewPersistentProtocol("claude", "", "", "", false)
	w = persistentWire{frames: []string{
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"partial"}}}`,
		claudeOK,
	}}
	if w.run(p, "one") == nil || w.text != "partial" {
		t.Fatal("conflicting terminal result appended to partial text")
	}
}

func TestPersistentNoImplicitApprovalOrRetry(t *testing.T) {
	for _, name := range []string{"codex", "claude"} {
		frame := `{"id":"req","method":"item/commandExecution/requestApproval"}`
		if name == "claude" {
			frame = `{"type":"control_request"}`
		}
		p := NewPersistentProtocol(name, "", "", "", false)
		w := persistentWire{frames: []string{frame}}
		if w.run(p, "one") == nil || !slices.Equal(w.pending, []bool{true, false}) || len(w.sent) != 1 {
			t.Fatalf("%+v", w)
		}
		p = NewPersistentProtocol(name, "", "", "", false)
		w = persistentWire{writeErr: io.ErrClosedPipe, frames: []string{initOK, claudeOK}}
		if !errors.Is(w.run(p, "one"), io.ErrClosedPipe) || len(w.sent) != 1 || len(w.frames) != 2 {
			t.Fatalf("%+v", w)
		}
	}
}

func TestPersistentExplicitACPOnly(t *testing.T) {
	for _, name := range []string{"grok", "agy", "gemini", "qwen", "acp", ""} {
		if PersistentSupported(name) || NewPersistentProtocol(name, "", "", "", false) != nil {
			t.Fatal(name)
		}
	}
	if NewApprovedACP(nil) != nil {
		t.Fatal("empty hook")
	}
	p := NewApprovedACP(func(prompt string, stream TurnIO) error {
		return stream.Send(map[string]any{"jsonrpc": "2.0", "method": "session/prompt", "id": 1, "params": map[string]string{"prompt": prompt}})
	})
	var w persistentWire
	if err := w.run(p, "one"); err != nil || len(w.sent) != 1 || !strings.Contains(w.sent[0], `"method":"session/prompt"`) {
		t.Fatal(err, w.sent)
	}
}
