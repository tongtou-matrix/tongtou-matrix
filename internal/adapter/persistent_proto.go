package adapter

import (
	"encoding/json"
	"errors"
	"strings"
)

// PersistentSupported is a capability check, independent of seat opt-in.
// Grok streaming-json is one-way. No other route inherits a CLI's capability.
func PersistentSupported(name string) bool {
	return name == "codex" || name == "claude"
}

// PersistentProtocol belongs to one process and handles one turn at a time.
// A new instance always starts fresh. No session identifier can be supplied.
type PersistentProtocol struct {
	name, cwd, model, effort string
	writable                 bool
	sessionID, lastTurn      string
	seen                     map[string]bool
	seq                      int
	failed                   bool
	acp                      ACPHook
	process                  func(string, []byte)
}

// SetProcessObserver installs a synchronous, local observer for validated
// tool events. The single owner clears it before returning the seat to idle.
func (p *PersistentProtocol) SetProcessObserver(observe func(string, []byte)) {
	p.process = observe
}

// The CLI owns these IDs. A delayed result must not attest a later command,
// even if several valid responses have arrived in the meantime.
func (p *PersistentProtocol) claimTurn(id string) bool {
	if strings.TrimSpace(id) == "" || len(id) > 256 || p.seen[id] {
		return false
	}
	if p.seen == nil {
		p.seen = make(map[string]bool)
	}
	p.seen[id] = true
	p.lastTurn = id
	return true
}

// NewPersistentProtocol returns nil for a route without verified multi-turn framing.
func NewPersistentProtocol(name, cwd, model, effort string, writable bool) *PersistentProtocol {
	if !PersistentSupported(name) {
		return nil
	}
	return &PersistentProtocol{name: name, cwd: cwd, model: model, effort: effort, writable: writable}
}

// TurnIO is scoped to the current turn. Send and Receive carry single JSON
// frames on the seat's own stdio pipes. Hooks must not retain callbacks.
type TurnIO struct {
	Send    func(any) error
	Receive func() ([]byte, error)
	Emit    func(string, bool)
	Session func(string)
	Usage   func(int64, int64)
	Pending func(bool)
}

// ACPHook is an optional, explicitly supplied ACP JSON-RPC stdio codec.
// No built-in route enables an external agent or discovers one from PATH.
type ACPHook func(prompt string, stream TurnIO) error

func NewApprovedACP(hook ACPHook) *PersistentProtocol {
	if hook == nil {
		return nil
	}
	return &PersistentProtocol{name: "acp", acp: hook}
}

var errPersistentFrame = errors.New("persistent CLI protocol failure")

// Turn fails closed on a partial exchange. Even if called again, a poisoned
// codec will not initiate another request on this connection.
func (p *PersistentProtocol) Turn(prompt string, send func(any) error, recv func() ([]byte, error),
	emit func(string, bool), session func(string), usage func(int64, int64), pending func(bool)) error {
	if p == nil || p.failed {
		return errPersistentFrame
	}
	p.failed = true
	io := TurnIO{send, recv, emit, session, usage, pending}
	var err error
	switch p.name {
	case "codex":
		err = p.codexTurn(prompt, io)
	case "claude":
		err = p.claudeTurn(prompt, io)
	case "acp":
		err = p.acp(prompt, io)
	default:
		return errPersistentFrame
	}
	p.failed = err != nil
	return err
}

func (io TurnIO) tokens(out int64, inputs ...int64) {
	const limit = 1_000_000_000
	if out < 0 || out > limit {
		return
	}
	var in int64
	for _, n := range inputs {
		if n < 0 || n > limit-in-out {
			return
		}
		in += n
	}
	if in+out > 0 {
		io.Usage(in, out)
	}
}

// Never grant a server-initiated request by default. The parent shuts the
// connection down and leaves the unconfirmed turn for local reconciliation.
func (io TurnIO) refuseRequest() error {
	io.Pending(true)
	defer io.Pending(false)
	return errors.New("persistent CLI requested interactive approval")
}

type claudeFrame struct {
	Type, Subtype, Result, UUID string
	SessionID                   string  `json:"session_id"`
	IsError                     *bool   `json:"is_error"`
	ParentTool                  *string `json:"parent_tool_use_id"`
	Event                       struct {
		Type  string
		Block json.RawMessage `json:"content_block"`
		Delta struct{ Type, Text, Thinking string }
	}
	Message struct{ Content json.RawMessage }
	Usage   struct {
		Input   int64 `json:"input_tokens"`
		Output  int64 `json:"output_tokens"`
		Read    int64 `json:"cache_read_input_tokens"`
		Created int64 `json:"cache_creation_input_tokens"`
	}
}

func (p *PersistentProtocol) claudeTurn(prompt string, io TurnIO) error {
	if err := io.Send(map[string]any{
		"type": "user", "session_id": p.sessionID, "parent_tool_use_id": nil,
		"message": map[string]string{"role": "user", "content": prompt},
	}); err != nil {
		return err
	}
	var text strings.Builder
	for {
		var f claudeFrame
		if err := io.readFrame(&f); err != nil {
			return err
		}
		switch f.Type {
		case "control_request":
			return io.refuseRequest()
		case "", "error":
			return errPersistentFrame
		}
		if f.ParentTool != nil {
			continue
		}
		if f.SessionID != "" && p.sessionID != "" && f.SessionID != p.sessionID {
			return errPersistentFrame
		}
		if f.SessionID != "" && p.sessionID == "" {
			p.sessionID = f.SessionID
			io.Session(f.SessionID)
		}
		switch f.Type {
		case "stream_event":
			if p.process != nil && f.Event.Type == "content_block_start" {
				p.process("content_block_start", f.Event.Block)
			}
			f.delta(io, &text)
		case "assistant", "user":
			if p.process != nil {
				p.process(f.Type, f.Message.Content)
			}
		case "result":
			return p.claudeResult(f, io, text.String())
		}
	}
}

func (f *claudeFrame) delta(io TurnIO, text *strings.Builder) {
	switch f.Event.Type {
	case "message_start":
		text.Reset()
	case "content_block_delta":
		d := f.Event.Delta
		switch d.Type {
		case "text_delta":
			text.WriteString(d.Text)
			io.Emit(d.Text, false)
		case "thinking_delta":
			io.Emit(d.Thinking, true)
		}
	}
}

func (p *PersistentProtocol) claudeResult(f claudeFrame, io TurnIO, partial string) error {
	if strings.TrimSpace(f.SessionID) == "" || f.Subtype != "success" || f.IsError == nil || *f.IsError ||
		strings.TrimSpace(f.Result) == "" || !p.claimTurn(f.UUID) {
		return errPersistentFrame
	}
	// A conflicting terminal summary cannot attest the bytes already sent.
	// Some versions trim whitespace when formatting the result.
	if !strings.HasPrefix(f.Result, partial) {
		if strings.TrimSpace(partial) != strings.TrimSpace(f.Result) {
			return errPersistentFrame
		}
		partial = f.Result
	}
	if suffix := strings.TrimPrefix(f.Result, partial); suffix != "" {
		io.Emit(suffix, false)
	}
	u := f.Usage
	io.tokens(u.Output, u.Input, u.Read, u.Created)
	return nil
}
