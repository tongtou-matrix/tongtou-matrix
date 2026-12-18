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

type openAIResponsesTransport struct {
	baseClient *http.Client
}

func (t *openAIResponsesTransport) buildPayload(req ChatRequest, stream bool) ([]byte, error) {
	var instrParts []string
	if strings.TrimSpace(req.System) != "" {
		instrParts = append(instrParts, req.System)
	}
	input := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				instrParts = append(instrParts, m.Content)
			}
		case "tool":
			input = append(input, map[string]any{
				"type":    "function_call_output",
				"call_id": m.ToolCallID,
				"output":  m.Content,
			})
		case "assistant":
			if m.Content != "" {
				input = append(input, map[string]any{"role": "assistant", "content": m.Content})
			}
			for _, tc := range m.ToolCalls {
				input = append(input, map[string]any{
					"type":      "function_call",
					"call_id":   tc.ID,
					"name":      tc.Name,
					"arguments": tc.Arguments,
				})
			}
		default:
			input = append(input, map[string]any{"role": m.Role, "content": m.Content})
		}
	}
	reqMap := map[string]any{
		"model":  req.Model,
		"input":  input,
		"stream": stream,
	}
	if len(instrParts) > 0 {
		reqMap["instructions"] = strings.Join(instrParts, "\n\n")
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, td := range req.Tools {
			tools[i] = map[string]any{
				"type":        "function",
				"name":        td.Name,
				"description": td.Description,
				"parameters":  td.Parameters,
			}
		}
		reqMap["tools"] = tools
	}
	if eff := strings.ToLower(strings.TrimSpace(req.ReasoningEffort)); eff == "low" || eff == "medium" || eff == "high" {
		reqMap["reasoning"] = map[string]any{"effort": eff}
	}
	if req.MaxTokens > 0 {
		reqMap["max_output_tokens"] = req.MaxTokens
	}
	return json.Marshal(reqMap)
}

func (t *openAIResponsesTransport) Stream(ctx context.Context, req ChatRequest, onEvent func(StreamEvent) error) error {
	spec := NormalizeProviderSpec(req.Provider)
	payload, err := t.buildPayload(req, true)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(spec.BaseURL, "/") + "/responses"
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
		r, err := decodeResponsesJSON(resp.Body, spec.ID)
		if err != nil {
			return err
		}
		return emitChatResponseEvents(r, onEvent)
	}
	return parseResponsesSSE(resp.Body, spec.ID, onEvent)
}

func (t *openAIResponsesTransport) Complete(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	spec := NormalizeProviderSpec(req.Provider)
	payload, err := t.buildPayload(req, false)
	if err != nil {
		return ChatResponse{}, err
	}
	endpoint := strings.TrimRight(spec.BaseURL, "/") + "/responses"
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
	return decodeResponsesJSON(resp.Body, spec.ID)
}

func (t *openAIResponsesTransport) ListModels(ctx context.Context, spec ProviderSpec, apiKey string) ([]ModelSpec, error) {
	return listModelsOpenAICompat(ctx, t.baseClient, spec, apiKey)
}

type responsesUsageWire struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

func (u *responsesUsageWire) toChatUsage() *ChatUsage {
	if u == nil {
		return nil
	}
	out := &ChatUsage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens}
	if u.InputTokensDetails != nil {
		out.CachedTokens = u.InputTokensDetails.CachedTokens
	}
	return out
}

func decodeResponsesJSON(body io.Reader, providerName string) (ChatResponse, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxTransportJSONBytes+1))
	if err != nil || len(raw) > maxTransportJSONBytes {
		return ChatResponse{}, fmt.Errorf("%s response exceeds limit", providerName)
	}
	var parsed struct {
		Status     string              `json:"status"`
		OutputText string              `json:"output_text"`
		Usage      *responsesUsageWire `json:"usage"`
		Output     []struct {
			Type      string `json:"type"`
			CallID    string `json:"call_id"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Content   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return ChatResponse{}, fmt.Errorf("%s returned malformed JSON response", providerName)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return ChatResponse{}, fmt.Errorf("%s response error: %s", providerName, redact.RedactCrashText(parsed.Error.Message))
	}
	var out ChatResponse
	var textBuf strings.Builder
	for _, item := range parsed.Output {
		switch item.Type {
		case "message":
			for _, c := range item.Content {
				if (c.Type == "output_text" || c.Type == "text") && c.Text != "" {
					textBuf.WriteString(c.Text)
				}
			}
		case "function_call":
			id := item.CallID
			if id == "" {
				id = item.ID
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID: id, Type: "function", Name: item.Name, Arguments: item.Arguments,
			})
		}
	}
	out.Text = textBuf.String()
	if out.Text == "" {
		out.Text = parsed.OutputText
	}
	out.Usage = parsed.Usage.toChatUsage()
	if len(out.ToolCalls) > 0 {
		out.FinishReason = "tool_calls"
	} else {
		out.FinishReason = "stop"
	}
	if out.Text == "" && len(out.ToolCalls) == 0 {
		return ChatResponse{}, errors.New("empty provider response")
	}
	return out, nil
}

func parseResponsesSSE(body io.Reader, providerName string, onEvent func(StreamEvent) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	var eventType string
	sawCompleted := false
	sawToolCalls := false
	toolIdxByItem := map[string]int{}
	toolIdxByOutput := map[int]int{}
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
		if data == "[DONE]" {
			sawCompleted = true
			continue
		}
		var env struct {
			Type        string `json:"type"`
			Delta       string `json:"delta"`
			ItemID      string `json:"item_id"`
			OutputIndex int    `json:"output_index"`
			Item        *struct {
				Type   string `json:"type"`
				ID     string `json:"id"`
				CallID string `json:"call_id"`
				Name   string `json:"name"`
			} `json:"item"`
			Response *struct {
				Status string              `json:"status"`
				Usage  *responsesUsageWire `json:"usage"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"response"`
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
		case "response.output_text.delta":
			if env.Delta != "" {
				if err := onEvent(StreamEvent{TextDelta: env.Delta}); err != nil {
					return err
				}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if env.Delta != "" {
				if err := onEvent(StreamEvent{ReasoningDelta: env.Delta}); err != nil {
					return err
				}
			}
		case "response.output_item.added":
			if env.Item != nil && env.Item.Type == "function_call" && nextToolIdx < maxToolCallsPerMsg {
				idx := nextToolIdx
				nextToolIdx++
				sawToolCalls = true
				if env.Item.ID != "" {
					toolIdxByItem[env.Item.ID] = idx
				}
				toolIdxByOutput[env.OutputIndex] = idx
				callID := env.Item.CallID
				if callID == "" {
					callID = env.Item.ID
				}
				if err := onEvent(StreamEvent{ToolCallDelta: &ToolCallDelta{
					Index: idx, ID: callID, Type: "function", Name: env.Item.Name,
				}}); err != nil {
					return err
				}
			}
		case "response.function_call_arguments.delta":
			idx, ok := toolIdxByItem[env.ItemID]
			if !ok {
				idx, ok = toolIdxByOutput[env.OutputIndex]
			}
			if ok && env.Delta != "" {
				if err := onEvent(StreamEvent{ToolCallDelta: &ToolCallDelta{
					Index: idx, ArgumentsDelta: env.Delta,
				}}); err != nil {
					return err
				}
			}
		case "response.completed":
			sawCompleted = true
			if env.Response != nil && env.Response.Usage != nil {
				if err := onEvent(StreamEvent{Usage: env.Response.Usage.toChatUsage()}); err != nil {
					return err
				}
			}
			fr := "stop"
			if sawToolCalls {
				fr = "tool_calls"
			}
			if err := onEvent(StreamEvent{FinishReason: fr}); err != nil {
				return err
			}
		case "response.incomplete":
			return fmt.Errorf("%s incomplete response", providerName)
		case "response.failed", "error":
			msg := "unknown stream error"
			if env.Error != nil && env.Error.Message != "" {
				msg = env.Error.Message
			} else if env.Response != nil && env.Response.Error != nil && env.Response.Error.Message != "" {
				msg = env.Response.Error.Message
			}
			return fmt.Errorf("%s stream error: %s", providerName, redact.RedactCrashText(msg))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !sawCompleted {
		return errors.New("incomplete Responses SSE stream (missing response.completed)")
	}
	return nil
}
