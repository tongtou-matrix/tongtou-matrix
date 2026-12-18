package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type httpToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func peerToolDef() []adapter.ToolDef {
	return []adapter.ToolDef{{
		Name:        "tongtou_peer",
		Description: "Send a direct message or neutral zero-spoiler blind-review brief to active teammate panes and receive their real-time replies.",
		Parameters: map[string]any{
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
	}}
}

func peerToolSchemaDefinition() []map[string]any {
	defs := peerToolDef()
	out := make([]map[string]any, len(defs))
	for i, d := range defs {
		out[i] = map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        d.Name,
				"description": d.Description,
				"parameters":  d.Parameters,
			},
		}
	}
	return out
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
	prov, ok := a.studio.lookupSpec(name)
	if !ok {
		return errors.New("unknown model provider")
	}
	key, _, activeModel := a.studio.lookupSpecKey(prov)
	if prov.RequiresAPIKey && key == "" {
		return fmt.Errorf("%s API key not configured (open Models & Keys to set for this session or export %s)", prov.ID, prov.APIKeyEnv)
	}
	model := strings.TrimSpace(spec.Model)
	if model == "" || model == "default" {
		model = activeModel
	}
	if !modelName.MatchString(model) {
		return errors.New("invalid model name")
	}
	transport, err := adapter.NewChatTransport(prov.Protocol, nil)
	if err != nil {
		return err
	}
	scrubOut := func(txt string) string {
		if prov.Trust == adapter.TrustCustomLocal {
			return a.studio.scrubLocalText(txt)
		}
		return a.studio.scrubText(txt)
	}

	systemPrompt := ""
	if spec.System != "" {
		systemPrompt = scrubOut(spec.System)
	}
	msgs := make([]adapter.ChatMessage, 0, len(spec.History)+4)
	for _, h := range spec.History {
		msgs = append(msgs, adapter.ChatMessage{Role: h.Role, Content: scrubOut(h.Content)})
	}
	msgs = append(msgs, adapter.ChatMessage{Role: "user", Content: scrubOut(spec.Prompt)})

	allowTools := spec.PeerTool != nil
	approxIn := (len(systemPrompt) + len(spec.Prompt) + 3) / 4

	for round := 0; round <= maxPeerCallsPerTurn; round++ {
		roundCtx, cancelRound := context.WithTimeout(ctx, 3*time.Minute)
		var textBuf, reasonBuf strings.Builder
		var asm adapter.ToolCallAssembler
		var tools []adapter.ToolDef
		if allowTools && round < maxPeerCallsPerTurn {
			tools = peerToolDef()
		}
		req := adapter.ChatRequest{
			Provider:        prov,
			APIKey:          key,
			Model:           model,
			System:          systemPrompt,
			Messages:        msgs,
			Tools:           tools,
			ReasoningEffort: validEffort(spec.Effort),
			MaxTokens:       prov.MaxTokens,
			IncludeUsage:    true,
			OnResponseHeaders: func(h http.Header) {
				a.studio.recordHTTPQuotaHeaders(prov.ID, h, approxIn)
			},
		}
		err := transport.Stream(roundCtx, req, func(ev adapter.StreamEvent) error {
			if ev.ReasoningDelta != "" {
				if reasonBuf.Len() < 1<<20 {
					reasonBuf.WriteString(ev.ReasoningDelta)
				}
				emit(ev.ReasoningDelta, true)
			}
			if ev.TextDelta != "" {
				textBuf.WriteString(ev.TextDelta)
				emit(ev.TextDelta, false)
			}
			if ev.ToolCallDelta != nil {
				asm.Add(ev.ToolCallDelta)
			}
			if ev.Usage != nil && spec.OnUsage != nil {
				spec.OnUsage(seatUsage{
					InputTokens:         ev.Usage.InputTokens,
					OutputTokens:        ev.Usage.OutputTokens,
					CachedTokens:        ev.Usage.CachedTokens,
					HasCached:           ev.Usage.CachedTokens > 0,
					CacheCreationTokens: ev.Usage.CacheCreationTokens,
				})
			}
			return nil
		})
		cancelRound()
		toolCalls := asm.Calls()
		if err != nil {
			var se adapter.TransportStatusError
			is400 := errors.As(err, &se) && se.StatusCode == http.StatusBadRequest
			if is400 && allowTools && round == 0 && textBuf.Len() == 0 && reasonBuf.Len() == 0 && len(toolCalls) == 0 && looksLikeUnsupportedTools400(err) {
				allowTools = false
				systemPrompt = stripNativeToolHint(systemPrompt)
				emit("○ [Provider rejected native tools; retrying as plain completion]\n", true)
				round--
				continue
			}
			return errors.New(a.studio.scrubText(err.Error()))
		}
		if len(toolCalls) == 0 || spec.PeerTool == nil {
			if strings.TrimSpace(textBuf.String()) == "" && strings.TrimSpace(reasonBuf.String()) == "" {
				return errors.New("provider returned no final answer text")
			}
			if strings.TrimSpace(textBuf.String()) == "" {
				return errors.New("provider returned no final answer text")
			}
			return nil
		}
		for ti := range toolCalls {
			if toolCalls[ti].ID == "" {
				toolCalls[ti].ID = fmt.Sprintf("call_%d_%d", round+1, ti)
			}
		}
		msgs = append(msgs, adapter.ChatMessage{
			Role:             "assistant",
			Content:          scrubOut(textBuf.String()),
			ReasoningContent: scrubOut(reasonBuf.String()),
			ToolCalls:        toolCalls,
		})
		for _, tc := range toolCalls {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if tc.Name != "tongtou_peer" {
				emit("○ [Rejected unsupported tool call]\n", true)
				msgs = append(msgs, adapter.ChatMessage{Role: "tool", ToolCallID: tc.ID, Content: "ERROR: unsupported tool"})
				continue
			}
			var args struct {
				To       string `json:"to"`
				Task     string `json:"task"`
				Converge bool   `json:"converge"`
			}
			if uerr := json.Unmarshal([]byte(tc.Arguments), &args); uerr != nil || strings.TrimSpace(args.Task) == "" {
				msgs = append(msgs, adapter.ChatMessage{Role: "tool", ToolCallID: tc.ID, Content: "ERROR: invalid tongtou_peer arguments (task is required)"})
				continue
			}
			peerOut, perr := spec.PeerTool(ctx, args.To, args.Task, args.Converge)
			if perr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				peerOut = "ERROR: " + perr.Error()
			}
			msgs = append(msgs, adapter.ChatMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    scrubOut(peerOut),
			})
		}
	}
	return errors.New("max peer tool rounds exceeded")
}

func parseOpenAISSEStream(body io.Reader, providerName string, emit deltaFunc) error {
	_, err := parseOpenAISSEStreamWithTools(body, providerName, emit)
	return err
}

func parseOpenAISSEStreamWithTools(body io.Reader, providerName string, emit deltaFunc) ([]httpToolCall, error) {
	var asm adapter.ToolCallAssembler
	err := adapter.ParseOpenAIChatSSE(body, providerName, func(ev adapter.StreamEvent) error {
		if ev.ReasoningDelta != "" {
			emit(ev.ReasoningDelta, true)
		}
		if ev.TextDelta != "" {
			emit(ev.TextDelta, false)
		}
		if ev.ToolCallDelta != nil {
			asm.Add(ev.ToolCallDelta)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	calls := asm.Calls()
	if len(calls) == 0 {
		return nil, nil
	}
	out := make([]httpToolCall, len(calls))
	for i, tc := range calls {
		out[i].ID = tc.ID
		out[i].Type = tc.Type
		out[i].Function.Name = tc.Name
		out[i].Function.Arguments = tc.Arguments
	}
	return out, nil
}
