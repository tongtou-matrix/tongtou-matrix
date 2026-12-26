package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// PeerProvider is minted by the host for one transport. Methods must check
// the live binding under the same lock as their operation, even after Check.
type PeerProvider interface {
	Check(context.Context) error
	Send(context.Context, protocol.PeerSend) (any, error)
	Read(context.Context, protocol.PeerRead) (any, error)
	Roster(context.Context) (any, error)
}

var errPeerUnavailable = errors.New("peer operation unavailable")

// NewPeerServer creates an isolated namespace with no read-only admin tools.
func NewPeerServer(p PeerProvider) (*Server, error) {
	if p == nil || reflect.ValueOf(p).Kind() == reflect.Pointer && reflect.ValueOf(p).IsNil() {
		return nil, errPeerUnavailable
	}
	return &Server{peer: p, version: mcpServerVersion}, nil
}

// PeerTools returns fresh schemas so a caller cannot change another seat's tools.
func PeerTools() []protocol.PeerTool {
	object := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	}
	text := map[string]any{"type": "string"}
	seq := map[string]any{"type": "integer", "minimum": 0}
	send := object(map[string]any{
		"to": text, "body": text, "summary": text, "in_reply_to": text,
		"kind": map[string]any{"type": "string", "enum": []string{
			"brief", "proposal", "critique", "vote", "verdict", "halt", "handoff",
		}},
		"data_class": map[string]any{"type": "string", "enum": []string{"P0", "P1", "P2"}},
	})
	send["required"] = []string{"to", "kind", "data_class"}
	send["anyOf"] = []map[string]any{{"required": []string{"body"}}, {"required": []string{"summary"}}}
	read := object(map[string]any{"since_seq": seq, "cursor": seq})
	read["not"] = map[string]any{"required": []string{"since_seq", "cursor"}}
	return []protocol.PeerTool{
		{Name: "peer_send", Description: "Send body or summary to a seat or broadcast to *.", InputSchema: send},
		{Name: "peer_read", Description: "Read after since_seq or opaque cursor. Blind cursors replay from the start after unseal. Deduplicate by id.", InputSchema: read},
		{Name: "peer_roster", Description: "Read bound seat, roster, epoch and blind phase.", InputSchema: object(map[string]any{})},
	}
}

func (s *Server) decodeRequest(raw []byte, req *rpcRequest) error {
	if s.peer == nil {
		return json.Unmarshal(raw, req)
	}
	return peerObject(raw, req, "jsonrpc", "method", "id", "params")
}

func (s *Server) checkPeerRequest(ctx context.Context, id json.RawMessage) error {
	// A write needs a correlatable response. Bound the escaped id so it
	// cannot crowd the result out of an otherwise valid response frame.
	if bytes.Equal(id, nullRawID) || len(id) > 1024 || redact.VerifyCleanFinalBytes(id) != nil {
		return ErrInvalidParams
	}
	if encoded, err := json.Marshal(id); err != nil || len(encoded) > 1024 {
		return ErrInvalidParams
	}
	if ctx.Err() != nil || s.peer.Check(ctx) != nil {
		return errPeerUnavailable
	}
	return nil
}

// DisallowUnknownFields alone would still accept aliases, duplicate fields
// and nulls silently decoded as zero values.
func peerObject(raw []byte, dst any, keys ...string) error {
	if !utf8.Valid(raw) || redact.ValidateJSONStructure(raw) != nil || decodeStrictObject(raw, dst) != nil {
		return ErrInvalidParams
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return ErrInvalidParams
	}
	for key, v := range fields {
		if !slices.Contains(keys, key) || bytes.Equal(v, nullRawID) {
			return ErrInvalidParams
		}
	}
	return nil
}

func (s *Server) dispatchPeer(ctx context.Context, raw []byte) (any, *rpcError) {
	var params struct {
		toolCallParams
		Meta map[string]json.RawMessage `json:"_meta,omitempty"` // MCP metadata carries no authority.
	}
	invalid := &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: invalid peer call"}
	if peerObject(raw, &params, "name", "arguments", "_meta") != nil {
		return nil, invalid
	}
	data, err := s.callCheckedPeer(ctx, params.Name, params.Arguments)
	if errors.Is(err, ErrInvalidParams) {
		return nil, invalid
	}
	if err != nil {
		return makeToolErrorResult("ERR_PEER_UNAVAILABLE", errPeerUnavailable.Error()), nil
	}
	return mcpToolResult{Content: []mcpTextContent{{Type: "text", Text: string(data)}}}, nil
}

// CallPeer runs structured callbacks through the same binding checks, strict
// argument decoder and egress checks as tools/call.
func (s *Server) CallPeer(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if s == nil || s.peer == nil || ctx.Err() != nil || s.peer.Check(ctx) != nil {
		return nil, errPeerUnavailable
	}
	return s.callCheckedPeer(ctx, name, args)
}

// Raw provider errors never cross this boundary, including ledger I/O paths.
func (s *Server) callCheckedPeer(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if len(args) > MaxMCPFrameBytes || len(name) > MaxMCPFrameBytes-len(args) {
		return nil, ErrFrameTooLarge
	}
	if args == nil {
		args = json.RawMessage("{}")
	}
	out, err := s.invokePeer(ctx, name, args)
	if errors.Is(err, ErrInvalidParams) {
		return nil, ErrInvalidParams
	}
	if err != nil || out == nil || ctx.Err() != nil {
		return nil, errPeerUnavailable
	}
	return peerOutput(out)
}

func peerOutput(out any) (json.RawMessage, error) {
	wire, err := json.Marshal(out)
	if err != nil || len(wire) > MaxMCPFrameBytes {
		return nil, errPeerUnavailable
	}
	clean, err := redact.RedactFinalBytes(wire)
	if err != nil || len(clean) > MaxMCPFrameBytes || hasHostHomePath(clean) || redact.VerifyCleanFinalBytes(clean) != nil {
		return nil, errPeerUnavailable
	}
	return clean, nil
}

func (s *Server) invokePeer(ctx context.Context, name string, args []byte) (any, error) {
	switch name {
	case "peer_send":
		in, err := decodePeerSend(args)
		if err != nil {
			return nil, ErrInvalidParams
		}
		return s.peer.Send(ctx, in)
	case "peer_read":
		q, err := decodePeerRead(args)
		if err != nil {
			return nil, ErrInvalidParams
		}
		return s.peer.Read(ctx, q)
	case "peer_roster":
		if peerObject(args, &struct{}{}) != nil {
			return nil, ErrInvalidParams
		}
		return s.peer.Roster(ctx)
	default:
		return nil, ErrInvalidParams
	}
}

func decodePeerSend(args []byte) (protocol.PeerSend, error) {
	var in protocol.PeerSend
	if peerObject(args, &in, "to", "body", "kind", "summary", "in_reply_to", "data_class") != nil ||
		in.Validate() != nil || redact.VerifyCleanFinalBytes(args) != nil {
		return protocol.PeerSend{}, ErrInvalidParams
	}
	for _, field := range []string{in.Body, in.Summary, in.To, in.InReplyTo} {
		if redact.RedactCrashText(field) != field || redact.VerifyCleanMixedText([]byte(field)) != nil {
			return protocol.PeerSend{}, ErrInvalidParams
		}
	}
	return in, nil
}

func decodePeerRead(args []byte) (protocol.PeerRead, error) {
	var in struct {
		Since  *int `json:"since_seq"`
		Cursor *int `json:"cursor"`
	}
	if peerObject(args, &in, "since_seq", "cursor") != nil || in.Since != nil && in.Cursor != nil {
		return protocol.PeerRead{}, ErrInvalidParams
	}
	q := protocol.PeerRead{}
	if in.Since != nil {
		q.SinceSeq = *in.Since
	} else if in.Cursor != nil {
		q.SinceSeq = *in.Cursor
		q.UseCursor = true
	}
	if q.SinceSeq < 0 {
		return protocol.PeerRead{}, ErrInvalidParams
	}
	return q, nil
}
