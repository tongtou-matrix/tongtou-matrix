package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

type httpToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func peerToolSchemaDefinition() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "tongtou_peer",
				"description": "Send a direct message or neutral zero-spoiler blind-review brief to active teammate panes and receive their real-time replies.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"to": map[string]any{
							"type":        "string",
							"description": "Target seat role: 'all', 'lead', 'deputy_a', 'deputy_b', or 'blade' (default 'all').",
						},
						"task": map[string]any{
							"type":        "string",
							"description": "Natural message or neutral option-free blind-review brief for teammates.",
						},
						"converge": map[string]any{
							"type":        "boolean",
							"description": "Set true for formal 3-seat blind review, architectural planning, or consensus sign-off to auto-escalate into Go-enforced 5-step cross-exam, bounded 3-round reconciliation, and Caliber-A sha256_16 unanimous sign-off (default false for quick consultations).",
						},
					},
					"required": []string{"task"},
				},
			},
		},
	}
}

func looksLikeUnsupportedTools400(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, kw := range []string{"tool", "function", "schema", "unrecognized", "unsupported", "unknown field"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func stripNativeToolHint(sys string) string {
	for _, marker := range []string{"\n【多屏协同环境】", "\n【一窗三屏多向直通", "\n[Multi-Pane Workbench]", "\n[Mesh Bus"} {
		if idx := strings.Index(sys, marker); idx >= 0 {
			return sys[:idx]
		}
	}
	return sys
}

func (a *webApp) runStreamHTTP(ctx context.Context, name string, spec seatExecSpec, emit deltaFunc) error {
	preset, ok := lookupStudioHTTPPreset(name)
	if !ok {
		return errors.New("unknown model provider")
	}
	key, _, activeModel := a.studio.lookupKey(preset)
	if preset.RequiresAPIKey && key == "" {
		return fmt.Errorf("%s API key not configured (open Models & Keys to set for this session or export %s)", preset.Name, preset.APIKeyEnv)
	}
	model := strings.TrimSpace(spec.Model)
	if model == "" || model == "default" {
		model = activeModel
	}
	if !modelName.MatchString(model) {
		return errors.New("invalid model name")
	}
	endpoint := strings.TrimRight(preset.BaseURL, "/") + "/chat/completions"
	if !preset.LocalLoopback && !strings.HasPrefix(endpoint, "https://") {
		return errors.New("remote provider must use HTTPS")
	}
	scrubOut := func(txt string) string {
		if preset.LocalLoopback {
			return a.studio.scrubLocalText(txt)
		}
		return a.studio.scrubText(txt)
	}

	msgs := make([]map[string]any, 0, len(spec.History)+6)
	if spec.System != "" || spec.MeshLine != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": scrubOut(spec.System)})
	}
	for _, h := range spec.History {
		msgs = append(msgs, map[string]any{"role": h.Role, "content": scrubOut(h.Content)})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": scrubOut(spec.Prompt)})

	allowTools := spec.PeerTool != nil
	trackEmit := func(chunk string, reasoning bool) {
		emit(chunk, reasoning)
	}

	for round := 0; round <= maxPeerCallsPerTurn; round++ {
		withTools := allowTools && round < maxPeerCallsPerTurn
		if msgs[0]["role"] == "system" {
			system := stripNativeToolHint(spec.System)
			if withTools {
				system = spec.System
				if spec.MeshLine != "" {
					system += "\n[Peer Mesh]\n" + spec.MeshLine
				}
			}
			msgs[0]["content"] = scrubOut(system)
		}
		roundCtx, cancelRound := context.WithTimeout(ctx, 3*time.Minute)
		textOut, reasonOut, toolCalls, status, err := a.doOneOpenAIRound(roundCtx, preset, endpoint, key, model, spec.Effort, msgs, withTools, trackEmit)
		cancelRound()
		if err != nil {
			if status == http.StatusBadRequest && allowTools && round == 0 && textOut == "" && reasonOut == "" && len(toolCalls) == 0 && looksLikeUnsupportedTools400(err) {
				allowTools = false
				trackEmit("○ [Provider rejected native tools; retrying as plain completion]\n", true)
				round--
				continue
			}
			return err
		}
		if len(toolCalls) == 0 || !withTools {
			if strings.TrimSpace(textOut) == "" {
				return errors.New("provider returned no final answer text")
			}
			return nil
		}
		for ti := range toolCalls {
			if toolCalls[ti].ID == "" {
				toolCalls[ti].ID = fmt.Sprintf("call_%d_%d", round+1, ti)
			}
		}
		asstMsg := map[string]any{
			"role":       "assistant",
			"content":    scrubOut(textOut),
			"tool_calls": toolCalls,
		}
		if reasonOut != "" {
			asstMsg["reasoning_content"] = scrubOut(reasonOut)
		}
		msgs = append(msgs, asstMsg)
		for _, tc := range toolCalls {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			callID := tc.ID
			if tc.Function.Name != "tongtou_peer" {
				trackEmit("○ [Rejected unsupported tool call]\n", true)
				msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": callID, "content": "ERROR: unsupported tool"})
				continue
			}
			var args struct {
				To       string `json:"to"`
				Task     string `json:"task"`
				Converge bool   `json:"converge"`
			}
			if uerr := json.Unmarshal([]byte(tc.Function.Arguments), &args); uerr != nil || strings.TrimSpace(args.Task) == "" {
				msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": callID, "content": "ERROR: invalid tongtou_peer arguments (task is required)"})
				continue
			}
			peerOut, perr := spec.PeerTool(ctx, args.To, args.Task, args.Converge)
			if perr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				peerOut = "ERROR: " + perr.Error()
			}
			msgs = append(msgs, map[string]any{
				"role":         "tool",
				"tool_call_id": callID,
				"content":      scrubOut(peerOut),
			})
		}
	}
	return errors.New("max peer tool rounds exceeded")
}

func (a *webApp) doOneOpenAIRound(
	ctx context.Context,
	preset adapter.OpenAICompatPreset,
	endpoint, key, model, effort string,
	msgs []map[string]any,
	withTools bool,
	emit deltaFunc,
) (string, string, []httpToolCall, int, error) {
	reqMap := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   true,
	}
	if withTools {
		reqMap["tools"] = peerToolSchemaDefinition()
	}
	if eff := validEffort(effort); eff != "" && (strings.HasPrefix(model, "o3") || strings.HasPrefix(model, "o4") || strings.HasPrefix(model, "grok-4")) {
		if eff == "low" || eff == "medium" || eff == "high" {
			reqMap["reasoning_effort"] = eff
		}
	}
	payload, err := json.Marshal(reqMap)
	if err != nil {
		return "", "", nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", "", nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		if preset.LocalLoopback {
			return "", "", nil, 0, fmt.Errorf("cannot connect to local Ollama (%s): ensure ollama serve is running", preset.BaseURL)
		}
		return "", "", nil, 0, fmt.Errorf("request to %s failed: %v", preset.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		snippet := truncateUTF8(strings.TrimSpace(redact.RedactCrashText(string(raw))), 200)
		return "", "", nil, resp.StatusCode, fmt.Errorf("%s HTTP %d: %s", preset.Name, resp.StatusCode, snippet)
	}
	a.studio.recordHTTPQuotaHeaders(preset.Name, resp.Header, (len(payload)+3)/4)
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if rerr != nil {
			return "", "", nil, resp.StatusCode, rerr
		}
		var single struct {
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
			return "", "", nil, resp.StatusCode, fmt.Errorf("%s returned malformed JSON response", preset.Name)
		}
		if rawErr := bytes.TrimSpace(single.Error); len(rawErr) > 0 && string(rawErr) != "null" {
			return "", "", nil, resp.StatusCode, fmt.Errorf("%s response error: %s", preset.Name, redact.RedactCrashText(string(rawErr)))
		}
		if len(single.Choices) > 0 {
			msg := single.Choices[0].Message
			if msg.ReasoningContent != "" {
				emit(msg.ReasoningContent, true)
			}
			if msg.Content != "" {
				emit(msg.Content, false)
			}
			if ferr := validateOpenAIFinishReason(preset.Name, single.Choices[0].FinishReason, true); ferr != nil {
				return msg.Content, msg.ReasoningContent, nil, resp.StatusCode, ferr
			}
			if msg.Content == "" && msg.ReasoningContent == "" && len(msg.ToolCalls) == 0 {
				return "", "", nil, resp.StatusCode, errors.New("empty provider response")
			}
			return msg.Content, msg.ReasoningContent, msg.ToolCalls, resp.StatusCode, nil
		}
		return "", "", nil, resp.StatusCode, errors.New("empty provider response")
	}
	var textBuf, reasonBuf strings.Builder
	var sawAny bool
	tcs, perr := parseOpenAISSEStreamWithTools(resp.Body, preset.Name, func(chunk string, reasoning bool) {
		if chunk != "" {
			sawAny = true
			if reasoning {
				if reasonBuf.Len() < 1<<20 {
					reasonBuf.WriteString(chunk)
				}
			} else {
				textBuf.WriteString(chunk)
			}
		}
		emit(chunk, reasoning)
	})
	if perr != nil {
		return textBuf.String(), reasonBuf.String(), nil, resp.StatusCode, perr
	}
	if !sawAny && len(tcs) == 0 {
		return "", "", nil, resp.StatusCode, errors.New("empty provider response")
	}
	return textBuf.String(), reasonBuf.String(), tcs, resp.StatusCode, nil
}

func parseOpenAISSEStream(body io.Reader, providerName string, emit deltaFunc) error {
	_, err := parseOpenAISSEStreamWithTools(body, providerName, emit)
	return err
}

func parseOpenAISSEStreamWithTools(body io.Reader, providerName string, emit deltaFunc) ([]httpToolCall, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	const maxToolCallsPerMsg = 16
	const maxToolArgBytes = 64 << 10
	byIdx := map[int]*httpToolCall{}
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
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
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
			return nil, fmt.Errorf("%s stream contained malformed JSON frame", providerName)
		}
		if rawErr := bytes.TrimSpace(chunk.Error); len(rawErr) > 0 && string(rawErr) != "null" {
			var errObj struct {
				Message string `json:"message"`
			}
			msg := string(rawErr)
			if json.Unmarshal(rawErr, &errObj) == nil && strings.TrimSpace(errObj.Message) != "" {
				msg = errObj.Message
			}
			return nil, fmt.Errorf("%s stream error: %s", providerName, redact.RedactCrashText(msg))
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		d := chunk.Choices[0].Delta
		if d.ReasoningContent != "" {
			emit(d.ReasoningContent, true)
		}
		if d.Content != "" {
			emit(d.Content, false)
		}
		if fr := strings.TrimSpace(chunk.Choices[0].FinishReason); fr != "" {
			if ferr := validateOpenAIFinishReason(providerName, fr, false); ferr != nil {
				return nil, ferr
			}
			sawTerminator = true
		}
		for _, tc := range d.ToolCalls {
			if tc.Index < 0 || tc.Index >= maxToolCallsPerMsg {
				continue
			}
			cur, ok := byIdx[tc.Index]
			if !ok {
				if len(byIdx) >= maxToolCallsPerMsg {
					continue
				}
				cur = &httpToolCall{Type: "function"}
				byIdx[tc.Index] = cur
			}
			if tc.ID != "" {
				cur.ID = tc.ID
			}
			if tc.Type != "" {
				cur.Type = tc.Type
			}
			if tc.Function.Name != "" && len(cur.Function.Name) < 128 {
				cur.Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" && len(cur.Function.Arguments)+len(tc.Function.Arguments) <= maxToolArgBytes {
				cur.Function.Arguments += tc.Function.Arguments
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !sawTerminator {
		return nil, errors.New("incomplete SSE stream (missing [DONE] or finish_reason)")
	}
	if len(byIdx) == 0 {
		return nil, nil
	}
	keys := make([]int, 0, len(byIdx))
	for k := range byIdx {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	out := make([]httpToolCall, 0, len(keys))
	for _, k := range keys {
		if tc := byIdx[k]; tc != nil && tc.Function.Name != "" {
			out = append(out, *tc)
		}
	}
	return out, nil
}

func validateOpenAIFinishReason(providerName, reason string, allowEmpty bool) error {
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
