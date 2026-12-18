package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func (s *studioState) initRegistry() {
	subs := make([]adapter.ProviderSpec, 0, len(subscriptionSpecs))
	for _, sp := range subscriptionSpecs {
		subs = append(subs, adapter.ProviderSpec{
			ID:             sp.preset.Name,
			Label:          sp.label,
			VendorFamily:   sp.preset.Provider,
			Source:         adapter.SourceSubscription,
			Protocol:       adapter.ProtocolOpenAIChat,
			BaseURL:        sp.preset.BaseURL,
			ModelsPath:     "/models",
			Auth:           adapter.AuthModeBearer,
			APIKeyEnv:      sp.preset.APIKeyEnv,
			RequiresAPIKey: sp.preset.RequiresAPIKey,
			DefaultModel:   sp.preset.DefaultModel,
		})
	}
	reg, err := adapter.NewRegistry(s.stateDir, subs, os.LookupEnv)
	if reg == nil {
		reg, _ = adapter.NewRegistry("", subs, os.LookupEnv)
	}
	_ = err
	s.registry = reg
}

func (s *studioState) allProviderSpecs() []adapter.ProviderSpec {
	if s != nil && s.registry != nil {
		return s.registry.All()
	}
	presets := allStudioHTTPPresets()
	out := make([]adapter.ProviderSpec, 0, len(presets))
	for _, p := range presets {
		out = append(out, adapter.NormalizeProviderSpec(adapter.ProviderSpec{
			ID: p.Name, Label: p.Name, VendorFamily: p.Provider,
			Source: adapter.SourceBuiltin, Protocol: adapter.ProtocolOpenAIChat,
			BaseURL: p.BaseURL, APIKeyEnv: p.APIKeyEnv, RequiresAPIKey: p.RequiresAPIKey,
			DefaultModel: p.DefaultModel,
		}))
	}
	return out
}

func (s *studioState) lookupSpec(id string) (adapter.ProviderSpec, bool) {
	id = strings.TrimSpace(id)
	if s != nil && s.registry != nil {
		if sp, ok := s.registry.Get(id); ok {
			return sp, true
		}
	}
	if p, ok := lookupStudioHTTPPreset(id); ok {
		return adapter.NormalizeProviderSpec(adapter.ProviderSpec{
			ID: p.Name, Label: p.Name, VendorFamily: p.Provider,
			Source: adapter.SourceBuiltin, Protocol: adapter.ProtocolOpenAIChat,
			BaseURL: p.BaseURL, APIKeyEnv: p.APIKeyEnv, RequiresAPIKey: p.RequiresAPIKey,
			DefaultModel: p.DefaultModel,
		}), true
	}
	return adapter.ProviderSpec{}, false
}

func (s *studioState) hasProvider(id string) bool {
	_, ok := s.lookupSpec(id)
	return ok
}

func (s *studioState) lookupSpecKey(spec adapter.ProviderSpec) (key, source, model string) {
	s.mu.RLock()
	c, ok := s.creds[spec.ID]
	s.mu.RUnlock()
	model = spec.DefaultModel
	if ok && c.model != "" {
		model = c.model
	}
	if ok && c.apiKey != "" {
		if c.inKeychain {
			return c.apiKey, "keychain", model
		}
		return c.apiKey, "session", model
	}
	if spec.APIKeyEnv != "" {
		if v, exists := os.LookupEnv(spec.APIKeyEnv); exists {
			v = strings.TrimSpace(v)
			if v != "" && !strings.ContainsAny(v, " \t\n\r") {
				return v, "env", model
			}
		}
	}
	return "", "", model
}

func (s *studioState) customStudioModels() []studioModel {
	if s == nil || s.registry == nil {
		return nil
	}
	customs := s.registry.Custom()
	if len(customs) == 0 {
		return nil
	}
	out := make([]studioModel, 0, len(customs))
	for _, sp := range customs {
		u, _ := url.Parse(sp.BaseURL)
		host := ""
		if u != nil {
			host = u.Host
		}
		key, src, active := s.lookupSpecKey(sp)
		defModel := sp.DefaultModel
		if defModel == "" && len(sp.Models) > 0 {
			defModel = sp.Models[0].ID
		}
		if active == "" {
			active = defModel
		}
		variants := make([]studioModelVariant, 0, len(sp.Models)+1)
		seen := map[string]bool{}
		if defModel != "" {
			variants = append(variants, studioModelVariant{ID: defModel, Label: defModel, Default: true})
			seen[defModel] = true
		}
		for _, ms := range sp.Models {
			if seen[ms.ID] {
				continue
			}
			lbl := ms.Label
			if lbl == "" {
				lbl = ms.ID
			}
			variants = append(variants, studioModelVariant{ID: ms.ID, Label: lbl})
			seen[ms.ID] = true
		}
		if active != "" && !seen[active] {
			variants = append(variants, studioModelVariant{ID: active, Label: active})
		}
		ready := !sp.RequiresAPIKey || key != ""
		if !sp.RequiresAPIKey && src == "" && sp.Trust == adapter.TrustCustomLocal {
			src = "local"
		}
		vendor := sp.VendorFamily
		if vendor == "" {
			vendor = sp.Label
		}
		out = append(out, studioModel{
			Route:          adapter.RouteForSpec(sp),
			Name:           sp.ID,
			Label:          sp.Label,
			Group:          "custom",
			Provider:       adapter.InferVendorFamily(sp, active),
			Vendor:         vendor,
			VendorFamily:   sp.VendorFamily,
			DefaultModel:   defModel,
			ActiveModel:    active,
			ModelChoices:   variantIDs(variants),
			Variants:       variants,
			Host:           host,
			BaseURL:        sp.BaseURL,
			Protocol:       sp.Protocol,
			Trust:          sp.Trust,
			Custom:         true,
			RequiresAPIKey: sp.RequiresAPIKey,
			APIKeyEnv:      sp.APIKeyEnv,
			KeyConfigured:  !sp.RequiresAPIKey || key != "",
			KeySource:      src,
			Ready:          ready,
		})
	}
	return out
}

type providerView struct {
	adapter.ProviderSpec
	Route         string `json:"route"`
	KeyConfigured bool   `json:"key_configured"`
	KeySource     string `json:"key_source,omitempty"`
}

func (a *webApp) makeProviderView(sp adapter.ProviderSpec) providerView {
	key, src, _ := a.studio.lookupSpecKey(sp)
	return providerView{
		ProviderSpec:  sp,
		Route:         adapter.RouteForSpec(sp),
		KeyConfigured: !sp.RequiresAPIKey || key != "",
		KeySource:     src,
	}
}

func (a *webApp) registerProviders(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/providers", a.serveListProviders)
	mux.HandleFunc("POST /api/v1/providers", a.serveCreateProvider)
	mux.HandleFunc("PUT /api/v1/providers/{id}", a.serveUpdateProvider)
	mux.HandleFunc("DELETE /api/v1/providers/{id}", a.serveDeleteProvider)
	mux.HandleFunc("POST /api/v1/providers/{id}/test", a.serveTestProvider)
}

func (a *webApp) serveListProviders(w http.ResponseWriter, _ *http.Request) {
	all := a.studio.allProviderSpecs()
	views := make([]providerView, 0, len(all))
	var customViews []providerView
	for _, sp := range all {
		v := a.makeProviderView(sp)
		views = append(views, v)
		if sp.Source == adapter.SourceCustom {
			customViews = append(customViews, v)
		}
	}
	if customViews == nil {
		customViews = []providerView{}
	}
	jsonReply(w, map[string]any{
		"providers": views,
		"custom":    customViews,
		"templates": adapter.CommunityTemplates(),
	})
}

func writeProviderError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, adapter.ErrProviderNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, adapter.ErrProviderExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, adapter.ErrProviderBuiltinLocked):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, adapter.ErrProviderInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, "provider operation failed", http.StatusInternalServerError)
	}
}

func (a *webApp) serveCreateProvider(w http.ResponseWriter, r *http.Request) {
	if a.studio.registry == nil {
		http.Error(w, "provider registry unavailable", http.StatusInternalServerError)
		return
	}
	var in adapter.ProviderSpec
	if !readJSON(w, r, &in) {
		return
	}
	created, err := a.studio.registry.Create(in)
	if err != nil {
		writeProviderError(w, err)
		return
	}
	jsonReply(w, map[string]any{
		"ok":       true,
		"provider": a.makeProviderView(created),
		"models":   a.studio.models(),
	})
}

func (a *webApp) serveUpdateProvider(w http.ResponseWriter, r *http.Request) {
	if a.studio.registry == nil {
		http.Error(w, "provider registry unavailable", http.StatusInternalServerError)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in adapter.ProviderSpec
	if !readJSON(w, r, &in) {
		return
	}
	updated, err := a.studio.registry.Update(id, in)
	if err != nil {
		writeProviderError(w, err)
		return
	}
	jsonReply(w, map[string]any{
		"ok":       true,
		"provider": a.makeProviderView(updated),
		"models":   a.studio.models(),
	})
}

func (a *webApp) serveDeleteProvider(w http.ResponseWriter, r *http.Request) {
	if a.studio.registry == nil {
		http.Error(w, "provider registry unavailable", http.StatusInternalServerError)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := a.studio.registry.Delete(id); err != nil {
		writeProviderError(w, err)
		return
	}
	a.studio.clearKey(id)
	jsonReply(w, map[string]any{
		"ok":     true,
		"models": a.studio.models(),
	})
}

func (a *webApp) serveTestProvider(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	spec, ok := a.studio.lookupSpec(id)
	if !ok {
		http.Error(w, "provider not found", http.StatusNotFound)
		return
	}
	var in struct {
		APIKey string `json:"api_key,omitempty"`
	}
	if r.ContentLength > 0 {
		if !readJSON(w, r, &in) {
			return
		}
	}
	key := strings.TrimSpace(in.APIKey)
	if key == "" {
		key, _, _ = a.studio.lookupSpecKey(spec)
	}
	tr, err := adapter.NewChatTransport(spec.Protocol, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	start := time.Now()
	models, err := tr.ListModels(ctx, spec, key)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		statusCode := 0
		var se adapter.TransportStatusError
		if errors.As(err, &se) {
			statusCode = se.StatusCode
		}
		errMsg := a.studio.scrubText(err.Error())
		if key != "" {
			errMsg = strings.ReplaceAll(errMsg, key, "[REDACTED]")
		}
		jsonReply(w, map[string]any{
			"ok":          false,
			"latency_ms":  latency,
			"status_code": statusCode,
			"error":       errMsg,
			"models":      []adapter.ModelSpec{},
		})
		return
	}
	// Persist discovered models onto custom provider metadata if non-empty.
	if spec.Source == adapter.SourceCustom && len(models) > 0 && a.studio.registry != nil {
		upd := spec.Clone()
		upd.Models = models
		if upd.DefaultModel == "" {
			upd.DefaultModel = models[0].ID
		}
		_, _ = a.studio.registry.Update(spec.ID, upd)
	}
	jsonReply(w, map[string]any{
		"ok":         true,
		"latency_ms": latency,
		"models":     models,
	})
}
