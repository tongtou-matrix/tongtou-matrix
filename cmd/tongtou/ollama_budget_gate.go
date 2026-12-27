package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

// All run/review commits are batches, including one-seat and non-TTY runs.
// A preview ID authorizes the batch but never acknowledges truncation.
func (s *runSession) checkLocalBatch(ctx context.Context, b *runBatch, result *runResult, card runPreview) bool {
	for i, p := range card.Plans {
		result.Seats[i] = runSeatResult{Role: p.Role, Route: p.Route, Model: p.Model, Phase: "rejected"}
	}
	for i, p := range card.Plans {
		if p.Route != "local:ollama" {
			continue
		}
		body, err := adapter.OllamaEnvelope(p.Model, b.requests[i].Envelope)
		if err != nil {
			result.Warning = "OLLAMA_INVALID_PAYLOAD"
			return false
		}
		budget, err := gateOllamaDispatch(ctx, s.listenAddr, p.Model, body)
		seat := &result.Seats[i]
		seat.Window = &budget
		if err != nil {
			seat.ErrorCode, seat.Guidance = budget.Code, err.Error()
			return false
		}
	}
	return true
}

func gateOllamaDispatch(ctx context.Context, self, model string, body []byte) (adapter.WindowBudget, error) {
	p, _ := adapter.LookupOpenAICompatPreset("ollama")
	client, err := newGatewayClient(p.BaseURL, true, self)
	if err != nil {
		b := adapter.WindowBudget{Code: adapter.OllamaUnknown, OllamaWindow: adapter.OllamaWindow{Reason: "gateway_blocked"}}
		return b, &adapter.OllamaError{Budget: b}
	}
	return adapter.CheckOllamaRound(ctx, client, model, body, nil)
}

func openAIWire(model, effort string, msgs []map[string]any, tools, local bool) ([]byte, error) {
	req := map[string]any{"model": model, "messages": msgs, "stream": true}
	if local {
		req["max_tokens"] = adapter.OllamaOutputReserve
	}
	if tools {
		req["tools"] = peerToolSchemaDefinition()
	}
	if strings.HasPrefix(model, "o3") || strings.HasPrefix(model, "o4") || strings.HasPrefix(model, "grok-4") {
		if eff := validEffort(effort); eff == "low" || eff == "medium" || eff == "high" {
			req["reasoning_effort"] = eff
		}
	}
	return json.Marshal(req)
}

func openAIMessages(spec seatExecSpec, scrub func(string) string) []map[string]any {
	msgs := make([]map[string]any, 0, len(spec.History)+6)
	if spec.System != "" || spec.MeshLine != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": scrub(stripNativeToolHint(spec.System))})
	}
	for _, h := range spec.History {
		msgs = append(msgs, map[string]any{"role": h.Role, "content": scrub(h.Content)})
	}
	return append(msgs, map[string]any{"role": "user", "content": scrub(spec.Prompt)})
}

type streamInputs struct {
	threadID, workDir, normWorkDir, permission, mode, locale, prompt string
	flagship                                                         bool
	thread                                                           *studioThread
	history                                                          map[string][]chatMessage
	models                                                           map[string]studioModel
	bridge                                                           *peerBridgeSession
}

func (a *webApp) streamSpecs(in streamRequest, x streamInputs) []seatExecSpec {
	if x.thread != nil && x.normWorkDir != "" && x.thread.Worktree != "" && normalizeWorktreeLockKey(x.thread.Worktree) != x.normWorkDir {
		x.thread = nil
	}
	specs := make([]seatExecSpec, len(in.Seats))
	for i, seat := range in.Seats {
		m := x.models[seat.Route]
		perm := capabilityAwarePermission(x.permission, seat.Route, len(in.Seats), i, seat.Role)
		perm = bridgeEffectivePermission(x.bridge, seat.Route, seat.Role, perm)
		direct := singleSeatDirectChat(in, x.bridge, seat.Route, perm)
		prompt := a.studio.consumeSwapBrief(x.threadID, seat.Role) + prependLifecycleContext(x.thread, seat.Role, x.prompt)
		system := roleSystemPromptForSeat(seat.Role, seat.Route, x.mode, perm, x.locale, x.flagship)
		if direct {
			system = directChatSystemPrompt(seat.Route, perm, x.locale)
		}
		specs[i] = seatExecSpec{
			PureCollab: in.PureCollab,
			ThreadID:   x.threadID, Role: seat.Role, Route: seat.Route, Model: normalizeModelChoice(seat.Model, m.ActiveModel),
			Effort: normalizeModelChoice(seat.Effort, m.DefaultEffort), Permission: perm, WorkDir: x.workDir, Locale: x.locale,
			System: system, DirectChat: direct, leadAlone: len(in.Seats) == 1 && seat.Role == "lead",
			Prompt: prompt, History: x.history[seat.Role],
		}
	}
	return specs
}

// Preflight the complete draft including structured response instructions.
// Each actual POST (including continuations) checks again.
func (a *webApp) checkStreamBatch(ctx context.Context, specs []seatExecSpec) error {
	if len(specs) < 2 {
		return nil
	}
	for _, spec := range specs {
		if spec.Route != "local:ollama" {
			continue
		}
		msgs := openAIMessages(spec, a.studio.scrubLocalText)
		raw, err := openAIWire(spec.Model, spec.Effort, msgs, false, true)
		if err != nil {
			return err
		}
		if _, err = gateOllamaDispatch(ctx, a.listenAddr, spec.Model, raw); err != nil {
			return err
		}
	}
	return nil
}

func (a *webApp) checkBriefBatch(ctx context.Context, requests []briefSeatDispatch) string {
	for _, req := range requests {
		msgs, err := a.verifiedBriefMessages(req)
		if err != nil {
			return "final_byte_redaction_failed"
		}
		if req.Route != "local:ollama" {
			continue
		}
		raw, err := openAIWire(req.Model, req.Effort, msgs, false, true)
		if err != nil {
			return adapter.OllamaInvalid
		}
		if b, err := gateOllamaDispatch(ctx, a.listenAddr, req.Model, raw); err != nil {
			if b.Code != "" {
				return b.Code
			}
			return "dispatch_stopped"
		}
	}
	return ""
}

func ollamaCode(err error) string {
	if gate, ok := errors.AsType[*adapter.OllamaError](err); ok {
		return gate.Budget.Code
	}
	return ""
}

type ollamaChallenges struct {
	mu      sync.Mutex
	pending map[string]ollamaChallenge
}

type ollamaChallenge struct {
	page  string
	ctx   context.Context
	reply chan bool
}

// The stream holds the frozen body on its own stack. This table holds only
// one-shot replies scoped to that stream, never prompt text or future grants.
func (a *webApp) ollamaPrompt(in streamRequest, sse *sseWriter, execID string) adapter.OllamaConfirm {
	if len(in.Seats) != 1 || in.Seats[0].Route != "local:ollama" || len(in.OllamaPage) != 36 ||
		in.Pipeline != "" && in.Pipeline != "blind" {
		return nil
	}
	return func(ctx context.Context, b adapter.WindowBudget) bool {
		id := rand.Text()
		c := ollamaChallenge{in.OllamaPage, ctx, make(chan bool, 1)}
		g := &a.ollama
		g.mu.Lock()
		if g.pending == nil {
			g.pending = make(map[string]ollamaChallenge)
		}
		g.pending[id] = c
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			delete(g.pending, id)
			g.mu.Unlock()
		}()
		sse.send("window_budget", map[string]any{
			"challenge_id": id, "exec_id": execID, "budget": b, "warning": b.Warning(),
		})
		select {
		case <-ctx.Done():
			return false
		case accept := <-c.reply:
			return accept && ctx.Err() == nil
		}
	}
}

func (a *webApp) serveOllamaConfirm(w http.ResponseWriter, r *http.Request) {
	if !a.allowAutonomousWrite(w, r) {
		return
	}
	var in struct {
		ChallengeID string `json:"challenge_id"`
		Page        string `json:"page"`
		Accept      *bool  `json:"accept"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	g := &a.ollama
	g.mu.Lock()
	c, ok := g.pending[in.ChallengeID]
	if !ok || in.Accept == nil || c.page != in.Page || webOwner(c.ctx) != webOwner(r.Context()) || c.ctx.Err() != nil || time.Until(deadlineOf(c.ctx)) <= 0 {
		g.mu.Unlock()
		http.Error(w, "OLLAMA_CONFIRMATION_EXPIRED", http.StatusConflict)
		return
	}
	delete(g.pending, in.ChallengeID)
	c.reply <- *in.Accept
	g.mu.Unlock()
	jsonReply(w, map[string]bool{"ok": true})
}

func deadlineOf(ctx context.Context) time.Time {
	deadline, _ := ctx.Deadline()
	return deadline
}
