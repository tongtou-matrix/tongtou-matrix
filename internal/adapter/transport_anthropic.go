package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

type anthropicTransport struct {
	baseClient *http.Client
}

func anthropicEndpoint(baseURL, suffix string) string {
	base := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(base, "/v1") && strings.HasPrefix(suffix, "/v1/") {
		return base + strings.TrimPrefix(suffix, "/v1")
	}
	return base + suffix
}

func (t *anthropicTransport) withVersionSpec(spec ProviderSpec) ProviderSpec {
	out := NormalizeProviderSpec(spec)
	if out.ExtraHeaders == nil {
		out.ExtraHeaders = map[string]string{}
	}
	ver := out.APIVersion
	if ver == "" {
		ver = "2023-06-01"
	}
	out.ExtraHeaders["anthropic-version"] = ver
	return out
}

func (t *anthropicTransport) buildPayload(req ChatRequest, spec ProviderSpec, stream bool) ([]byte, error) {
	var sysParts []string
	if strings.TrimSpace(req.System) != "" {
		sysParts = append(sysParts, req.System)
	}
	msgs := make([]map[string]any, 0, len(req.Messages))
	var pendingToolResults []map[string]any
	flushToolResults := func() {
		if len(pendingToolResults) == 0 {
			return
		}
		msgs = append(msgs, map[string]any{"role": "user", "content": pendingToolResults})
		pendingToolResults = nil
	}
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				sysParts = append(sysParts, m.Content)
			}
		case "tool":
			pendingToolResults = append(pendingToolResults, map[string]any{
				"type":        "tool_result",
				"tool_use_id": m.ToolCallID,
				"content":     m.Content,
			})
		case "assistant":
			flushToolResults()
			if len(m.ToolCalls) == 0 {
				msgs = append(msgs, map[string]any{"role": "assistant", "content": m.Content})
				continue
			}
			blocks := make([]map[string]any, 0, len(m.ToolCalls)+1)
			if m.Content != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				var input any = map[string]any{}
				if strings.TrimSpace(tc.Arguments) != "" {
					if json.Unmarshal([]byte(tc.Arguments), &input) != nil {
						input = map[string]any{"raw": tc.Arguments}
					}
				}
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Name,
					"input": input,
				})
			}
			msgs = append(msgs, map[string]any{"role": "assistant", "content": blocks})
		default:
			flushToolResults()
			msgs = append(msgs, map[string]any{"role": "user", "content": m.Content})
		}
	}
	flushToolResults()

	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = spec.MaxTokens
	}
	if maxTok <= 0 {
		maxTok = 4096
	}
	reqMap := map[string]any{
		"model":      req.Model,
		"max_tokens": maxTok,
		"messages":   msgs,
		"stream":     stream,
	}
	if len(sysParts) > 0 {
		reqMap["system"] = strings.Join(sysParts, "\n\n")
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, td := range req.Tools {
			schema := td.Parameters
			if schema == nil {
				schema = map[string]any{"type": "object"}
			}
			tools[i] = map[string]any{
				"name":         td.Name,
				"description":  td.Description,
				"input_schema": schema,
			}
		}
		reqMap["tools"] = tools
	}
	return json.Marshal(reqMap)
}

func (t *anthropicTransport) Stream(ctx context.Context, req ChatRequest, onEvent func(StreamEvent) error) error {
	spec := t.withVersionSpec(req.Provider)
	payload, err := t.buildPayload(req, spec, true)
	if err != nil {
		return err
	}
	endpoint := anthropicEndpoint(spec.BaseURL, "/v1/messages")
	resp, err := doTransportRequest(ctx, t.baseClient, spec, http.MethodPost, endpoint, bytes.NewReader(payload), req.APIKey, "text/event-stream")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return newTransportStatusError(spec.ID, resp)
	}
	if req.OnResponseHeaders != nil {
		req.OnResponseHeaders(resp.Header)
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		r, err := decodeAnthropicTransportJSON(resp.Body, spec.ID)
		if err != nil {
			return err
		}
		return emitChatResponseEvents(r, onEvent)
	}
	return parseAnthropicSSE(resp.Body, spec.ID, onEvent)
}

func (t *anthropicTransport) Complete(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	spec := t.withVersionSpec(req.Provider)
	payload, err := t.buildPayload(req, spec, false)
	if err != nil {
		return ChatResponse{}, err
	}
	endpoint := anthropicEndpoint(spec.BaseURL, "/v1/messages")
	resp, err := doTransportRequest(ctx, t.baseClient, spec, http.MethodPost, endpoint, bytes.NewReader(payload), req.APIKey, "application/json")
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ChatResponse{}, newTransportStatusError(spec.ID, resp)
	}
	if req.OnResponseHeaders != nil {
		req.OnResponseHeaders(resp.Header)
	}
	return decodeAnthropicTransportJSON(resp.Body, spec.ID)
}

func (t *anthropicTransport) ListModels(ctx context.Context, spec ProviderSpec, apiKey string) ([]ModelSpec, error) {
	s := t.withVersionSpec(spec)
	if s.ModelsPath == "" || s.ModelsPath == "/models" {
		if !strings.HasSuffix(strings.TrimRight(s.BaseURL, "/"), "/v1") {
			s.ModelsPath = "/v1/models"
		}
	}
	return listModelsOpenAICompat(ctx, t.baseClient, s, apiKey)
}

func decodeAnthropicTransportJSON(body io.Reader, providerName string) (ChatResponse, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxTransportJSONBytes+1))
	if err != nil || len(raw) > maxTransportJSONBytes {
		return ChatResponse{}, fmt.Errorf("%s response exceeds limit", providerName)
	}
	var parsed struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Input    json.RawMessage `json:"input"`
		} `json:"content"`
		Usage *struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return ChatResponse{}, fmt.Errorf("%s returned malformed JSON response", providerName)
	}
	var out ChatResponse
	var textBuf, thinkBuf strings.Builder
	for _, b := range parsed.Content {
		switch b.Type {
		case "text":
			textBuf.WriteString(b.Text)
		case "thinking":
			thinkBuf.WriteString(b.Thinking)
		case "tool_use":
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID: b.ID, Type: "function", Name: b.Name, Arguments: string(b.Input),
			})
		}
	}
	out.Text = textBuf.String()
	out.Reasoning = thinkBuf.String()
	out.FinishReason = mapAnthropicStopReason(parsed.StopReason)
	if parsed.Usage != nil {
		out.Usage = &ChatUsage{
			InputTokens:         parsed.Usage.InputTokens,
			OutputTokens:        parsed.Usage.OutputTokens,
			CachedTokens:        parsed.Usage.CacheReadInputTokens,
			CacheCreationTokens: parsed.Usage.CacheCreationInputTokens,
		}
	}
	if out.Text == "" && out.Reasoning == "" && len(out.ToolCalls) == 0 {
		return ChatResponse{}, errors.New("empty provider response")
	}
	return out, nil
}

func mapAnthropicStopReason(sr string) string {
	switch strings.ToLower(strings.TrimSpace(sr)) {
	case "end_turn", "stop_sequence":
		return "end_turn"
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	default:
		return sr
	}
}

func parseAnthropicSSE(body io.Reader, providerName string, onEvent func(StreamEvent) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	var eventType string
	var usage ChatUsage
	sawStop := false
	toolIdxByBlock := map[int]int{}
	nextToolIdx := 0

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			eventType = ""
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		var env struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message *struct {
				Usage *struct {
					InputTokens              int `json:"input_tokens"`
					OutputTokens             int `json:"output_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
			ContentBlock *struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta *struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage *struct {
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(data), &env) != nil {
			return fmt.Errorf("%s stream contained malformed JSON frame", providerName)
		}
		evName := env.Type
		if evName == "" {
			evName = eventType
		}
		switch evName {
		case "message_start":
			if env.Message != nil && env.Message.Usage != nil {
				u := env.Message.Usage
				usage.InputTokens = u.InputTokens
				usage.OutputTokens = u.OutputTokens
				usage.CachedTokens = u.CacheReadInputTokens
				usage.CacheCreationTokens = u.CacheCreationInputTokens
			}
		case "content_block_start":
			if env.ContentBlock != nil && env.ContentBlock.Type == "tool_use" && nextToolIdx < maxToolCallsPerMsg {
				idx := nextToolIdx
				nextToolIdx++
				toolIdxByBlock[env.Index] = idx
				if err := onEvent(StreamEvent{ToolCallDelta: &ToolCallDelta{
					Index: idx, ID: env.ContentBlock.ID, Type: "function", Name: env.ContentBlock.Name,
				}}); err != nil {
					return err
				}
			}
		case "content_block_delta":
			if env.Delta == nil {
				continue
			}
			switch env.Delta.Type {
			case "text_delta":
				if env.Delta.Text != "" {
					if err := onEvent(StreamEvent{TextDelta: env.Delta.Text}); err != nil {
						return err
					}
				}
			case "thinking_delta":
				if env.Delta.Thinking != "" {
					if err := onEvent(StreamEvent{ReasoningDelta: env.Delta.Thinking}); err != nil {
						return err
					}
				}
			case "input_json_delta":
				if idx, ok := toolIdxByBlock[env.Index]; ok && env.Delta.PartialJSON != "" {
					if err := onEvent(StreamEvent{ToolCallDelta: &ToolCallDelta{
						Index: idx, ArgumentsDelta: env.Delta.PartialJSON,
					}}); err != nil {
						return err
					}
				}
			}
		case "message_delta":
			if env.Usage != nil {
				usage.OutputTokens = env.Usage.OutputTokens
			}
			uCopy := usage
			if err := onEvent(StreamEvent{Usage: &uCopy}); err != nil {
				return err
			}
			if env.Delta != nil && env.Delta.StopReason != "" {
				fr := mapAnthropicStopReason(env.Delta.StopReason)
				if err := onEvent(StreamEvent{FinishReason: fr}); err != nil {
					return err
				}
			}
		case "message_stop":
			sawStop = true
		case "error":
			msg := "unknown stream error"
			if env.Error != nil && env.Error.Message != "" {
				msg = env.Error.Message
			}
			return fmt.Errorf("%s stream error: %s", providerName, redact.RedactCrashText(msg))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !sawStop {
		return errors.New("incomplete Anthropic SSE stream (missing message_stop)")
	}
	return nil
}
