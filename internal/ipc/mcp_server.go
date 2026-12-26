// Package ipc implements Tongtou Matrix's local transports and stdio MCP servers.
package ipc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	MaxMCPFrameBytes          = 256 * 1024
	DefaultMCPProtocolVersion = "2025-03-26"

	mcpServerName        = "tongtou-mcp"
	mcpServerVersion     = brand.DefaultEngineVersion
	rpcErrParseError     = -32700
	rpcErrInvalidRequest = -32600
	rpcErrMethodNotFound = -32601
	rpcErrInvalidParams  = -32602
	rpcErrInternal       = -32603
)

var SupportedMCPProtocolVersions = []string{"2025-03-26", "2025-06-18", "2024-11-05"}

var ErrFrameTooLarge = errors.New("ERR_FRAME_TOO_LARGE")

var (
	hostUnixHomeRe = regexp.MustCompile(`(?i)/(?:Users|home)/[^\s"',;)}\]]+`)
	hostWinHomeRe  = regexp.MustCompile(`(?i)[A-Z]:\\\\?Users\\\\?[^\s"',;)}\]]+`)
	nullRawID      = json.RawMessage("null")
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type initParams struct {
	ProtocolVersion string `json:"protocolVersion"`
}

// Server serves either the default read-only tools or one bound peer transport.
type Server struct {
	providers ToolProviders
	peer      PeerProvider
	version   string
}

// NewServer constructs a read-only MCP server bound to the provided callbacks.
func NewServer(providers ToolProviders) (*Server, error) {
	return &Server{providers: providers, version: mcpServerVersion}, nil
}

// SetVersion overrides the serverInfo version advertised during MCP initialize.
func (s *Server) SetVersion(v string) {
	if strings.TrimSpace(v) != "" {
		s.version = strings.TrimSpace(v)
	}
}

// HandleLine processes one JSON-RPC 2.0 line and returns a single redacted JSON frame.
func (s *Server) HandleLine(ctx context.Context, line []byte) ([]byte, bool) {
	frame := trimLineEnding(line)
	if len(frame) > MaxMCPFrameBytes {
		return s.finalizeError(nullRawID, rpcErrInvalidRequest, "ERR_FRAME_TOO_LARGE: request exceeds 256 KiB limit"), true
	}
	trimmed := bytes.TrimSpace(frame)
	if len(trimmed) == 0 {
		return nil, false
	}
	if !json.Valid(trimmed) {
		return s.finalizeError(nullRawID, rpcErrParseError, "parse error: invalid JSON"), true
	}
	if trimmed[0] != '{' {
		return s.finalizeError(nullRawID, rpcErrInvalidRequest, "invalid request: expected JSON object"), true
	}

	var req rpcRequest
	if err := s.decodeRequest(trimmed, &req); err != nil {
		return s.finalizeError(nullRawID, rpcErrInvalidRequest, "invalid request object"), true
	}
	id, hasID, validID := normalizeID(req.ID)
	if !validID {
		return s.finalizeError(nullRawID, rpcErrInvalidRequest, "invalid request id"), true
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		return s.finalizeError(id, rpcErrInvalidRequest, "invalid request: jsonrpc 2.0 and method required"), true
	}
	if req.Method == "notifications/initialized" || (strings.HasPrefix(req.Method, "notifications/") && !hasID) {
		return nil, false
	}
	if s.peer != nil && s.checkPeerRequest(ctx, id) != nil {
		return s.finalizeError(nullRawID, rpcErrInvalidRequest, "invalid peer request or binding"), true
	}

	var result any
	var rpcErr *rpcError
	switch req.Method {
	case "initialize":
		result, rpcErr = s.handleInitialize(req.Params)
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = map[string]any{"tools": s.toolDescriptors()}
	case "tools/call":
		if s.peer != nil {
			result, rpcErr = s.dispatchPeer(ctx, req.Params)
		} else {
			result, rpcErr = dispatchToolCall(ctx, s.providers, req.Params)
		}
	default:
		rpcErr = &rpcError{Code: rpcErrMethodNotFound, Message: "method not found"}
	}
	if rpcErr != nil {
		return s.finalizeError(id, rpcErr.Code, rpcErr.Message), true
	}
	return s.finalizeFrame(id, rpcResponse{JSONRPC: "2.0", ID: id, Result: result}), true
}

type readLineResult struct {
	line     []byte
	tooLarge bool
	eof      bool
	err      error
}

// Serve reads NDJSON frames from r with a strict 256 KiB pre-framing bound and writes replies to w.
// It unblocks promptly when ctx is canceled (e.g. SIGINT/SIGTERM) even if r is open and idle.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	br := bufio.NewReaderSize(r, 64*1024)
	lines := make(chan readLineResult, 1)
	go func() {
		defer close(lines)
		for {
			line, tooLarge, eof, err := readBoundedLine(br, MaxMCPFrameBytes)
			select {
			case lines <- readLineResult{line: line, tooLarge: tooLarge, eof: eof, err: err}:
			case <-ctx.Done():
				return
			}
			if eof || err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case res, ok := <-lines:
			if !ok {
				return nil
			}
			if res.err != nil {
				return res.err
			}
			if res.tooLarge {
				resp := s.finalizeError(nullRawID, rpcErrInvalidRequest, "ERR_FRAME_TOO_LARGE: request exceeds 256 KiB limit")
				if werr := writeFrame(w, resp); werr != nil {
					return werr
				}
			} else if len(res.line) > 0 {
				if resp, ok := s.HandleLine(ctx, res.line); ok {
					if werr := writeFrame(w, resp); werr != nil {
						return werr
					}
				}
			}
			if res.eof {
				return nil
			}
		}
	}
}

func readBoundedLine(br *bufio.Reader, maxBytes int) ([]byte, bool, bool, error) {
	var buf []byte
	tooLarge := false
	for {
		frag, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if !tooLarge {
				if len(buf)+len(frag) > maxBytes+2 {
					tooLarge, buf = true, nil
				} else {
					buf = append(buf, frag...)
				}
			}
			continue
		}
		eof := errors.Is(err, io.EOF)
		if err != nil && !eof {
			return nil, false, false, err
		}
		if tooLarge || len(buf)+len(frag) > maxBytes+2 {
			return nil, true, eof, nil
		}
		trimmed := trimLineEnding(append(buf, frag...))
		if len(trimmed) > maxBytes {
			return nil, true, eof, nil
		}
		return trimmed, false, eof, nil
	}
}

func (s *Server) handleInitialize(rawParams json.RawMessage) (any, *rpcError) {
	negotiated := DefaultMCPProtocolVersion
	trimmed := bytes.TrimSpace(rawParams)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, nullRawID) {
		if trimmed[0] != '{' {
			return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: initialize params must be an object"}
		}
		var params initParams
		if err := json.Unmarshal(trimmed, &params); err != nil {
			return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: invalid initialize params"}
		}
		if slices.Contains(SupportedMCPProtocolVersions, params.ProtocolVersion) {
			negotiated = params.ProtocolVersion
		}
	}
	ver := s.version
	if ver == "" {
		ver = mcpServerVersion
	}
	return map[string]any{
		"protocolVersion": negotiated,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": mcpServerName, "version": ver},
	}, nil
}

func normalizeID(raw json.RawMessage) (json.RawMessage, bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nullRawID, false, true
	}
	switch trimmed[0] {
	case '"', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return trimmed, true, true
	case 'n':
		if bytes.Equal(trimmed, nullRawID) {
			return nullRawID, true, true
		}
	}
	return nullRawID, true, false
}

func (s *Server) finalizeError(id json.RawMessage, code int, msg string) []byte {
	cleanMsg := sanitizeErrorMessage(msg)
	if cleanMsg == "" {
		cleanMsg = "request failed"
	}
	return s.finalizeFrame(id, rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: cleanMsg}})
}

func (s *Server) finalizeFrame(id json.RawMessage, resp rpcResponse) []byte {
	if len(resp.ID) == 0 {
		resp.ID = nullRawID
	}
	raw, err := json.Marshal(resp)
	if err != nil || len(raw) > MaxMCPFrameBytes*4 {
		return safeInternalErrorFrame(id)
	}
	clean, err := redact.RedactFinalBytes(raw)
	if err != nil || len(clean) > MaxMCPFrameBytes || hasHostHomePath(clean) {
		return safeInternalErrorFrame(id)
	}
	if err := redact.VerifyCleanFinalBytes(clean); err != nil {
		return safeInternalErrorFrame(id)
	}
	return clean
}

func safeInternalErrorFrame(id json.RawMessage) []byte {
	safeID := nullRawID
	if len(id) > 0 && len(id) <= 128 && !hasHostHomePath(id) && redact.VerifyCleanFinalBytes(id) == nil {
		safeID = id
	}
	out, err := json.Marshal(rpcResponse{
		JSONRPC: "2.0",
		ID:      safeID,
		Error:   &rpcError{Code: rpcErrInternal, Message: "ERR_RESPONSE_BLOCKED: response violated size or redaction policy"},
	})
	if err != nil || len(out) > MaxMCPFrameBytes || redact.VerifyCleanFinalBytes(out) != nil {
		return []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"ERR_RESPONSE_BLOCKED"}}`)
	}
	return out
}

func trimLineEnding(b []byte) []byte {
	return bytes.TrimSuffix(bytes.TrimSuffix(b, []byte("\n")), []byte("\r"))
}

func writeFrame(w io.Writer, frame []byte) error {
	out := make([]byte, len(frame)+1)
	copy(out, frame)
	out[len(frame)] = '\n'
	_, err := w.Write(out)
	return err
}

func stripHostHomePaths(s string) string {
	return hostWinHomeRe.ReplaceAllString(hostUnixHomeRe.ReplaceAllString(s, "[PATH]"), "[PATH]")
}

func hasHostHomePath(b []byte) bool {
	return hostUnixHomeRe.Match(b) || hostWinHomeRe.Match(b)
}
