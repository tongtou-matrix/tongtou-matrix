package main

import (
	"net/url"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type studioEffortOpt struct {
	ID      string `json:"id"`
	LabelZH string `json:"label_zh"`
	LabelEN string `json:"label_en"`
	Default bool   `json:"default,omitempty"`
}

type studioModelVariant struct {
	ID            string            `json:"id"`
	Label         string            `json:"label"`
	Default       bool              `json:"default,omitempty"`
	DefaultEffort string            `json:"default_effort,omitempty"`
	Efforts       []studioEffortOpt `json:"efforts,omitempty"`
}

type studioModel struct {
	Route          string               `json:"route"`
	Name           string               `json:"name"`
	Label          string               `json:"label"`
	Group          string               `json:"group"` // "cli" | "api" | "local" | "simulated"
	Provider       string               `json:"provider"`
	Vendor         string               `json:"vendor"`
	DefaultModel   string               `json:"default_model"`
	ActiveModel    string               `json:"active_model"`
	DefaultEffort  string               `json:"default_effort,omitempty"`
	ModelChoices   []string             `json:"model_choices,omitempty"`
	Variants       []studioModelVariant `json:"variants,omitempty"`
	Host           string               `json:"host,omitempty"`
	APIKeyEnv      string               `json:"api_key_env,omitempty"`
	Installed      bool                 `json:"installed"`
	KeyConfigured  bool                 `json:"key_configured"`
	KeySource      string               `json:"key_source,omitempty"`
	Ready          bool                 `json:"ready"`
	InstallCommand string               `json:"install_command,omitempty"`
	InstallURL     string               `json:"install_url,omitempty"`
}

func makeEfforts(def string, ids ...string) []studioEffortOpt {
	names := map[string][2]string{
		"low":    {"Low 极速", "Low"},
		"medium": {"Medium 标准", "Medium"},
		"high":   {"High 深思", "High"},
		"xhigh":  {"XHigh 超深", "XHigh"},
		"max":    {"Max 极限", "Max"},
	}
	out := make([]studioEffortOpt, 0, len(ids))
	for _, id := range ids {
		pair, ok := names[id]
		if !ok {
			pair = [2]string{id, id}
		}
		out = append(out, studioEffortOpt{
			ID:      id,
			LabelZH: pair[0],
			LabelEN: pair[1],
			Default: id == def,
		})
	}
	return out
}

func variantIDs(vs []studioModelVariant) []string {
	ids := make([]string, len(vs))
	for i, v := range vs {
		ids[i] = v.ID
	}
	return ids
}

var cliCatalog = map[string]struct {
	label    string
	vendor   string
	variants []studioModelVariant
}{
	"agy": {
		label:  "AGY (Antigravity)",
		vendor: "Google",
		variants: []studioModelVariant{
			{ID: "gemini-4-neon", Label: "Gemini 4 Neon", Default: true, DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high", "xhigh")},
			{ID: "gemini-4-carbon", Label: "Gemini 4 Carbon", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh")},
			{ID: "gemini-4-hydrogen", Label: "Gemini 4 Hydrogen", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh")},
			{ID: "orchestrator", Label: "Orchestrator"},
			{ID: "claude-sonnet-5-5", Label: "Claude Sonnet 5.5 (AGY 内置)", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high", "max")},
			{ID: "claude-opus-5-5", Label: "Claude Opus 5.5 (AGY 内置)", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
		},
	},
	"agy-claude": {
		label:  "Claude (AGY 内置额度)",
		vendor: "Anthropic · AGY",
		variants: []studioModelVariant{
			{ID: "claude-sonnet-5-5", Label: "Claude Sonnet 5.5 (AGY 内置)", Default: true, DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high", "max")},
			{ID: "claude-opus-5-5", Label: "Claude Opus 5.5 (AGY 内置)", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
		},
	},
	"grok": {
		label:  "Grok CLI",
		vendor: "xAI",
		variants: []studioModelVariant{
			{ID: "grok-4.6", Label: "Grok 4.6", Default: true, DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
			{ID: "grok-4.7", Label: "Grok 4.7", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
			{ID: "grok-4.7-build-fast", Label: "Grok 4.7 Fast", DefaultEffort: "low", Efforts: makeEfforts("low", "low", "medium")},
			{ID: "grok-4.5", Label: "Grok 4.5", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
		},
	},
	"codex": {
		label:  "Codex CLI",
		vendor: "OpenAI",
		variants: []studioModelVariant{
			{ID: "gpt-6.3-astra", Label: "GPT-6.3-Astra", Default: true, DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh")},
			{ID: "gpt-6.2-astra", Label: "GPT-6.2-Astra", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh")},
			{ID: "gpt-6.2-sol", Label: "GPT-6.2-Sol", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
			{ID: "gpt-6.1-sol", Label: "GPT-6.1-Sol", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
			{ID: "gpt-5.3-codex", Label: "GPT-5.3-Codex", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
		},
	},
	"claude": {
		label:  "Claude Code (官方独立订阅)",
		vendor: "Anthropic",
		variants: []studioModelVariant{
			{ID: "sonnet", Label: "Claude Sonnet 5.5 (官方)", Default: true, DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh", "max")},
			{ID: "opus", Label: "Claude Opus 5.5 (官方)", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh", "max")},
			{ID: "haiku", Label: "Claude Haiku 4.5 (官方)", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
		},
	},
	"gemini": {
		label:  "Gemini CLI",
		vendor: "Google",
		variants: []studioModelVariant{
			{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", Default: true},
			{ID: "gemini-2.5-flash", Label: "Gemini 2.5 Flash"},
			{ID: "gemini-2.5-flash-lite", Label: "Gemini 2.5 Flash-Lite"},
		},
	},
}

var apiCatalog = map[string]struct {
	label    string
	vendor   string
	variants []studioModelVariant
}{
	"deepseek": {
		label: "DeepSeek", vendor: "DeepSeek",
		variants: []studioModelVariant{
			{ID: "deepseek-chat", Label: "DeepSeek-V3.2 Chat", Default: true},
			{ID: "deepseek-reasoner", Label: "DeepSeek-R1 Reasoner"},
		},
	},
	"qwen": {
		label: "通义千问 Qwen", vendor: "Alibaba",
		variants: []studioModelVariant{
			{ID: "qwen-plus", Label: "Qwen-Plus", Default: true},
			{ID: "qwen-max", Label: "Qwen-Max"},
			{ID: "qwen3-coder-plus", Label: "Qwen3-Coder-Plus"},
			{ID: "qwq-32b", Label: "QwQ-32B Reasoning"},
		},
	},
	"kimi": {
		label: "Kimi Moonshot", vendor: "Moonshot",
		variants: []studioModelVariant{
			{ID: "kimi-k2-0711-preview", Label: "Kimi-K2", Default: true},
			{ID: "moonshot-v1-auto", Label: "Moonshot-V1-Auto"},
			{ID: "kimi-thinking-preview", Label: "Kimi-Thinking"},
		},
	},
	"glm": {
		label: "智谱 GLM", vendor: "Zhipu",
		variants: []studioModelVariant{
			{ID: "glm-4.5", Label: "GLM-4.5", Default: true},
			{ID: "glm-4-plus", Label: "GLM-4-Plus"},
			{ID: "glm-z1-air", Label: "GLM-Z1-Air"},
		},
	},
	"minimax": {
		label: "MiniMax", vendor: "MiniMax",
		variants: []studioModelVariant{
			{ID: "MiniMax-M1", Label: "MiniMax-M1", Default: true},
			{ID: "MiniMax-Text-01", Label: "MiniMax-Text-01"},
		},
	},
	"doubao": {
		label: "豆包 Doubao", vendor: "Volcengine",
		variants: []studioModelVariant{
			{ID: "doubao-1-5-pro-32k", Label: "Doubao-1.5-Pro", Default: true},
			{ID: "doubao-1-5-thinking-pro", Label: "Doubao-1.5-Thinking"},
		},
	},
	"openai": {
		label: "OpenAI API", vendor: "OpenAI",
		variants: []studioModelVariant{
			{ID: "gpt-4.1", Label: "GPT-4.1", Default: true},
			{ID: "o4-mini", Label: "o4-mini", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
			{ID: "gpt-4.1-mini", Label: "GPT-4.1-mini"},
		},
	},
	"grok": {
		label: "xAI Grok API", vendor: "xAI",
		variants: []studioModelVariant{
			{ID: "grok-4", Label: "Grok 4", Default: true, DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
			{ID: "grok-4-fast", Label: "Grok 4 Fast"},
		},
	},
	"gemini": {
		label: "Gemini API", vendor: "Google",
		variants: []studioModelVariant{
			{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", Default: true},
			{ID: "gemini-2.5-flash", Label: "Gemini 2.5 Flash"},
		},
	},
	"ollama": {
		label: "本地 Ollama", vendor: "Ollama",
		variants: []studioModelVariant{
			{ID: "qwen2.5-coder:14b", Label: "Qwen2.5-Coder 14B", Default: true},
			{ID: "deepseek-r1:14b", Label: "DeepSeek-R1 14B"},
			{ID: "llama3.2", Label: "Llama 3.2"},
		},
	},
}

func (s *studioState) models() []studioModel {
	seats := collectSeats()
	out := make([]studioModel, 0, len(seats)+11)
	seatByName := map[string]SeatReadiness{}
	for _, st := range seats {
		seatByName[st.Name] = st
	}
	for _, name := range []string{"agy", "agy-claude", "grok", "codex", "claude", "gemini"} {
		lookupName := name
		provOverride := ""
		if name == "agy-claude" {
			lookupName = "agy"
			provOverride = "anthropic"
		}
		st, ok := seatByName[lookupName]
		if !ok {
			continue
		}
		c := cliCatalog[name]
		src := ""
		if st.Installed {
			src = "cli"
		}
		prov := st.Provider
		if provOverride != "" {
			prov = provOverride
		}
		defModel, defEffort := "default", ""
		if len(c.variants) > 0 {
			defModel = c.variants[0].ID
			defEffort = c.variants[0].DefaultEffort
		}
		out = append(out, studioModel{
			Route: "cli:" + name, Name: name, Label: c.label, Group: "cli",
			Provider: prov, Vendor: c.vendor, DefaultModel: defModel,
			ActiveModel: defModel, DefaultEffort: defEffort,
			ModelChoices: variantIDs(c.variants), Variants: c.variants,
			Installed: st.Installed, KeyConfigured: st.Installed, KeySource: src,
			Ready: st.Installed, InstallCommand: st.InstallCommand, InstallURL: st.InstallURL,
		})
	}
	for _, p := range adapter.OpenAICompatPresets() {
		u, _ := url.Parse(p.BaseURL)
		c, has := apiCatalog[p.Name]
		label, vendor := p.Name, p.Provider
		variants := []studioModelVariant{{ID: p.DefaultModel, Label: p.DefaultModel, Default: true}}
		if has {
			label, vendor, variants = c.label, c.vendor, c.variants
		}
		key, src, active := s.lookupKey(p)
		defModel, defEffort := variants[0].ID, variants[0].DefaultEffort
		if active == p.DefaultModel && defModel != "" {
			active = defModel
		}
		if p.LocalLoopback {
			out = append(out, studioModel{
				Route: "local:" + p.Name, Name: p.Name, Label: label, Group: "local",
				Provider: p.Provider, Vendor: vendor, DefaultModel: defModel,
				ActiveModel: active, DefaultEffort: defEffort,
				ModelChoices: variantIDs(variants), Variants: variants, Host: u.Host,
				Installed: true, KeyConfigured: true, KeySource: "local", Ready: true,
			})
			continue
		}
		out = append(out, studioModel{
			Route: "api:" + p.Name, Name: p.Name, Label: label, Group: "api",
			Provider: p.Provider, Vendor: vendor, DefaultModel: defModel,
			ActiveModel: active, DefaultEffort: defEffort,
			ModelChoices: variantIDs(variants), Variants: variants, Host: u.Host, APIKeyEnv: p.APIKeyEnv,
			KeyConfigured: key != "", KeySource: src, Ready: key != "",
		})
	}
	out = append(out, studioModel{
		Route: "sim:offline", Name: "offline", Label: "离线快速演示", Group: "simulated",
		Provider: "simulated", Vendor: "Local Demo", DefaultModel: "offline",
		ActiveModel: "offline", Variants: []studioModelVariant{{ID: "offline", Label: "Offline Simulator", Default: true}},
		Installed: true, KeyConfigured: true, KeySource: "local", Ready: true,
	})
	return out
}
