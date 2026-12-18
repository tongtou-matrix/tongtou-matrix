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

type openAIChatTransport struct {
	baseClient *http.Client
}

func (t *openAIChatTransport) Stream(ctx context.Context, req ChatRequest, onEvent func(StreamEvent) error) error {
	spec := NormalizeProviderSpec(req.Provider)
	caps := getProviderCaps(spec.ID, req.Model)
	includeUsage := req.IncludeUsage && !caps.noStreamUsage
	withTools := len(req.Tools) > 0 && !caps.noTools

	for attempt := 0; attempt < 3; attempt++ {
		emitted := false
		err := t.streamOnce(ctx, spec, req, includeUsage, withTools, func(ev StreamEvent) error {
			if ev.TextDelta != "" || ev.ReasoningDelta != "" || ev.ToolCallDelta != nil {
				emitted = true
			}
			return onEvent(ev)
		})
		if err == nil {
			return nil
		}
		if !emitted && includeUsage && looksLikeUnsupportedStreamOptionsError(err) {
			markProviderNoStreamUsage(spec.ID, req.Model)
			includeUsage = false
			continue
		}
		if !emitted && withTools && looksLikeUnsupportedToolsError(err) {
			markProviderNoTools(spec.ID, req.Model)
			withTools = false
			continue
		}
		return err
	}
	return errors.New("provider rejected request after compatibility downgrade")
}

func (t *openAIChatTransport) buildPayload(req ChatRequest, stream, includeUsage, withTools bool) ([]byte, error) {
	msgs := make([]map[string]any, 0, len(req.Messages)+1)
	if req.System != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": req.System})
	}
	for _, m := range req.Messages {
		entry := map[string]any{"role": m.Role, "content": m.Content}
		if m.ReasoningContent != "" {
			entry["reasoning_content"] = m.ReasoningContent
		}
		if m.ToolCallID != "" {
			entry["tool_call_id"] = m.ToolCallID
		}
		if len(m.ToolCalls) > 0 {
			tcs := make([]map[string]any, len(m.ToolCalls))
			for i, tc := range m.ToolCalls {
				typ := tc.Type
				if typ == "" {
					typ = "function"
				}
				tcs[i] = map[string]any{
					"id":   tc.ID,
					"type": typ,
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": tc.Arguments,
					},
				}
			}
			entry["tool_calls"] = tcs
		}
		msgs = append(msgs, entry)
	}
	reqMap := map[string]any{
		"model":    req.Model,
		"messages": msgs,
		"stream":   stream,
	}
	if stream && includeUsage {
		reqMap["stream_options"] = map[string]any{"include_usage": true}
	}
	if withTools && len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, td := range req.Tools {
			tools[i] = map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        td.Name,
					"description": td.Description,
					"parameters":  td.Parameters,
				},
			}
		}
		reqMap["tools"] = tools
	}
	if eff := strings.ToLower(strings.TrimSpace(req.ReasoningEffort)); eff == "low" || eff == "medium" || eff == "high" {
		if strings.HasPrefix(req.Model, "o3") || strings.HasPrefix(req.Model, "o4") || strings.HasPrefix(req.Model, "grok-4") {
			reqMap["reasoning_effort"] = eff
		}
	}
	if req.MaxTokens > 0 {
		reqMap["max_tokens"] = req.MaxTokens
	}
	return json.Marshal(reqMap)
}

func (t *openAIChatTransport) streamOnce(ctx context.Context, spec ProviderSpec, req ChatRequest, includeUsage, withTools bool, onEvent func(StreamEvent) error) error {
	payload, err := t.buildPayload(req, true, includeUsage, withTools)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(spec.BaseURL, "/") + "/chat/completions"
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
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		chatResp, err := decodeOpenAIChatJSON(resp.Body, spec.ID)
		if err != nil {
			return err
		}
		return emitChatResponseEvents(chatResp, onEvent)
	}
	return ParseOpenAIChatSSE(resp.Body, spec.ID, onEvent)
}

func (t *openAIChatTransport) Complete(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	spec := NormalizeProviderSpec(req.Provider)
	payload, err := t.buildPayload(req, false, false, len(req.Tools) > 0)
	if err != nil {
		return ChatResponse{}, err
	}
	endpoint := strings.TrimRight(spec.BaseURL, "/") + "/chat/completions"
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
	return decodeOpenAIChatJSON(resp.Body, spec.ID)
}

func (t *openAIChatTransport) ListModels(ctx context.Context, spec ProviderSpec, apiKey string) ([]ModelSpec, error) {
	return listModelsOpenAICompat(ctx, t.baseClient, spec, apiKey)
}

func emitChatResponseEvents(r ChatResponse, onEvent func(StreamEvent) error) error {
	if r.Reasoning != "" {
		if err := onEvent(StreamEvent{ReasoningDelta: r.Reasoning}); err != nil {
			return err
		}
	}
	if r.Text != "" {
		if err := onEvent(StreamEvent{TextDelta: r.Text}); err != nil {
			return err
		}
	}
	for i, tc := range r.ToolCalls {
		if err := onEvent(StreamEvent{ToolCallDelta: &ToolCallDelta{
			Index: i, ID: tc.ID, Type: tc.Type, Name: tc.Name, ArgumentsDelta: tc.Arguments,
		}}); err != nil {
			return err
		}
	}
	if r.Usage != nil {
		if err := onEvent(StreamEvent{Usage: r.Usage}); err != nil {
			return err
		}
	}
	if r.FinishReason != "" {
		if err := onEvent(StreamEvent{FinishReason: r.FinishReason}); err != nil {
			return err
		}
	}
	return nil
}

type openAIUsageWire struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

func (u *openAIUsageWire) toChatUsage() *ChatUsage {
	if u == nil {
		return nil
	}
	out := &ChatUsage{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens}
	if u.PromptTokensDetails != nil {
		out.CachedTokens = u.PromptTokensDetails.CachedTokens
	}
	return out
}

func decodeOpenAIChatJSON(body io.Reader, providerName string) (ChatResponse, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxTransportJSONBytes+1))
	if err != nil || len(raw) > maxTransportJSONBytes {
		return ChatResponse{}, fmt.Errorf("%s response exceeds limit", providerName)
	}
	var single struct {
		Error   json.RawMessage  `json:"error"`
		Usage   *openAIUsageWire `json:"usage"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				Reasoning        string `json:"reasoning"`
				ToolCalls        []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &single) != nil {
		return ChatResponse{}, fmt.Errorf("%s returned malformed JSON response", providerName)
	}
	if rawErr := bytes.TrimSpace(single.Error); len(rawErr) > 0 && string(rawErr) != "null" {
		return ChatResponse{}, fmt.Errorf("%s response error: %s", providerName, redact.RedactCrashText(string(rawErr)))
	}
	if len(single.Choices) == 0 {
		return ChatResponse{}, errors.New("empty provider response")
	}
	ch := single.Choices[0]
	if ferr := ValidateOpenAIFinishReason(providerName, ch.FinishReason, true); ferr != nil {
		return ChatResponse{}, ferr
	}
	reasoning := ch.Message.ReasoningContent
	if reasoning == "" {
		reasoning = ch.Message.Reasoning
	}
	var tcs []ToolCall
	for _, tc := range ch.Message.ToolCalls {
		typ := tc.Type
		if typ == "" {
			typ = "function"
		}
		tcs = append(tcs, ToolCall{ID: tc.ID, Type: typ, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	if ch.Message.Content == "" && reasoning == "" && len(tcs) == 0 {
		return ChatResponse{}, errors.New("empty provider response")
	}
	return ChatResponse{
		Text:         ch.Message.Content,
		Reasoning:    reasoning,
		ToolCalls:    tcs,
		Usage:        single.Usage.toChatUsage(),
		FinishReason: ch.FinishReason,
	}, nil
}

// ParseOpenAIChatSSE parses an OpenAI-compatible SSE stream into unified StreamEvents.
// It supports both reasoning_content and reasoning fields, and accepts streams terminated by
// either [DONE] or a valid finish_reason.
func ParseOpenAIChatSSE(body io.Reader, providerName string, onEvent func(StreamEvent) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	sawTerminator := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			sawTerminator = true
			continue
		}
		var chunk struct {
			Error   json.RawMessage  `json:"error"`
			Usage   *openAIUsageWire `json:"usage"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			return fmt.Errorf("%s stream contained malformed JSON frame", providerName)
		}
		if rawErr := bytes.TrimSpace(chunk.Error); len(rawErr) > 0 && string(rawErr) != "null" {
			var errObj struct {
				Message string `json:"message"`
			}
			msg := string(rawErr)
			if json.Unmarshal(rawErr, &errObj) == nil && strings.TrimSpace(errObj.Message) != "" {
				msg = errObj.Message
			}
			return fmt.Errorf("%s stream error: %s", providerName, redact.RedactCrashText(msg))
		}
		if chunk.Usage != nil && (chunk.Usage.PromptTokens > 0 || chunk.Usage.CompletionTokens > 0) {
			if err := onEvent(StreamEvent{Usage: chunk.Usage.toChatUsage()}); err != nil {
				return err
			}
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		d := chunk.Choices[0].Delta
		if d.ReasoningContent != "" {
			if err := onEvent(StreamEvent{ReasoningDelta: d.ReasoningContent}); err != nil {
				return err
			}
		} else if d.Reasoning != "" {
			if err := onEvent(StreamEvent{ReasoningDelta: d.Reasoning}); err != nil {
				return err
			}
		}
		if d.Content != "" {
			if err := onEvent(StreamEvent{TextDelta: d.Content}); err != nil {
				return err
			}
		}
		for _, tc := range d.ToolCalls {
			if tc.Index < 0 || tc.Index >= maxToolCallsPerMsg {
				continue
			}
			if err := onEvent(StreamEvent{ToolCallDelta: &ToolCallDelta{
				Index:          tc.Index,
				ID:             tc.ID,
				Type:           tc.Type,
				Name:           tc.Function.Name,
				ArgumentsDelta: tc.Function.Arguments,
			}}); err != nil {
				return err
			}
		}
		if fr := strings.TrimSpace(chunk.Choices[0].FinishReason); fr != "" {
			if ferr := ValidateOpenAIFinishReason(providerName, fr, false); ferr != nil {
				return ferr
			}
			sawTerminator = true
			if err := onEvent(StreamEvent{FinishReason: fr}); err != nil {
				return err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !sawTerminator {
		return errors.New("incomplete SSE stream (missing [DONE] or finish_reason)")
	}
	return nil
}

// ValidateOpenAIFinishReason validates terminal finish_reason values from chat completions.
func ValidateOpenAIFinishReason(providerName, reason string, allowEmpty bool) error {
	r := strings.ToLower(strings.TrimSpace(reason))
	if r == "" {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("%s incomplete response (missing finish_reason)", providerName)
	}
	switch r {
	case "stop", "tool_calls", "function_call", "end_turn":
		return nil
	default:
		return fmt.Errorf("%s incomplete response (finish_reason=%s)", providerName, r)
	}
}
