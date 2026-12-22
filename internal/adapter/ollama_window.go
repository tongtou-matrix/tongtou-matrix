package adapter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	OllamaOutputReserve = 1024
	OllamaUnknown       = "OLLAMA_CONTEXT_UNKNOWN"
	OllamaOver          = "OLLAMA_CONTEXT_OVER_LIMIT"
	OllamaRemote        = "OLLAMA_LOCAL_REQUIRED"
	OllamaInvalid       = "OLLAMA_INVALID_PAYLOAD"
	OllamaChanged       = "OLLAMA_WINDOW_CHANGED"
	OllamaDeclined      = "OLLAMA_CONFIRMATION_REQUIRED"
)

// Only a positive Window is a measured sample. Clue4K is diagnostic only.
type OllamaWindow struct {
	Window int64  `json:"window"`
	Clue4K bool   `json:"clue_4k"`
	Reason string `json:"reason,omitempty"`
	Digest string `json:"-"`
}

type WindowBudget struct {
	OllamaWindow
	CountMode     string   `json:"count_mode"`
	InputEstimate int64    `json:"input_estimate"`
	ToolEstimate  int64    `json:"tool_estimate"`
	OutputReserve int64    `json:"output_reserve"`
	Margin        int64    `json:"margin"`
	Total         int64    `json:"total"`
	Code          string   `json:"code,omitempty"`
	PayloadSHA256 [32]byte `json:"-"`
}

type OllamaError struct{ Budget WindowBudget }

func (e *OllamaError) Error() string {
	b := e.Budget
	return fmt.Sprintf("%s. Check the loaded local model and window with ollama ps, then review the input or reload with a larger context. %s", b.Code, b.Warning())
}

func (b WindowBudget) Warning() string {
	window := "unknown"
	if b.Window > 0 {
		window = fmt.Sprint(b.Window)
	} else if b.Clue4K {
		window = "unknown (4096 clue only)"
	}
	return fmt.Sprintf("Ollama may truncate input. Window %s, estimated %d tokens (input %d + tools %d + output %d + margin %d, byte estimate).",
		window, b.Total, b.InputEstimate, b.ToolEstimate, b.OutputReserve, b.Margin)
}

func ollamaName(model string) string {
	if !strings.Contains(model[strings.LastIndex(model, "/")+1:], ":") {
		return model + ":latest"
	}
	return model
}

type loadedModel struct {
	Model       string     `json:"model"`
	Name        string     `json:"name"`
	Digest      string     `json:"digest"`
	Expires     *time.Time `json:"expires_at"`
	RemoteHost  string     `json:"remote_host"`
	RemoteModel string     `json:"remote_model"`
	Context     *int64     `json:"context_length"`
}

func loadedWindow(raw []byte, model string, ram uint64, now time.Time) OllamaWindow {
	bad := OllamaWindow{Reason: "invalid_response"}
	var ps struct {
		Models []loadedModel `json:"models"`
	}
	if !utf8.Valid(raw) || redact.ValidateJSONStructure(raw) != nil || json.Unmarshal(raw, &ps) != nil || ps.Models == nil {
		return bad
	}
	var match *loadedModel
	want := ollamaName(model)
	for i := range ps.Models {
		m := &ps.Models[i]
		if ollamaName(m.Model) != want && ollamaName(m.Name) != want {
			continue
		}
		if m.RemoteHost != "" || m.RemoteModel != "" {
			return OllamaWindow{Reason: "remote_model"}
		}
		if match != nil || m.Name != "" && m.Model != "" && ollamaName(m.Name) != ollamaName(m.Model) {
			return OllamaWindow{Reason: "ambiguous_model"}
		}
		match = m
	}
	if match == nil {
		return OllamaWindow{Reason: "model_not_loaded"}
	}
	if match.Expires != nil && !now.Before(*match.Expires) {
		return OllamaWindow{Reason: "expired"}
	}
	if strings.TrimSpace(match.Digest) == "" {
		return OllamaWindow{Reason: "digest_missing", Clue4K: ram > 0 && ram < 24<<30}
	}
	digest, err := hex.DecodeString(strings.TrimPrefix(match.Digest, "sha256:"))
	if err != nil || len(digest) != sha256.Size {
		return bad
	}
	if match.Context == nil {
		return OllamaWindow{Reason: "context_missing", Clue4K: ram > 0 && ram < 24<<30, Digest: match.Digest}
	}
	if *match.Context <= 0 || *match.Context > 1<<31-1 {
		return bad
	}
	return OllamaWindow{Window: *match.Context, Digest: match.Digest}
}

// The client is the same origin-pinned NewHardenedGatewayClient used for
// inference. Never warm a model, copy credentials, or send a request body.
func probeOllama(ctx context.Context, client HTTPDoer, model string) OllamaWindow {
	failed := OllamaWindow{Reason: "probe_failed"}
	p, _ := LookupOpenAICompatPreset("ollama")
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(p.BaseURL, "/v1")+"/api/ps", nil)
	if err != nil || ctx.Err() != nil || client == nil {
		return failed
	}
	resp, err := client.Do(req)
	if err != nil || resp == nil || resp.Body == nil {
		return failed
	}
	defer resp.Body.Close()
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || media != "application/json" {
		return failed
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit || ctx.Err() != nil {
		return failed
	}
	return loadedWindow(raw, model, physicalMemory(), time.Now())
}

// RawMessage also preserves the bytes of null and [], neither of which
// represents a tool call. Keep the original bytes for budget accounting.
func hasToolCalls(raw json.RawMessage) bool {
	var calls []map[string]json.RawMessage
	if json.Unmarshal(raw, &calls) != nil || len(calls) == 0 {
		return false
	}
	for _, call := range calls {
		if call == nil {
			return false
		}
	}
	return true
}

// Use disjoint slices of the final UTF-8 JSON. One byte counts as one
// estimated token, not a tokenizer measurement or proof of completeness.
func wireBudget(model string, raw []byte) (WindowBudget, bool) {
	var wire struct {
		Model    string            `json:"model"`
		Messages []json.RawMessage `json:"messages"`
		Tools    json.RawMessage   `json:"tools"`
		Choice   json.RawMessage   `json:"tool_choice"`
		Max      int64             `json:"max_tokens"`
	}
	if model == "" || len(raw) > 1<<30 || !utf8.Valid(raw) || redact.ValidateJSONStructure(raw) != nil ||
		json.Unmarshal(raw, &wire) != nil || wire.Model != model || len(wire.Messages) == 0 || wire.Max != OllamaOutputReserve {
		return WindowBudget{}, false
	}
	tools := len(wire.Tools) + len(wire.Choice)
	for _, msg := range wire.Messages {
		var m struct {
			Role    string          `json:"role"`
			Content *string         `json:"content"`
			Calls   json.RawMessage `json:"tool_calls"`
		}
		if json.Unmarshal(msg, &m) != nil || m.Content == nil && (m.Role != "assistant" || !hasToolCalls(m.Calls)) {
			return WindowBudget{}, false
		}
		switch m.Role {
		case "tool":
			tools += len(msg)
		case "assistant", "system", "user":
			tools += len(m.Calls)
		default:
			return WindowBudget{}, false
		}
	}
	margin := 256 + 16*int64(len(wire.Messages))
	return WindowBudget{CountMode: "byte_estimate", InputEstimate: int64(len(raw) - tools), ToolEstimate: int64(tools),
		OutputReserve: wire.Max, Margin: margin, Total: int64(len(raw)) + wire.Max + margin, PayloadSHA256: sha256.Sum256(raw)}, true
}

// CheckOllamaRound defaults to non-interactive. Only a live, per-round
// callback can acknowledge estimation risk. A changed sample invalidates it.
type OllamaConfirm func(context.Context, WindowBudget) bool

func CheckOllamaRound(ctx context.Context, client HTTPDoer, model string, raw []byte, confirm OllamaConfirm) (WindowBudget, error) {
	b, valid := wireBudget(model, raw)
	if !valid {
		b.Code, b.Reason = OllamaInvalid, "invalid_payload"
		return b, &OllamaError{b}
	}
	lower := strings.ToLower(model)
	if strings.HasSuffix(lower, ":cloud") || strings.HasSuffix(lower, "-cloud") || strings.HasSuffix(lower, "@cloud") {
		b.Code, b.Reason = OllamaRemote, "remote_model"
		return b, &OllamaError{b}
	}
	b.OllamaWindow = probeOllama(ctx, client, model)
	switch {
	case b.Reason == "remote_model":
		b.Code = OllamaRemote
		return b, &OllamaError{b}
	case b.Window == 0:
		b.Code = OllamaUnknown
	case b.Total > b.Window:
		b.Code = OllamaOver
	}
	if ctx.Err() != nil {
		return b, ctx.Err()
	}
	if b.Code == "" {
		return b, nil
	}
	if confirm == nil {
		return b, &OllamaError{b}
	}
	return confirmRound(ctx, client, model, raw, b, confirm)
}

func confirmRound(ctx context.Context, client HTTPDoer, model string, raw []byte, b WindowBudget, confirm OllamaConfirm) (WindowBudget, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if !confirm(ctx, b) {
		b.Code = OllamaDeclined
		return b, &OllamaError{b}
	}
	sample := probeOllama(ctx, client, model)
	if ctx.Err() != nil || sample != b.OllamaWindow || b.PayloadSHA256 != sha256.Sum256(raw) {
		b.Code = OllamaChanged
		return b, &OllamaError{b}
	}
	return b, nil
}
