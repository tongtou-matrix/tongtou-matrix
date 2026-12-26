package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	MaxMCPDiffPageBytes = 128 * 1024
	defaultDiffLimit    = 20
	maxDiffLimit        = 50
)

var (
	ErrSnapshotStale     = errors.New("ERR_SNAPSHOT_STALE")
	ErrDiffLimitExceeded = errors.New("ERR_DIFF_LIMIT_EXCEEDED")
	ErrLockTimeout       = errors.New("ERR_LOCK_TIMEOUT")
	ErrInvalidParams     = errors.New("ERR_INVALID_PARAMS")
)

// DiffQuery defines pagination parameters for tongtou_diff_page.
type DiffQuery struct {
	SnapshotID string `json:"snapshot_id"`
	Cursor     string `json:"cursor,omitempty"`
	Limit      int    `json:"limit,omitempty"`
}

// ToolProviders binds read-only callbacks to the MCP tools.
type ToolProviders struct {
	Status         func(ctx context.Context) (any, error)
	Seats          func(ctx context.Context) (any, error)
	Redact         func(ctx context.Context, text string) (any, error)
	Verify         func(ctx context.Context, path string) (any, error)
	Observe        func(ctx context.Context) (any, error)
	EvidenceList   func(ctx context.Context) (any, error)
	EvidenceVerify func(ctx context.Context, packID string) (any, error)
	DiffPage       func(ctx context.Context, q DiffQuery) (any, error)
}

type toolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type toolDescriptor struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema map[string]any  `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`
}

type mcpTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpToolResult struct {
	Content []mcpTextContent `json:"content"`
	IsError bool             `json:"isError"`
}

type mcpToolErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type evidenceVerifyArgs struct {
	PackID string `json:"pack_id"`
}

type redactArgs struct {
	Text string `json:"text"`
}

type verifyArgs struct {
	Path string `json:"path"`
}

type diffPageArgs struct {
	SnapshotID string `json:"snapshot_id"`
	Cursor     string `json:"cursor,omitempty"`
	Limit      *int   `json:"limit,omitempty"`
}

func (s *Server) toolDescriptors() []toolDescriptor {
	if s.peer == nil {
		return readOnlyToolDescriptors()
	}
	var tools []toolDescriptor
	for _, tool := range PeerTools() {
		readOnly := tool.Name != "peer_send"
		tools = append(tools, toolDescriptor{
			Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema,
			Annotations: toolAnnotations{ReadOnlyHint: readOnly, IdempotentHint: readOnly},
		})
	}
	return tools
}

func readOnlyToolDescriptors() []toolDescriptor {
	ro := toolAnnotations{ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false}
	emptySchema := map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}
	return []toolDescriptor{
		{Name: "tongtou_status", Description: "Return read-only Tongtou Matrix engine status summary.", InputSchema: emptySchema, Annotations: ro},
		{Name: "tongtou_seats", Description: "Discover local official CLI candidates without executing them.", InputSchema: emptySchema, Annotations: ro},
		{Name: "tongtou_redact", Description: "Redact supplied text locally without network access.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string", "maxLength": 65536}}, "required": []string{"text"}, "additionalProperties": false}, Annotations: ro},
		{Name: "tongtou_verify", Description: "Verify a local evidence pack by absolute path.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string", "minLength": 1}}, "required": []string{"path"}, "additionalProperties": false}, Annotations: ro},
		{Name: "tongtou_observe", Description: "Return a local read-only health and audit snapshot.", InputSchema: emptySchema, Annotations: ro},
		{Name: "tongtou_evidence_list", Description: "List available read-only evidence packs.", InputSchema: emptySchema, Annotations: ro},
		{
			Name:        "tongtou_evidence_verify",
			Description: "Verify integrity and seal of an evidence pack by pack_id.",
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"pack_id": map[string]any{"type": "string", "minLength": 1}},
				"required":             []string{"pack_id"},
				"additionalProperties": false,
			},
			Annotations: ro,
		},
		{
			Name:        "tongtou_diff_page",
			Description: "Fetch a bounded read-only diff page for a snapshot (limit 1..50, default 20).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"snapshot_id": map[string]any{"type": "string", "minLength": 1},
					"cursor":      map[string]any{"type": "string"},
					"limit":       map[string]any{"type": "integer", "minimum": 1, "maximum": maxDiffLimit, "default": defaultDiffLimit},
				},
				"required":             []string{"snapshot_id"},
				"additionalProperties": false,
			},
			Annotations: ro,
		},
	}
}

func dispatchToolCall(ctx context.Context, p ToolProviders, rawParams json.RawMessage) (any, *rpcError) {
	trimmed := bytes.TrimSpace(rawParams)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: params must be an object"}
	}
	var params toolCallParams
	if err := json.Unmarshal(trimmed, &params); err != nil || strings.TrimSpace(params.Name) == "" {
		return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: tool name is required"}
	}
	args := bytes.TrimSpace(params.Arguments)
	if len(args) > 0 && !bytes.Equal(args, nullRawID) && args[0] != '{' {
		return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: arguments must be an object"}
	}
	switch params.Name {
	case "tongtou_status":
		return callNoArgTool(ctx, "tongtou_status", args, p.Status)
	case "tongtou_seats":
		return callNoArgTool(ctx, "tongtou_seats", args, p.Seats)
	case "tongtou_observe":
		return callNoArgTool(ctx, "tongtou_observe", args, p.Observe)
	case "tongtou_redact":
		var in redactArgs
		if err := decodeStrictObject(args, &in); err != nil || len(in.Text) > 64*1024 {
			return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: invalid redact text"}
		}
		if p.Redact == nil {
			return makeToolErrorResult("ERR_TOOL_UNAVAILABLE", "tongtou_redact provider unavailable"), nil
		}
		val, err := p.Redact(ctx, in.Text)
		return buildToolOutcome(val, err, false)
	case "tongtou_verify":
		var in verifyArgs
		if err := decodeStrictObject(args, &in); err != nil || !filepath.IsAbs(in.Path) || filepath.Clean(in.Path) != in.Path || len(in.Path) > 4096 || hasControlChar(in.Path, false) {
			return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: invalid pack path"}
		}
		if p.Verify == nil {
			return makeToolErrorResult("ERR_TOOL_UNAVAILABLE", "tongtou_verify provider unavailable"), nil
		}
		val, err := p.Verify(ctx, in.Path)
		return buildToolOutcome(val, err, false)
	case "tongtou_evidence_list":
		return callNoArgTool(ctx, "tongtou_evidence_list", args, p.EvidenceList)
	case "tongtou_evidence_verify":
		var in evidenceVerifyArgs
		if err := decodeStrictObject(args, &in); err != nil || !isSafeIdentifier(in.PackID, true) {
			return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: invalid pack_id"}
		}
		if p.EvidenceVerify == nil {
			return makeToolErrorResult("ERR_TOOL_UNAVAILABLE", "tongtou_evidence_verify provider unavailable"), nil
		}
		val, err := p.EvidenceVerify(ctx, in.PackID)
		return buildToolOutcome(val, err, false)
	case "tongtou_diff_page":
		var in diffPageArgs
		if err := decodeStrictObject(args, &in); err != nil || !isSafeIdentifier(in.SnapshotID, false) || len(in.Cursor) > 512 || hasControlChar(in.Cursor, false) {
			return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: invalid diff query"}
		}
		limit := defaultDiffLimit
		if in.Limit != nil {
			limit = *in.Limit
		}
		if limit < 1 || limit > maxDiffLimit {
			return makeToolErrorResult(ErrDiffLimitExceeded.Error(), "diff page limit must be between 1 and 50"), nil
		}
		if p.DiffPage == nil {
			return makeToolErrorResult("ERR_TOOL_UNAVAILABLE", "tongtou_diff_page provider unavailable"), nil
		}
		val, err := p.DiffPage(ctx, DiffQuery{SnapshotID: in.SnapshotID, Cursor: in.Cursor, Limit: limit})
		return buildToolOutcome(val, err, true)
	default:
		return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: unknown tool"}
	}
}

func callNoArgTool(ctx context.Context, name string, args []byte, fn func(context.Context) (any, error)) (any, *rpcError) {
	if len(args) > 0 && !bytes.Equal(args, nullRawID) {
		var empty struct{}
		if err := decodeStrictObject(args, &empty); err != nil {
			return nil, &rpcError{Code: rpcErrInvalidParams, Message: "ERR_INVALID_PARAMS: unexpected arguments"}
		}
	}
	if fn == nil {
		return makeToolErrorResult("ERR_TOOL_UNAVAILABLE", name+" provider unavailable"), nil
	}
	val, err := fn(ctx)
	return buildToolOutcome(val, err, false)
}

func buildToolOutcome(val any, err error, enforceDiffCap bool) (any, *rpcError) {
	if err != nil {
		if errors.Is(err, ErrInvalidParams) {
			return nil, &rpcError{Code: rpcErrInvalidParams, Message: sanitizeErrorMessage(err.Error())}
		}
		return makeToolErrorResult(classifyToolErrorCode(err), err.Error()), nil
	}
	if val == nil {
		val = map[string]any{}
	}
	raw, merr := json.Marshal(val)
	if merr != nil {
		return makeToolErrorResult("ERR_TOOL_EXECUTION", "failed to encode tool output"), nil
	}
	if len(raw) > MaxMCPFrameBytes*4 {
		if enforceDiffCap {
			return makeToolErrorResult(ErrDiffLimitExceeded.Error(), "diff page exceeds 128 KiB limit"), nil
		}
		return nil, &rpcError{Code: rpcErrInternal, Message: "ERR_RESPONSE_BLOCKED: response exceeds frame limit"}
	}
	clean, rerr := redact.RedactFinalBytes(raw)
	if rerr != nil || hasHostHomePath(clean) {
		return nil, &rpcError{Code: rpcErrInternal, Message: "ERR_RESPONSE_BLOCKED: redaction check failed"}
	}
	if enforceDiffCap && len(clean) > MaxMCPDiffPageBytes {
		return makeToolErrorResult(ErrDiffLimitExceeded.Error(), "diff page exceeds 128 KiB limit"), nil
	}
	return mcpToolResult{Content: []mcpTextContent{{Type: "text", Text: string(clean)}}, IsError: false}, nil
}

func classifyToolErrorCode(err error) string {
	for _, sentinel := range []error{ErrSnapshotStale, ErrDiffLimitExceeded, ErrLockTimeout, ErrFrameTooLarge} {
		if errors.Is(err, sentinel) {
			return sentinel.Error()
		}
	}
	return "ERR_TOOL_EXECUTION"
}

func makeToolErrorResult(code, rawMsg string) mcpToolResult {
	msg := sanitizeErrorMessage(rawMsg)
	if msg == "" {
		msg = code
	}
	encoded, err := json.Marshal(mcpToolErrorPayload{Code: code, Message: msg})
	if err != nil {
		encoded = []byte(`{"code":"ERR_TOOL_EXECUTION","message":"tool execution failed"}`)
	}
	return mcpToolResult{Content: []mcpTextContent{{Type: "text", Text: string(encoded)}}, IsError: true}
}

func sanitizeErrorMessage(msg string) string {
	clean := strings.TrimSpace(stripHostHomePaths(redact.RedactCrashText(msg)))
	if len(clean) > 512 {
		clean = truncateIPCUTF8Bytes(clean, 512)
	}
	if verified, err := redact.RedactPlainText(clean); err == nil {
		return verified
	}
	return "operation failed"
}

func truncateIPCUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, width := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && width == 1 {
			i++
			continue
		}
		if b.Len()+width > maxBytes {
			break
		}
		b.WriteRune(r)
		i += width
	}
	return b.String()
}

func decodeStrictObject(raw []byte, dst any) error {
	if len(raw) == 0 || bytes.Equal(raw, nullRawID) {
		return ErrInvalidParams
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrInvalidParams
	}
	return nil
}

func isSafeIdentifier(id string, disallowSpace bool) bool {
	if strings.TrimSpace(id) == "" || id == "." || len(id) > 128 {
		return false
	}
	return !strings.Contains(id, "..") && !strings.ContainsAny(id, "/\\\x00") && !hasControlChar(id, disallowSpace)
}

func hasControlChar(s string, disallowSpace bool) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (disallowSpace && r == ' ') {
			return true
		}
	}
	return false
}
