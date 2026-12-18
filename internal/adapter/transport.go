package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	maxTransportJSONBytes = 2 << 20
	maxErrorSnippetBytes  = 512
	maxToolCallsPerMsg    = 16
	maxToolArgBytes       = 64 << 10
)

// ChatMessage is a protocol-agnostic conversation message.
type ChatMessage struct {
	Role             string     `json:"role"`
	Content          string     `json:"content,omitempty"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
}

// ToolCall represents a completed function tool call from the model.
type ToolCall struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolDef describes a callable function tool exposed to the model.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// ChatUsage captures token counts reported by a provider.
type ChatUsage struct {
	InputTokens         int
	OutputTokens        int
	CachedTokens        int
	CacheCreationTokens int
}

// ChatRequest configures a single streaming or non-streaming model invocation.
type ChatRequest struct {
	Provider          ProviderSpec
	APIKey            string
	Model             string
	System            string
	Messages          []ChatMessage
	Tools             []ToolDef
	ReasoningEffort   string
	MaxTokens         int
	IncludeUsage      bool
	OnResponseHeaders func(http.Header)
}

// ToolCallDelta is an incremental tool-call chunk emitted during streaming.
type ToolCallDelta struct {
	Index          int
	ID             string
	Type           string
	Name           string
	ArgumentsDelta string
}

// StreamEvent is the unified streaming event emitted by all protocol drivers.
type StreamEvent struct {
	TextDelta      string
	ReasoningDelta string
	ToolCallDelta  *ToolCallDelta
	Usage          *ChatUsage
	FinishReason   string
}

// ChatResponse is the aggregated output of a non-streaming Complete call.
type ChatResponse struct {
	Text         string
	Reasoning    string
	ToolCalls    []ToolCall
	Usage        *ChatUsage
	FinishReason string
}

// TransportStatusError wraps a non-2xx HTTP status with a redacted response snippet.
type TransportStatusError struct {
	Provider   string
	StatusCode int
	Body       string
	RetryAfter time.Duration
}

func (e TransportStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("%s HTTP %d: %s", e.Provider, e.StatusCode, e.Body)
	}
	return fmt.Sprintf("%s HTTP %d", e.Provider, e.StatusCode)
}

func (e TransportStatusError) Unwrap() error {
	return ProviderStatusError{StatusCode: e.StatusCode, RetryAfter: e.RetryAfter}
}

// ChatTransport abstracts streaming, completion, and model discovery across HTTP protocols.
type ChatTransport interface {
	Stream(ctx context.Context, req ChatRequest, onEvent func(StreamEvent) error) error
	Complete(ctx context.Context, req ChatRequest) (ChatResponse, error)
	ListModels(ctx context.Context, spec ProviderSpec, apiKey string) ([]ModelSpec, error)
}

type providerCaps struct {
	noStreamUsage bool
	noTools       bool
}

var (
	sharedCapMu sync.RWMutex
	sharedCaps  = map[string]providerCaps{}
)

func capKey(providerID, model string) string {
	return providerID + "\x00" + model
}

func getProviderCaps(providerID, model string) providerCaps {
	sharedCapMu.RLock()
	defer sharedCapMu.RUnlock()
	return sharedCaps[capKey(providerID, model)]
}

func markProviderNoStreamUsage(providerID, model string) {
	sharedCapMu.Lock()
	defer sharedCapMu.Unlock()
	k := capKey(providerID, model)
	c := sharedCaps[k]
	c.noStreamUsage = true
	sharedCaps[k] = c
}

func markProviderNoTools(providerID, model string) {
	sharedCapMu.Lock()
	defer sharedCapMu.Unlock()
	k := capKey(providerID, model)
	c := sharedCaps[k]
	c.noTools = true
	sharedCaps[k] = c
}

// NewChatTransport creates a protocol driver for the given protocol identifier.
// If baseClient is non-nil, its TLS RootCAs (e.g. from httptest.NewTLSServer) are preserved
// inside the hardened client.
func NewChatTransport(protocol string, baseClient *http.Client) (ChatTransport, error) {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "", ProtocolOpenAIChat:
		return &openAIChatTransport{baseClient: baseClient}, nil
	case ProtocolAnthropicMessages:
		return &anthropicTransport{baseClient: baseClient}, nil
	case ProtocolOpenAIResponses:
		return &openAIResponsesTransport{baseClient: baseClient}, nil
	default:
		return nil, fmt.Errorf("unsupported transport protocol %q", protocol)
	}
}

func applyAuthAndHeaders(httpReq *http.Request, spec ProviderSpec, apiKey string) {
	for k, v := range spec.ExtraHeaders {
		lk := strings.ToLower(strings.TrimSpace(k))
		if forbiddenExtraHeaders[lk] {
			continue
		}
		httpReq.Header.Set(k, v)
	}
	if apiKey == "" {
		return
	}
	switch spec.Auth {
	case AuthModeXAPIKey:
		httpReq.Header.Set("x-api-key", apiKey)
	case AuthModeHeader:
		if spec.AuthHeaderName != "" {
			httpReq.Header.Set(spec.AuthHeaderName, apiKey)
		}
	case AuthModeNone:
	default:
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
}

func parseRetryAfter(h http.Header) time.Duration {
	if seconds, err := strconv.ParseInt(strings.TrimSpace(h.Get("Retry-After")), 10, 64); err == nil && seconds > 0 {
		if seconds > 60 {
			seconds = 60
		}
		return time.Duration(seconds) * time.Second
	}
	return 0
}

func readErrorSnippet(body io.Reader) string {
	if body == nil {
		return ""
	}
	raw, _ := io.ReadAll(io.LimitReader(body, maxErrorSnippetBytes))
	return truncateUTF8Bytes(strings.TrimSpace(redact.RedactCrashText(string(raw))), 200)
}

func newTransportStatusError(provider string, resp *http.Response) error {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return ErrRedirectForbidden
	}
	return TransportStatusError{
		Provider:   provider,
		StatusCode: resp.StatusCode,
		Body:       readErrorSnippet(resp.Body),
		RetryAfter: parseRetryAfter(resp.Header),
	}
}

func looksLikeUnsupportedStreamOptionsError(err error) bool {
	var se TransportStatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusBadRequest {
		return false
	}
	lower := strings.ToLower(se.Body)
	for _, kw := range []string{"stream_options", "include_usage"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func looksLikeUnsupportedToolsError(err error) bool {
	var se TransportStatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusBadRequest {
		return false
	}
	lower := strings.ToLower(se.Body)
	for _, kw := range []string{"tool", "function", "schema", "unrecognized", "unsupported", "unknown field"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func doTransportRequest(ctx context.Context, baseClient *http.Client, spec ProviderSpec, method, endpoint string, body io.Reader, apiKey, accept string) (*http.Response, error) {
	spec = NormalizeProviderSpec(spec)
	if err := ValidateProviderSpec(spec); err != nil {
		return nil, err
	}
	client, err := NewProviderHTTPClient(spec, 0, baseClient)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if accept != "" {
		httpReq.Header.Set("Accept", accept)
	}
	applyAuthAndHeaders(httpReq, spec, apiKey)
	resp, err := client.Do(httpReq)
	if err != nil {
		if spec.Trust == TrustCustomLocal {
			return nil, fmt.Errorf("cannot connect to local provider %s (%s): %w", spec.ID, spec.BaseURL, err)
		}
		return nil, fmt.Errorf("request to %s failed: %w", spec.ID, err)
	}
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("invalid response from %s", spec.ID)
	}
	return resp, nil
}

func listModelsOpenAICompat(ctx context.Context, baseClient *http.Client, spec ProviderSpec, apiKey string) ([]ModelSpec, error) {
	spec = NormalizeProviderSpec(spec)
	endpoint := strings.TrimRight(spec.BaseURL, "/") + spec.ModelsPath
	resp, err := doTransportRequest(ctx, baseClient, spec, http.MethodGet, endpoint, nil, apiKey, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newTransportStatusError(spec.ID, resp)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTransportJSONBytes+1))
	if err != nil || len(raw) > maxTransportJSONBytes {
		return nil, fmt.Errorf("%s models response exceeds limit", spec.ID)
	}
	var parsed struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
			Name        string `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("%s returned malformed models JSON", spec.ID)
	}
	out := make([]ModelSpec, 0, min(len(parsed.Data), maxModelsList))
	seen := make(map[string]bool, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || len(id) > 128 || strings.ContainsAny(id, "\r\n") || seen[id] {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(item.DisplayName)
		if label == "" {
			label = strings.TrimSpace(item.Name)
		}
		if label == "" {
			label = id
		}
		out = append(out, ModelSpec{ID: id, Label: label})
		if len(out) >= maxModelsList {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
