package adapter

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func compatClient(cfg OpenAICompatConfig) (HTTPDoer, error) {
	if cfg.Provider != "ollama" {
		return hardenedClientWithFixture(cfg.Client, cfg.Timeout, cfg.allowLoopbackFixture)
	}
	preset, _ := LookupOpenAICompatPreset("ollama")
	if cfg.BaseURL != preset.BaseURL || !cfg.ZeroCostLocal || cfg.RequiresAPIKey || cfg.Client != nil ||
		cfg.ControlledProxyURL != "" || cfg.ControlledProxyToken != "" {
		return nil, ErrRelaySSRFBlocked
	}
	return NewHardenedGatewayClient(preset.BaseURL, true, "")
}

func OllamaEnvelope(model string, env protocol.Envelope) ([]byte, error) {
	return json.Marshal(map[string]any{
		"model": model, "max_tokens": OllamaOutputReserve,
		"messages": []map[string]string{{"role": "user", "content": env.Summary}},
		"metadata": map[string]string{"stage_id": env.StageID},
	})
}

type localRoundKey struct{}
type localRound struct {
	owner    *OpenAICompatAdapter
	env      protocol.Envelope
	body     []byte
	budget   WindowBudget
	deadline time.Time
	used     atomic.Bool
}

// Check before the dispatch ledger is touched. Only the authorized dispatch
// for this exact envelope can consume the checked bytes.
func (a *OpenAICompatAdapter) preflightLocal(ctx context.Context, env protocol.Envelope) (context.Context, error) {
	if a.cfg.Provider != "ollama" {
		return ctx, nil
	}
	body, err := OllamaEnvelope(a.cfg.Model, env)
	if err != nil {
		return ctx, err
	}
	budget, err := CheckOllamaRound(ctx, a.client, a.cfg.Model, body, nil)
	if err != nil {
		return ctx, err
	}
	round := &localRound{owner: a, env: env, body: body, budget: budget, deadline: time.Now().Add(2 * time.Second)}
	return context.WithValue(ctx, localRoundKey{}, round), nil
}

func (a *OpenAICompatAdapter) localBody(ctx context.Context, env protocol.Envelope) ([]byte, error) {
	round, _ := ctx.Value(localRoundKey{}).(*localRound)
	if round == nil || round.owner != a || round.env != env || !round.used.CompareAndSwap(false, true) {
		return nil, ErrDispatchPermitRequired
	}
	if probeOllama(ctx, a.client, a.cfg.Model) != round.budget.OllamaWindow || !time.Now().Before(round.deadline) {
		b := round.budget
		b.Code = OllamaChanged
		return nil, &OllamaError{Budget: b}
	}
	return round.body, nil
}

func completeLocalReply(r openAIResponse) bool {
	if len(r.Choices) != 1 || r.Choices[0].FinishReason != "stop" ||
		len(r.Choices[0].Message.Content) > protocol.MaxSummaryBytes {
		return false
	}
	if r.Usage == nil {
		return true
	}
	p, c := r.Usage.PromptTokens, r.Usage.CompletionTokens
	return (p == nil || *p > 0) && (c == nil || *c >= 0 && *c < OllamaOutputReserve)
}
