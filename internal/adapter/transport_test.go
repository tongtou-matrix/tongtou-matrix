package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestOpenAIChatTransportStreamAndDowngrade(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			if r.Header.Get("api-key") != "secret-123" || r.Header.Get("X-Custom") != "yes" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"meta/llama-3.1-70b-instruct"},{"id":"deepseek-ai/DeepSeek-V3"}]}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := calls.Add(1)
		if _, hasSO := body["stream_options"]; hasSO {
			http.Error(w, `{"error":{"message":"unknown field stream_options"}}`, http.StatusBadRequest)
			return
		}
		if _, hasTools := body["tools"]; hasTools {
			http.Error(w, `{"error":{"message":"unsupported tools parameter"}}`, http.StatusBadRequest)
			return
		}
		if body["stream"] == false {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"done","reasoning":"thought"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		// Intentionally omit [DONE] and rely on finish_reason + reasoning field.
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"step1\"}}]}\n\n")
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello \"}}]}\n\n")
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"world %d\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":4}}\n\n", n)
	}))
	defer srv.Close()

	spec := NormalizeProviderSpec(ProviderSpec{
		ID:             "test-downgrade",
		Protocol:       ProtocolOpenAIChat,
		BaseURL:        srv.URL + "/v1",
		Auth:           AuthModeHeader,
		AuthHeaderName: "api-key",
		ExtraHeaders:   map[string]string{"X-Custom": "yes"},
		RequiresAPIKey: true,
		DefaultModel:   "meta/llama-3.1-70b-instruct",
	})
	tr, err := NewChatTransport(ProtocolOpenAIChat, nil)
	if err != nil {
		t.Fatal(err)
	}

	models, err := tr.ListModels(context.Background(), spec, "secret-123")
	if err != nil || len(models) != 2 {
		t.Fatalf("ListModels: len=%d err=%v", len(models), err)
	}

	var text, reason strings.Builder
	var gotUsage *ChatUsage
	req := ChatRequest{
		Provider:     spec,
		APIKey:       "secret-123",
		Model:        spec.DefaultModel,
		Messages:     []ChatMessage{{Role: "user", Content: "hi"}},
		Tools:        []ToolDef{{Name: "tongtou_peer", Description: "peer"}},
		IncludeUsage: true,
	}
	if err := tr.Stream(context.Background(), req, func(ev StreamEvent) error {
		text.WriteString(ev.TextDelta)
		reason.WriteString(ev.ReasoningDelta)
		if ev.Usage != nil {
			gotUsage = ev.Usage
		}
		return nil
	}); err != nil {
		t.Fatalf("Stream 1 failed: %v", err)
	}
	if text.String() != "hello world 3" || reason.String() != "step1" || gotUsage == nil || gotUsage.InputTokens != 12 {
		t.Fatalf("unexpected stream 1: text=%q reason=%q usage=%+v", text.String(), reason.String(), gotUsage)
	}

	// Second call should hit cached capability downgrade (only 1 HTTP request, not 3).
	before := calls.Load()
	text.Reset()
	if err := tr.Stream(context.Background(), req, func(ev StreamEvent) error {
		text.WriteString(ev.TextDelta)
		return nil
	}); err != nil {
		t.Fatalf("Stream 2 failed: %v", err)
	}
	if calls.Load()-before != 1 {
		t.Fatalf("expected cached downgrade (1 call), got %d calls", calls.Load()-before)
	}

	// Complete.
	resp, err := tr.Complete(context.Background(), ChatRequest{
		Provider: spec, APIKey: "secret-123", Model: spec.DefaultModel,
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil || resp.Text != "done" || resp.Reasoning != "thought" {
		t.Fatalf("Complete failed: %+v err=%v", resp, err)
	}
}

func TestAnthropicTransportStreamAndTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			if r.Header.Get("x-api-key") != "ant-key" || r.Header.Get("anthropic-version") != "2023-06-01" {
				http.Error(w, "bad headers", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-5","display_name":"Claude Sonnet 4.5"}]}`))
			return
		}
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			System   string           `json:"system"`
			Stream   bool             `json:"stream"`
			Messages []map[string]any `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.System != "sys rule" {
			http.Error(w, "missing system", http.StatusBadRequest)
			return
		}
		if !body.Stream {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"stop_reason":"end_turn","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":7,"output_tokens":3}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"usage":{"input_tokens":20,"cache_read_input_tokens":5}}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":1,"content_block":{"type":"text"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"hi"}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"tu_1","name":"tongtou_peer"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"task\":\"check\"}"}}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
		}, "\n"))
	}))
	defer srv.Close()

	spec := NormalizeProviderSpec(ProviderSpec{
		ID: "test-ant", Protocol: ProtocolAnthropicMessages, BaseURL: srv.URL,
		Auth: AuthModeXAPIKey, RequiresAPIKey: true, DefaultModel: "claude-sonnet-4-5",
	})
	tr, err := NewChatTransport(ProtocolAnthropicMessages, nil)
	if err != nil {
		t.Fatal(err)
	}
	models, err := tr.ListModels(context.Background(), spec, "ant-key")
	if err != nil || len(models) != 1 || models[0].ID != "claude-sonnet-4-5" {
		t.Fatalf("ListModels: %+v err=%v", models, err)
	}

	var text, think, finish string
	var asm ToolCallAssembler
	var usage *ChatUsage
	err = tr.Stream(context.Background(), ChatRequest{
		Provider: spec, APIKey: "ant-key", Model: "claude-sonnet-4-5", System: "sys rule",
		Messages: []ChatMessage{
			{Role: "user", Content: "go"},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "prev", Name: "tongtou_peer", Arguments: `{"task":"a"}`}}},
			{Role: "tool", ToolCallID: "prev", Content: "reply"},
		},
		Tools: []ToolDef{{Name: "tongtou_peer", Description: "peer"}},
	}, func(ev StreamEvent) error {
		text += ev.TextDelta
		think += ev.ReasoningDelta
		asm.Add(ev.ToolCallDelta)
		if ev.Usage != nil {
			usage = ev.Usage
		}
		if ev.FinishReason != "" {
			finish = ev.FinishReason
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Anthropic Stream: %v", err)
	}
	tcs := asm.Calls()
	if text != "hi" || think != "hmm" || finish != "tool_calls" || len(tcs) != 1 || tcs[0].ID != "tu_1" || tcs[0].Arguments != `{"task":"check"}` {
		t.Fatalf("unexpected output: text=%q think=%q finish=%q tcs=%+v", text, think, finish, tcs)
	}
	if usage == nil || usage.InputTokens != 20 || usage.OutputTokens != 9 || usage.CachedTokens != 5 {
		t.Fatalf("unexpected usage: %+v", usage)
	}

	resp, err := tr.Complete(context.Background(), ChatRequest{
		Provider: spec, APIKey: "ant-key", Model: "claude-sonnet-4-5", System: "sys rule",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil || resp.Text != "ok" {
		t.Fatalf("Anthropic Complete: %+v err=%v", resp, err)
	}
}

func TestOpenAIResponsesTransportStreamAndComplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["instructions"] != "be brief" {
			http.Error(w, "missing instructions", http.StatusBadRequest)
			return
		}
		if body["stream"] == false {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"resp-ok"}]}],"usage":{"input_tokens":8,"output_tokens":2}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, strings.Join([]string{
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"hel"}`,
			``,
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"lo"}`,
			``,
			`event: response.output_item.added`,
			`data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"tongtou_peer"}}`,
			``,
			`event: response.function_call_arguments.delta`,
			`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":1,"delta":"{\"task\":\"x\"}"}`,
			``,
			`event: response.completed`,
			`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":15,"output_tokens":6,"input_tokens_details":{"cached_tokens":3}}}}`,
			``,
		}, "\n"))
	}))
	defer srv.Close()

	spec := NormalizeProviderSpec(ProviderSpec{
		ID: "test-resp", Protocol: ProtocolOpenAIResponses, BaseURL: srv.URL + "/v1",
		Auth: AuthModeBearer, RequiresAPIKey: true, DefaultModel: "gpt-4.1",
	})
	tr, err := NewChatTransport(ProtocolOpenAIResponses, nil)
	if err != nil {
		t.Fatal(err)
	}
	var text string
	var asm ToolCallAssembler
	var usage *ChatUsage
	err = tr.Stream(context.Background(), ChatRequest{
		Provider: spec, APIKey: "sk-x", Model: "gpt-4.1", System: "be brief", ReasoningEffort: "high",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	}, func(ev StreamEvent) error {
		text += ev.TextDelta
		asm.Add(ev.ToolCallDelta)
		if ev.Usage != nil {
			usage = ev.Usage
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Responses Stream: %v", err)
	}
	tcs := asm.Calls()
	if text != "hello" || len(tcs) != 1 || tcs[0].ID != "call_1" || usage == nil || usage.CachedTokens != 3 {
		t.Fatalf("unexpected responses stream: text=%q tcs=%+v usage=%+v", text, tcs, usage)
	}

	resp, err := tr.Complete(context.Background(), ChatRequest{
		Provider: spec, APIKey: "sk-x", Model: "gpt-4.1", System: "be brief",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil || resp.Text != "resp-ok" {
		t.Fatalf("Responses Complete: %+v err=%v", resp, err)
	}

	// TransportSeatAdapter requires dispatcher permit.
	seat, err := NewTransportSeatAdapter(TransportSeatConfig{
		Spec:      spec,
		Model:     "gpt-4.1",
		EnvLookup: func(string) (string, bool) { return "sk-x", true },
	})
	if err != nil {
		t.Fatal(err)
	}
	env := protocol.Envelope{
		SchemaVersion: protocol.SchemaVersion, EnvelopeID: "e1", TaskID: "t1", StageID: "s1",
		FromSeat: "user", ToSeat: "author", Kind: "brief", Summary: "hello", DataClass: protocol.DataClassP2,
		CreatedAt: time.Now().UTC(),
	}
	if _, err := seat.Dispatch(context.Background(), env); !errors.Is(err, ErrDispatchPermitRequired) {
		t.Fatalf("expected ErrDispatchPermitRequired, got %v", err)
	}
}
