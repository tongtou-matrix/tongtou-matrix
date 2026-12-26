package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var (
	errRunConflict = errors.New("preview mismatch, expired or consumed; preview again")
	errRunDenied   = errors.New("route unavailable: metered routes require --allow-metered, rates.json and a provider key")
	errRunInvalid  = errors.New("invalid run request or unsafe text; the sanitized prompt must fit 4096 bytes")
	errRunState    = errors.New("local run state unavailable; check history before issuing another request")
	modelName      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`)
)

type runSeat struct {
	Route string `json:"route"`
	Model string `json:"model,omitempty"`
}

type runInput struct {
	Prompt     string    `json:"prompt"`
	Route      string    `json:"route,omitempty"`
	Model      string    `json:"model,omitempty"`
	Seats      []runSeat `json:"seats,omitempty"`
	Transcript bool      `json:"transcript"`
}

type runPlan struct {
	catalogRoute
	Budget      int64  `json:"budget_micro_usd"`
	Role        string `json:"role"`
	Prefix      string `json:"prompt_prefix,omitempty"`
	SHA         string `json:"outbound_sha256"`
	fingerprint string
}

type runPreview struct {
	ID           string    `json:"preview_id"`
	Expires      time.Time `json:"expires_at"`
	Clean        string    `json:"redacted_prompt"`
	Changed      bool      `json:"changed"`
	SHA          string    `json:"prompt_sha256"`
	Plans        []runPlan `json:"seats"`
	Transcript   bool      `json:"transcript"`
	OfficialPass bool      `json:"official_pass"`
	BudgetNotice string    `json:"budget_notice,omitempty"`
}

// Tickets retain digests only. Neither prompt nor credentials are cached.
type runTicket struct {
	owner       [32]byte
	input, plan string
	expires     time.Time
}

type sealedCandidate struct {
	data    []byte
	expires time.Time
}

type runSession struct {
	listenAddr   string
	state        *localState
	allowMetered bool
	factory      func(runPlan) (adapter.SeatAdapter, error)
	mu           sync.Mutex
	tickets      map[string]runTicket
	results      map[string]sealedCandidate
}

func newRunSession(state *localState, allowMetered bool) *runSession {
	return &runSession{state: state, allowMetered: allowMetered, factory: makeRunAdapter,
		tickets: make(map[string]runTicket), results: make(map[string]sealedCandidate)}
}

func (s *runSession) expire(now time.Time) {
	maps.DeleteFunc(s.tickets, func(_ string, t runTicket) bool { return !now.Before(t.expires) })
	maps.DeleteFunc(s.results, func(_ string, r sealedCandidate) bool { return !now.Before(r.expires) })
}

func runDigest(v any) string {
	raw, _ := json.Marshal(v) // caller supplies JSON scalars, structs and slices only
	return digestHex(raw)
}

func maskRunText(text string) (string, error) {
	if !utf8.ValidString(text) || len(text) > 256<<10 {
		return "", errRunInvalid
	}
	clean, err := cleanWebLog(text)
	if err != nil {
		return "", errRunInvalid
	}
	// A classification marker can apply to the entire document. Withhold
	// the whole text if ordinary masking cannot establish a safe result.
	if redact.ClassifyFragments([]string{text}, nil) == protocol.DataClassP3 {
		clean = "[REDACTED]"
	}
	if redact.VerifyCleanMixedText([]byte(clean)) != nil {
		return "", errRunInvalid
	}
	return clean, nil
}

func cleanRunText(text string) (string, error) {
	clean, err := maskRunText(text)
	if err != nil {
		return "", err
	}
	clean = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(clean)
	if strings.TrimSpace(clean) == "" || strings.IndexFunc(clean, unicode.IsControl) >= 0 ||
		len(clean) > protocol.MaxSummaryBytes || redact.VerifyCleanMixedText([]byte(clean)) != nil {
		return "", errRunInvalid
	}
	return clean, nil
}

func selectPlan(rows []catalogRoute, seat runSeat) (runPlan, error) {
	for _, r := range rows {
		if r.Route != seat.Route {
			continue
		}
		if seat.Model != "" && seat.Model != r.Model {
			// User-supplied models may not inherit another model's metered rates.
			if r.Route != "local:ollama" || !modelName.MatchString(seat.Model) || redact.VerifyCleanMixedText([]byte(seat.Model)) != nil {
				return runPlan{}, errRunInvalid
			}
			r.Model = seat.Model
		}
		p := runPlan{catalogRoute: r}
		if r.Env != "" {
			p.fingerprint = adapter.CredentialFingerprint(os.Getenv(r.Env))
		}
		if r.Rate != nil {
			// The dispatcher enforces a local reservation, not a provider-side limit.
			ceil := func(tokens, price int64) int64 { return (tokens*price + 999999) / 1000000 }
			p.Budget = max(1, ceil(protocol.MaxSummaryBytes+256, r.Rate.Prompt)+ceil(1024, r.Rate.Completion))
		}
		return p, nil
	}
	return runPlan{}, errRunInvalid
}

func (s *runSession) plan(in runInput) (runPreview, error) {
	seats := in.Seats
	if seats == nil {
		seats = []runSeat{{in.Route, in.Model}}
	} else if in.Route != "" || in.Model != "" {
		return runPreview{}, errRunInvalid
	}
	if len(seats) != 1 && len(seats) != 3 && len(seats) != 4 {
		return runPreview{}, errRunInvalid
	}
	clean, err := cleanRunText(in.Prompt)
	if err != nil {
		return runPreview{}, err
	}
	card := runPreview{Clean: clean, Changed: clean != in.Prompt, SHA: digestHex([]byte(clean)), Transcript: in.Transcript}
	rows := s.catalog()
	for i, seat := range seats {
		p, err := selectPlan(rows, seat)
		if err != nil {
			return runPreview{}, err
		}
		p.Role = []string{"author", "reviewer_a", "reviewer_b", "blade"}[i]
		if len(seats) > 1 {
			p.Prefix = []string{"Draft a response to this brief: ", "Review this brief for correctness and omissions: ", "Review this brief for risks and edge cases: ", "Challenge the assumptions in this brief: "}[i]
		}
		outbound := p.Prefix + card.Clean
		if len(outbound) > protocol.MaxSummaryBytes || redact.VerifyCleanMixedText([]byte(outbound)) != nil {
			return runPreview{}, errRunInvalid
		}
		p.SHA = digestHex([]byte(outbound))
		if p.Cost == "metered" {
			card.BudgetNotice = "Local reservation for 4352 input and 1024 output tokens per metered seat. Provider charges may exceed this estimate."
		}
		card.Plans = append(card.Plans, p)
	}
	return card, nil
}

// Bind provider key rotation without exposing fingerprints to clients.
func planDigest(card runPreview) string {
	keys := make([]string, len(card.Plans))
	for i, p := range card.Plans {
		keys[i] = p.fingerprint
	}
	return runDigest([]any{card, keys})
}

func (s *runSession) preview(ctx context.Context, in runInput) (runPreview, error) {
	card, err := s.plan(in)
	if err != nil {
		return runPreview{}, err
	}
	t := runTicket{owner: webOwner(ctx), input: runDigest(in), plan: planDigest(card), expires: time.Now().Add(120 * time.Second)}
	card.ID, card.Expires = rand.Text(), t.expires
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire(time.Now())
	if len(s.tickets) >= 128 {
		return runPreview{}, errRunState
	}
	s.tickets[card.ID] = t
	return card, nil
}

func (s *runSession) consume(ctx context.Context, id string, confirm bool, in runInput) (runPreview, error) {
	s.mu.Lock()
	ticket, ok := s.tickets[id]
	if ok && ticket.owner != webOwner(ctx) {
		s.mu.Unlock()
		return runPreview{}, errRunConflict
	}
	delete(s.tickets, id)
	s.mu.Unlock()
	if !ok || !confirm || !time.Now().Before(ticket.expires) || ticket.input != runDigest(in) {
		return runPreview{}, errRunConflict
	}
	card, err := s.plan(in)
	if err != nil || ticket.plan != planDigest(card) || !time.Now().Before(ticket.expires) {
		return runPreview{}, errRunConflict
	}
	for _, p := range card.Plans {
		if p.Transport == adapter.TransportOfficialCLI {
			return runPreview{}, adapter.ErrCLISandboxRequired
		}
		if !p.Runnable {
			return runPreview{}, errRunDenied
		}
	}
	// Retain the consumed, owner-bound authorization as the stable identity
	// of this batch. A second explicit confirmation is a separate effect.
	card.ID = id
	return card, nil
}

func (s *runSession) commit(ctx context.Context, id string, confirm bool, in runInput) (runResult, error) {
	card, err := s.consume(ctx, id, confirm, in)
	if err != nil {
		return runResult{}, err
	}
	if _, err := s.state.audit.VerifyAuditChain(); err != nil {
		return runResult{}, errRunState
	}
	result, err := s.execute(ctx, card)
	if err != nil {
		return runResult{}, err
	}
	if result.Complete {
		data, err := json.Marshal(result)
		if err != nil {
			return result, errRunState
		}
		s.mu.Lock()
		s.expire(time.Now())
		if len(s.results) >= 128 {
			var oldest string
			for k, v := range s.results {
				if oldest == "" || v.expires.Before(s.results[oldest].expires) {
					oldest = k
				}
			}
			delete(s.results, oldest)
		}
		s.results[result.ID] = sealedCandidate{data, time.Now().Add(time.Hour)}
		s.mu.Unlock()
	}
	return result, nil
}

func (s *runSession) peek(id string) ([]byte, bool) {
	s.mu.Lock()
	s.expire(time.Now())
	candidate, ok := s.results[id]
	s.mu.Unlock()
	if !ok {
		return nil, false
	}
	return candidate.data, true
}

func (s *runSession) seal(id string) (any, error) {
	s.mu.Lock()
	s.expire(time.Now())
	candidate, ok := s.results[id]
	s.mu.Unlock()
	if !ok {
		return nil, errRunConflict
	}
	return sealEvidence(s.state, candidate.data)
}
