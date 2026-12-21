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
	"net/url"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func gatewayChatOnly(locale string) string {
	if locale == "zh-CN" {
		return "本席仅支持只读对话，无法调用工具或向队友派发任务。"
	}
	return "Read-only chat. Tools and peer dispatch are unavailable."
}

func gatewayRedactKey(text, key string) string {
	if key == "" {
		return text
	}
	text = strings.ReplaceAll(text, key, "[REDACTED]")
	return strings.ReplaceAll(text, url.QueryEscape(key), "[REDACTED]")
}

// A gateway can echo its request header across several SSE frames. Keep
// only possible key prefixes, independently for reasoning and answer text.
func gatewayDeltas(key string, emit deltaFunc) (deltaFunc, func()) {
	pending := map[bool]string{}
	secrets := []string{key, url.QueryEscape(key)}
	stream := func(chunk string, reason bool) {
		text := gatewayRedactKey(pending[reason]+chunk, key)
		keep := 0
		for _, sec := range secrets {
			for n := min(len(text), len(sec)-1); n > keep; n-- {
				if strings.HasSuffix(text, sec[:n]) {
					keep = n
					break
				}
			}
		}
		pending[reason] = text[len(text)-keep:]
		if keep < len(text) {
			emit(text[:len(text)-keep], reason)
		}
	}
	return stream, func() {
		for _, reason := range []bool{true, false} {
			if tail := pending[reason]; tail != "" {
				emit(tail, reason)
			}
		}
	}
}

func (a *webApp) runCustomGateway(ctx context.Context, g customGateway, key string, spec seatExecSpec, emit deltaFunc) error {
	if key == "" && !g.AllowLocalHTTP {
		return errors.New("custom gateway API key not configured")
	}
	spec.Model = normalizeModelChoice(spec.Model, g.Model)
	if spec.Model == gatewayModelChoice(g.Model) {
		spec.Model = g.Model
	}
	if !modelName.MatchString(spec.Model) || spec.Model != g.Model {
		return errors.New("invalid custom gateway model")
	}
	spec.Permission = "read_only"
	stream, flush := gatewayDeltas(key, emit)
	defer flush()
	var err error
	switch g.Protocol {
	case gatewayOpenAI:
		err = a.runOpenAI(ctx, g.preset(), key, spec, stream)
	case gatewayAnthropic:
		spec.PeerTool = nil
		err = a.runAnthropic(ctx, g, key, spec, stream)
	default:
		return errors.New("unknown gateway protocol")
	}
	if err == nil || errors.Is(err, redact.ErrRedactionFailed) {
		return err
	}
	if errors.Is(err, adapter.ErrRelaySSRFBlocked) {
		return adapter.ErrRelaySSRFBlocked
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New(a.studio.scrubText(gatewayRedactKey(err.Error(), key)))
}

func (a *webApp) anthropicPayload(spec seatExecSpec, key string) ([]byte, error) {
	scrub := func(text string) string {
		return a.studio.scrubText(gatewayRedactKey(text, key))
	}
	messages := make([]chatMessage, 0, len(spec.History)+1)
	for _, msg := range spec.History {
		if msg.Role == "user" || msg.Role == "assistant" {
			messages = append(messages, chatMessage{Role: msg.Role, Content: scrub(msg.Content)})
		}
	}
	messages = append(messages, chatMessage{Role: "user", Content: scrub(spec.Prompt)})
	body := map[string]any{
		"model": spec.Model, "messages": messages, "stream": true, "max_tokens": 4096,
	}
	system := stripNativeToolHint(spec.System)
	if spec.MeshLine != "" {
		// Never forward an inherited tool hint into this chat-only protocol.
		system += "\n" + gatewayChatOnly(spec.Locale)
	}
	if system != "" {
		body["system"] = scrub(system)
	}
	payload, err := json.Marshal(body)
	if err != nil || redact.VerifyCleanFinalBytes(payload) != nil {
		return nil, redact.ErrRedactionFailed
	}
	return payload, nil
}

func (a *webApp) runAnthropic(ctx context.Context, g customGateway, key string, spec seatExecSpec, emit deltaFunc) error {
	endpoint := strings.TrimRight(g.BaseURL, "/")
	if !strings.HasSuffix(endpoint, "/v1") {
		endpoint += "/v1"
	}
	endpoint += "/messages"
	client, err := newGatewayClient(endpoint, g.AllowLocalHTTP, a.listenAddr)
	if err != nil {
		return err
	}
	payload, err := a.anthropicPayload(spec, key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("anthropic-version", "2023-06-01")
	if key != "" {
		req.Header.Set("x-api-key", key)
	}
	if !a.studio.gatewayStillActive(g.preset(), key) {
		return errGatewayChanged
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	observeResponse(ctx, resp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Anthropic gateway HTTP %d", resp.StatusCode)
	}
	return parseAnthropicSSEStream(resp.Body, emit, spec.OnUsage)
}

type anthropicBlock struct {
	Type       string `json:"type"`
	Text       string `json:"text"`
	Thinking   string `json:"thinking"`
	StopReason string `json:"stop_reason"`
}

type anthropicEvent struct {
	Type    string `json:"type"`
	Message struct {
		Usage map[string]json.RawMessage `json:"usage"`
	} `json:"message"`
	Usage map[string]json.RawMessage `json:"usage"`
	Delta anthropicBlock             `json:"delta"`
	Block anthropicBlock             `json:"content_block"`
}

type anthropicStream struct {
	emit     deltaFunc
	onUsage  func(seatUsage)
	usage    map[string]json.RawMessage
	answered bool
}

// Usage deltas are cumulative. Preserve input/cache counters when the
// provider sends only output_tokens on the final message_delta.
func (s *anthropicStream) updateUsage(delta map[string]json.RawMessage) {
	if len(delta) == 0 || s.onUsage == nil {
		return
	}
	for _, k := range []string{"input_tokens", "cache_creation_input_tokens", "cache_read_input_tokens", "output_tokens"} {
		if value, ok := delta[k]; ok {
			s.usage[k] = value
		}
	}
	raw, _ := json.Marshal(s.usage)
	if u, ok := parseClaudeUsageRaw(raw); ok {
		s.onUsage(u)
	}
}

func (s *anthropicStream) apply(ev anthropicEvent) error {
	switch ev.Type {
	case "error":
		return errors.New("Anthropic gateway reported a stream error")
	case "message_start":
		s.updateUsage(ev.Message.Usage)
	case "message_delta":
		s.updateUsage(ev.Usage)
		switch ev.Delta.StopReason {
		case "", "end_turn", "stop_sequence":
		default:
			return errors.New("Anthropic response did not finish normally")
		}
	case "content_block_start", "content_block_delta":
		b := ev.Delta
		if ev.Type == "content_block_start" {
			b = ev.Block
		}
		switch b.Type {
		case "text", "text_delta":
			if b.Text != "" {
				s.answered = s.answered || strings.TrimSpace(b.Text) != ""
				s.emit(b.Text, false)
			}
		case "thinking", "thinking_delta":
			if b.Thinking != "" {
				s.emit(b.Thinking, true)
			}
		case "tool_use", "server_tool_use", "input_json_delta":
			return errors.New("Anthropic gateway returned a tool request in chat-only mode")
		}
	}
	return nil
}

func parseAnthropicSSEStream(body io.Reader, emit deltaFunc, onUsage func(seatUsage)) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	s := anthropicStream{emit: emit, onUsage: onUsage, usage: make(map[string]json.RawMessage)}
	var event string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if name, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(name)
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok || strings.TrimSpace(data) == "" {
			continue
		}
		var ev anthropicEvent
		if json.Unmarshal([]byte(data), &ev) != nil || event != "" && ev.Type != "" && ev.Type != event {
			return errors.New("malformed Anthropic SSE frame")
		}
		if ev.Type == "" {
			ev.Type = event
		}
		event = ""
		if ev.Type == "message_stop" {
			if !s.answered {
				return errors.New("Anthropic gateway returned no final answer text")
			}
			return nil
		}
		if err := s.apply(ev); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return errors.New("incomplete Anthropic stream (missing message_stop)")
}
