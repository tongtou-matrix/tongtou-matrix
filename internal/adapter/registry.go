package adapter

import (
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
)

// Registry manages built-in, subscription, and user-defined custom providers.
type Registry struct {
	mu            sync.RWMutex
	stateDir      string
	envLookup     func(string) (string, bool)
	builtins      map[string]ProviderSpec
	subscriptions map[string]ProviderSpec
	custom        map[string]ProviderSpec
	builtinOrder  []string
	subOrder      []string
}

// NewRegistry builds a Registry seeded with built-in OpenAI-compatible presets and optional subscriptions.
func NewRegistry(stateDir string, subscriptions []ProviderSpec, envLookup func(string) (string, bool)) (*Registry, error) {
	if envLookup == nil {
		envLookup = os.LookupEnv
	}
	r := &Registry{
		stateDir:      stateDir,
		envLookup:     envLookup,
		builtins:      make(map[string]ProviderSpec),
		subscriptions: make(map[string]ProviderSpec),
		custom:        make(map[string]ProviderSpec),
	}
	for _, p := range OpenAICompatPresets() {
		auth := AuthModeBearer
		if !p.RequiresAPIKey {
			auth = AuthModeNone
		}
		spec := NormalizeProviderSpec(ProviderSpec{
			ID:             p.Name,
			Label:          p.Name,
			VendorFamily:   p.Provider,
			Source:         SourceBuiltin,
			Protocol:       ProtocolOpenAIChat,
			BaseURL:        p.BaseURL,
			ModelsPath:     "/models",
			Auth:           auth,
			APIKeyEnv:      p.APIKeyEnv,
			RequiresAPIKey: p.RequiresAPIKey,
			DefaultModel:   p.DefaultModel,
		})
		r.builtins[spec.ID] = spec
		r.builtinOrder = append(r.builtinOrder, spec.ID)
	}
	for _, sub := range subscriptions {
		sub.Source = SourceSubscription
		spec := NormalizeProviderSpec(sub)
		if spec.ID == "" {
			continue
		}
		if _, exists := r.subscriptions[spec.ID]; !exists {
			r.subOrder = append(r.subOrder, spec.ID)
		}
		r.subscriptions[spec.ID] = spec
	}
	if stateDir != "" {
		if err := r.Reload(); err != nil {
			return r, err
		}
	}
	return r, nil
}

// Reload replaces the in-memory custom provider map with stateDir/providers.json.
func (r *Registry) Reload() error {
	specs, err := LoadCustomProviders(r.stateDir)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.custom = make(map[string]ProviderSpec, len(specs))
	for _, s := range specs {
		if r.isReservedLocked(s.ID) {
			continue
		}
		s.Source = SourceCustom
		s = NormalizeProviderSpec(s)
		r.custom[s.ID] = s
	}
	return nil
}

func (r *Registry) isReservedLocked(id string) bool {
	if _, ok := r.builtins[id]; ok {
		return true
	}
	_, ok := r.subscriptions[id]
	return ok
}

// IsReserved reports whether id belongs to a built-in or subscription provider.
func (r *Registry) IsReserved(id string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.isReservedLocked(strings.TrimSpace(id))
}

func (r *Registry) applyEnvOverride(s ProviderSpec) ProviderSpec {
	out := s.Clone()
	if r.envLookup == nil || out.ID == "" {
		return out
	}
	if raw, ok := r.envLookup(DefaultBaseURLEnv(out.ID)); ok {
		trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
		if trimmed != "" && validateSpecBaseURL(trimmed, out.AllowPrivateIP) == nil {
			out.BaseURL = trimmed
			if out.Source == SourceCustom {
				out.Trust = computeSpecTrust(SourceCustom, out.BaseURL)
			} else if u, err := url.Parse(out.BaseURL); err == nil {
				if isLoopbackHost(u.Hostname()) {
					out.Trust = TrustCustomLocal
				} else if !IsOfficialProviderHost(u.Hostname()) {
					out.Trust = TrustCustomRemote
				}
			}
		}
	}
	return out
}

// Get returns a provider by ID (applying runtime env overrides).
func (r *Registry) Get(id string) (ProviderSpec, bool) {
	id = strings.TrimSpace(id)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if s, ok := r.custom[id]; ok {
		return r.applyEnvOverride(s), true
	}
	if s, ok := r.subscriptions[id]; ok {
		return r.applyEnvOverride(s), true
	}
	if s, ok := r.builtins[id]; ok {
		return r.applyEnvOverride(s), true
	}
	return ProviderSpec{}, false
}

// All returns built-in, subscription, and custom providers in deterministic order.
func (r *Registry) All() []ProviderSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ProviderSpec, 0, len(r.builtins)+len(r.subscriptions)+len(r.custom))
	for _, id := range r.builtinOrder {
		out = append(out, r.applyEnvOverride(r.builtins[id]))
	}
	for _, id := range r.subOrder {
		out = append(out, r.applyEnvOverride(r.subscriptions[id]))
	}
	for _, s := range r.sortedCustomLocked() {
		out = append(out, r.applyEnvOverride(s))
	}
	return out
}

// Custom returns all user-defined custom providers sorted by ID.
func (r *Registry) Custom() []ProviderSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := r.sortedCustomLocked()
	out := make([]ProviderSpec, len(list))
	for i, s := range list {
		out[i] = r.applyEnvOverride(s)
	}
	return out
}

func (r *Registry) sortedCustomLocked() []ProviderSpec {
	out := make([]ProviderSpec, 0, len(r.custom))
	for _, s := range r.custom {
		out = append(out, s.Clone())
	}
	slices.SortFunc(out, func(a, b ProviderSpec) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Create validates, persists, and registers a new custom provider.
func (r *Registry) Create(raw ProviderSpec) (ProviderSpec, error) {
	raw.Source = SourceCustom
	spec := NormalizeProviderSpec(raw)
	if err := ValidateProviderSpec(spec); err != nil {
		return ProviderSpec{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isReservedLocked(spec.ID) {
		return ProviderSpec{}, fmt.Errorf("%w: %q conflicts with built-in provider", ErrProviderBuiltinLocked, spec.ID)
	}
	if _, exists := r.custom[spec.ID]; exists {
		return ProviderSpec{}, fmt.Errorf("%w: %q", ErrProviderExists, spec.ID)
	}
	r.custom[spec.ID] = spec
	if r.stateDir != "" {
		if err := SaveCustomProviders(r.stateDir, r.sortedCustomLocked()); err != nil {
			delete(r.custom, spec.ID)
			return ProviderSpec{}, err
		}
	}
	return r.applyEnvOverride(spec), nil
}

// Update validates, persists, and updates an existing custom provider.
func (r *Registry) Update(id string, raw ProviderSpec) (ProviderSpec, error) {
	id = strings.TrimSpace(id)
	raw.ID = id
	raw.Source = SourceCustom
	spec := NormalizeProviderSpec(raw)
	if err := ValidateProviderSpec(spec); err != nil {
		return ProviderSpec{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isReservedLocked(id) {
		return ProviderSpec{}, ErrProviderBuiltinLocked
	}
	prev, exists := r.custom[id]
	if !exists {
		return ProviderSpec{}, ErrProviderNotFound
	}
	r.custom[id] = spec
	if r.stateDir != "" {
		if err := SaveCustomProviders(r.stateDir, r.sortedCustomLocked()); err != nil {
			r.custom[id] = prev
			return ProviderSpec{}, err
		}
	}
	return r.applyEnvOverride(spec), nil
}

// Delete removes an existing custom provider and persists providers.json.
func (r *Registry) Delete(id string) error {
	id = strings.TrimSpace(id)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isReservedLocked(id) {
		return ErrProviderBuiltinLocked
	}
	prev, exists := r.custom[id]
	if !exists {
		return ErrProviderNotFound
	}
	delete(r.custom, id)
	if r.stateDir != "" {
		if err := SaveCustomProviders(r.stateDir, r.sortedCustomLocked()); err != nil {
			r.custom[id] = prev
			return err
		}
	}
	return nil
}
