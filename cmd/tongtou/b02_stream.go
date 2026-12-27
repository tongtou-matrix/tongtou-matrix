package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

type b02Scope struct {
	entry, session, id string
}

type b02ScopeKey struct{}

func b02Context(ctx context.Context, entry, session, id string) context.Context {
	return context.WithValue(ctx, b02ScopeKey{}, b02Scope{entry, session, id})
}

func b02ScopeOf(ctx context.Context) b02Scope {
	if ctx == nil {
		return b02Scope{}
	}
	s, _ := ctx.Value(b02ScopeKey{}).(b02Scope)
	return s
}

// Requests without an explicit idempotency key use the caller's original
// inputs. Never derive their identity from a new stream ID or a rotated
// provider session, both of which may change while replaying the same turn.
func b02Request(ctx context.Context, entry, session, id string, input any) context.Context {
	if id == "" {
		if in, ok := input.(streamRequest); ok {
			in.OllamaPage = "" // transient browser capability, regenerated on reload
			input = in
		}
		raw, _ := json.Marshal(input)
		id = digestHex(raw)
	}
	if session == "" {
		session = "new-" + digestHex([]byte(id))
	}
	return b02Context(ctx, entry, session, id)
}

func (a *webApp) b02Dir() string {
	if a.state != nil && a.state.dir != "" {
		return a.state.dir
	}
	if a.studio != nil {
		return a.studio.stateDir
	}
	return ""
}

// Each persisted draft batch has one set of phases. A retired ballot
// permits a separate re-signing batch without reusing old command IDs.
func (s *studioState) b02FormalContext(ctx context.Context, threadID, runID string) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if th := s.findThreadLocked(threadID); th != nil {
		for i := range th.Turns {
			if th.Turns[i].RunID == runID && th.Turns[i].Resign != nil {
				return b02Context(ctx, "formal.resign", threadID, runID)
			}
		}
	}
	return b02Context(ctx, "formal", threadID, runID)
}

func b02Phase(ctx context.Context, phase string) context.Context {
	s := b02ScopeOf(ctx)
	return b02Context(ctx, s.entry+"."+phase, s.session, s.id)
}

func b02SeatContext(ctx context.Context, spec seatExecSpec) context.Context {
	s := b02ScopeOf(ctx)
	if s.entry == "" {
		s.entry, s.session = "seat", spec.ThreadID
	}
	if s.id != "" {
		s.id += ":" + spec.Role
	}
	return b02Context(ctx, s.entry, s.session, s.id)
}

func (a *webApp) b02HTTP(ctx context.Context, endpoint string, payload []byte, round int) b02Effect {
	s := b02ScopeOf(ctx)
	if s.entry == "" {
		s.entry = "gateway"
	}
	if round != 0 {
		s.entry = fmt.Sprintf("%s.http.%d", s.entry, round)
	}
	return b02Effect{Dir: a.b02Dir(), Session: s.session, Entry: s.entry,
		ID: s.id, Target: endpoint, Payload: payload}
}

// Exclude live capabilities, temporary attachment names and process handles.
// Bind the full original prompt bytes, not a shortened display summary.
func b02StreamEffect(ctx context.Context, spec seatExecSpec, bin string) b02Effect {
	s := b02ScopeOf(ctx)
	if s.entry == "" {
		s.entry, s.session = "cli", spec.ThreadID
	}
	return b02Effect{Dir: spec.stateDir, Session: s.session, Entry: s.entry, ID: s.id, Target: spec.Route,
		Payload: struct {
			Command, Role, Model, Effort, ProviderSession, Permission, WorkDir, Locale string
			Child, Direct, Tools, Bridge, Alone                                        bool
			Prompt                                                                     []byte
			History                                                                    []chatMessage
		}{bin, spec.Role, spec.Model, spec.Effort, spec.SessionID, spec.Permission, spec.WorkDir, spec.Locale,
			spec.PeerChild, spec.DirectChat, spec.PeerTool != nil, hasPeerBridgeEnv(spec.ExtraEnv), spec.leadAlone,
			[]byte(buildCLIFullPrompt(spec)), spec.History}}
}

func b02Stream(ctx context.Context, e b02Effect, emit deltaFunc, run func(deltaFunc) error) error {
	return b02Dispatch(e, func() (b02Result, error) {
		var mu sync.Mutex
		hash := sha256.New()
		var sample string
		answered := false
		err := run(func(part string, reason bool) {
			if !reason {
				mu.Lock()
				text := strings.TrimSpace(part)
				if len(text) > 16-len(sample) {
					answered = true
				} else {
					sample += text
				}
				hash.Write([]byte(part))
				mu.Unlock()
			}
			emit(part, reason)
		})
		if err != nil {
			return b02Result{}, err
		}
		if ctx.Err() != nil {
			return b02Result{}, ctx.Err()
		}
		mu.Lock()
		defer mu.Unlock()
		if !answered && !b02Answer(sample) {
			return b02Result{}, errors.New("missing final response")
		}
		return b02Result{Verified: true, Evidence: fmt.Sprintf("answer.sha256=%x", hash.Sum(nil))}, nil
	})
}
