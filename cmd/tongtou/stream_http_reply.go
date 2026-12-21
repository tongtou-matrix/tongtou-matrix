package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

type ollamaUsage struct {
	Prompt     *int64 `json:"prompt_tokens"`
	Completion *int64 `json:"completion_tokens"`
}

func invalidOllamaUsage(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var u ollamaUsage
	if json.Unmarshal(raw, &u) != nil {
		return true
	}
	return u.Prompt != nil && *u.Prompt <= 0 ||
		u.Completion != nil && (*u.Completion < 0 || *u.Completion >= adapter.OllamaOutputReserve)
}

func validOllamaTools(calls []httpToolCall) bool {
	if len(calls) > 16 {
		return false
	}
	for _, call := range calls {
		f := call.Function
		if f.Name == "" || len(f.Name) > 128 || len(f.Arguments) > 64<<10 || !json.Valid([]byte(f.Arguments)) {
			return false
		}
	}
	return true
}

func openAIJSONReply(resp *http.Response, provider string, emit deltaFunc) (string, string, []httpToolCall, int, error) {
	local := provider == "ollama"
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if len(raw) > 2<<20 {
		return "", "", nil, resp.StatusCode, errors.New("provider response too large")
	}
	if rerr != nil {
		return "", "", nil, resp.StatusCode, rerr
	}
	var single struct {
		Usage   json.RawMessage `json:"usage"`
		Error   json.RawMessage `json:"error"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string         `json:"content"`
				ReasoningContent string         `json:"reasoning_content"`
				ToolCalls        []httpToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &single) != nil {
		return "", "", nil, resp.StatusCode, fmt.Errorf("%s returned malformed JSON response", provider)
	}
	if rawErr := bytes.TrimSpace(single.Error); len(rawErr) > 0 && string(rawErr) != "null" {
		return "", "", nil, resp.StatusCode, fmt.Errorf("%s response error: %s", provider, redact.RedactCrashText(string(rawErr)))
	}
	if len(single.Choices) > 0 {
		msg := single.Choices[0].Message
		if local && (invalidOllamaUsage(single.Usage) || len(single.Choices) != 1 || !validOllamaTools(msg.ToolCalls)) {
			return "", "", nil, resp.StatusCode, errors.New("OLLAMA_PARTIAL_RESPONSE")
		}
		if msg.ReasoningContent != "" {
			emit(msg.ReasoningContent, true)
		}
		if msg.Content != "" {
			emit(msg.Content, false)
		}
		if ferr := validateOpenAIFinishReason(provider, single.Choices[0].FinishReason, !local); ferr != nil {
			return msg.Content, msg.ReasoningContent, nil, resp.StatusCode, ferr
		}
		if msg.Content == "" && msg.ReasoningContent == "" && len(msg.ToolCalls) == 0 {
			return "", "", nil, resp.StatusCode, errors.New("empty provider response")
		}
		return msg.Content, msg.ReasoningContent, msg.ToolCalls, resp.StatusCode, nil
	}
	return "", "", nil, resp.StatusCode, errors.New("empty provider response")
}
